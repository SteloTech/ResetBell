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
