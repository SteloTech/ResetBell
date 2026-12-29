package bot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
)

func TestCodexOvertimeClock(t *testing.T) {
	st := newFakeStore()
	b := newTestBot(st)
	now := time.Now()
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{
		ID: "123", ScheduledFor: now.Add(5 * time.Minute),
		Source: resets.Source{URL: "https://x.com/example/status/123"},
	}
	b.SaveResetsStatus(s)
	c := b.next("codex")
	if c.OnSent == nil {
		t.Fatal("missing countdown")
	}
	c.OnSent("chat", "card")

	patch := func() string {
		t.Helper()
		log := &patchLog{cards: map[string]*feishu.Card{}}
		b.tick(context.Background(), log)
		got := log.cards["card"]
		if got == nil || len(b.clocks()) != 1 {
			t.Fatal("original card was not updated or stopped being tracked")
		}
		raw, err := got.JSON()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	checkOvertime := func() {
		t.Helper()
		raw := patch()
		for _, want := range []string{"等待确认", "已超出", "**23**", "分钟"} {
			if !strings.Contains(raw, want) {
				t.Fatalf("missing %q in overtime card: %s", want, raw)
			}
		}
		if strings.Contains(raw, "该卡片已失效") || strings.Contains(raw, "距离预告截止") {
			t.Fatal(raw)
		}
	}

	// Move the deadline into the past without waiting for a real clock tick.
	s.Data.ScheduledReset.ScheduledFor = now.Add(-23*time.Minute - 10*time.Second)
	b.SaveResetsStatus(s)
	checkOvertime()

	// Removing the prediction alone does not confirm a reset.
	b.SaveResetsStatus(&resets.Status{})
	b = newTestBot(st)
	checkOvertime()

	s.Data.ScheduledReset.ScheduledFor = now.Add(17 * time.Minute)
	b.SaveResetsStatus(s)
	raw := patch()
	if !strings.Contains(raw, "**17**") || strings.Contains(raw, "已超出") || strings.Contains(raw, "等待确认") {
		t.Fatalf("rescheduled card did not resume countdown: %s", raw)
	}
}

func TestClockPlatformsConfirmIndependently(t *testing.T) {
	b := newTestBot(newFakeStore())
	now := time.Now().Truncate(time.Second)
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ID: "123", ScheduledFor: now.Add(-30 * time.Minute)}
	b.SaveResetsStatus(s)
	b.put(agKey, agState{Checked: now, Next: &upcoming{At: now.Add(time.Hour)}})
	card := b.MenuCard()
	if card.Header.Template != "orange" {
		t.Fatal(card.Header)
	}
	card.OnSent("chat", "multi")
	if !b.clocks()[0].Until.After(now.Add(47 * time.Hour)) {
		t.Fatal("lifetime depends on forecast")
	}
	log := &patchLog{cards: map[string]*feishu.Card{}}
	s.Data.LatestReset = &resets.Reset{ResetType: "regular", AnnouncedAt: now.Add(-7 * time.Minute)}
	s.Data.ScheduledReset = nil
	b.SaveResetsStatus(s)
	b.tick(context.Background(), log)
	raw, _ := log.cards["multi"].JSON()
	if !strings.Contains(raw, "晚 23 分钟") || !strings.Contains(raw, "重置预告") || len(b.clocks()) != 1 {
		t.Fatal(raw)
	}
	b.put("history:antigravity", history{Checked: time.Now(), Rows: []event{{Kind: "已重置", At: time.Now()}}})
	b.tick(context.Background(), log)
	last := log.cards["multi"]
	raw, _ = last.JSON()
	if last.Header.Template != "green" || strings.Count(raw, "确认时间") != 2 || len(b.clocks()) != 0 {
		t.Fatal(raw)
	}
}

func TestPresumedResetCutoff(t *testing.T) {
	now := time.Now()
	timer := clockTimer{Forecast: upcoming{At: now.Add(-12 * time.Hour)}}
	if timer.presumed(now.Add(-time.Nanosecond)) || !timer.presumed(now) {
		t.Fatal("wrong 12h threshold")
	}
	timer.Confirmed = now
	if timer.presumed(now) {
		t.Fatal("real confirmation must win")
	}

	b := newTestBot(newFakeStore())
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ID: "1", ScheduledFor: now.Add(-11 * time.Hour)}
	b.SaveResetsStatus(s)
	b.next("codex").OnSent("chat", "id")
	s.Data.ScheduledReset.ScheduledFor = now.Add(-12 * time.Hour)
	b.SaveResetsStatus(s)
	log := &patchLog{cards: map[string]*feishu.Card{}}
	b.tick(context.Background(), log)
	raw, _ := log.cards["id"].JSON()
	if !strings.Contains(raw, "推定已重置") || strings.Contains(raw, "已确认重置") || strings.Contains(raw, "column_set") || len(b.clocks()) != 0 {
		t.Fatal(raw)
	}
	if c := b.next("codex"); c.OnSent != nil || strings.Contains(c.Header.Title.Content, "等待") {
		t.Fatal("expired forecast revived")
	}
}

func TestLaterForecastReplacesWaiting(t *testing.T) {
	for _, kind := range []string{"scheduled", "undated", "other feed"} {
		t.Run(kind, func(t *testing.T) {
			b := newTestBot(newFakeStore())
			s := &resets.Status{}
			now := time.Now()
			s.Data.ScheduledReset = &resets.Scheduled{ID: "1", ScheduledFor: now.Add(-time.Hour)}
			b.SaveResetsStatus(s)
			b.next("codex").OnSent("chat", "id")
			link := "https://x.com/test/status/2"
			if kind == "other feed" {
				b.put("history:codex", history{Checked: now, Rows: []event{{At: now, Kind: "预告", Link: link}}})
			} else {
				s.Data.ScheduledReset = &resets.Scheduled{ID: "2", Source: resets.Source{URL: link}}
				if kind == "scheduled" {
					s.Data.ScheduledReset.ScheduledFor = now.Add(time.Hour)
				}
				b.SaveResetsStatus(s)
			}
			log := &patchLog{cards: map[string]*feishu.Card{}}
			for i := 0; i < 2; i++ {
				b.tick(context.Background(), log)
				raw, _ := log.cards["id"].JSON()
				if !strings.Contains(raw, link) || strings.Contains(raw, "已超出") || strings.Contains(raw, "等待确认") || len(b.clocks()) != 1 {
					t.Fatal(raw)
				}
				if strings.Contains(raw, "具体时间待确认") != (kind != "scheduled") {
					t.Fatal(raw)
				}
			}
		})
	}
}
