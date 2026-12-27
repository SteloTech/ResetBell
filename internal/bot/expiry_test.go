package bot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
)

type patchLog struct {
	cards   map[string]*feishu.Card
	offline bool
}

func (l *patchLog) UpdateCard(_ context.Context, id string, c *feishu.Card) error {
	if l.offline {
		return errors.New("offline")
	}
	l.cards[id] = c
	return nil
}
func TestInactiveClock(t *testing.T) {
	st := newFakeStore()
	b := newTestBot(st)
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: time.Now().Add(time.Hour)}
	b.SaveResetsStatus(s)
	for _, id := range []string{"old", "a", "b", "c", "d", "e"} {
		chat := id
		if id == "old" {
			chat = "e"
		}
		b.MenuCard().OnSent(chat, id)
	}
	ctx := context.Background()
	log := &patchLog{cards: map[string]*feishu.Card{}, offline: true}
	b.tick(ctx, log)
	b = newTestBot(st)
	log.offline = false
	b.tick(ctx, log)
	check := func(id string) {
		t.Helper()
		c := log.cards[id]
		if c == nil {
			t.Fatal("silently dropped", id)
		}
		raw, _ := c.JSON()
		if strings.Count(raw, "**--**") != 3 || !strings.Contains(raw, "该卡片已失效") || !strings.Contains(raw, "重新查询") {
			t.Fatal("stale clock", id)
		}
	}
	check("old")
	if len(b.clocks()) != 5 {
		t.Fatal("wrong active count")
	}
	b.TrackView("a", "a", b.recent("codex"))
	b.track("other", "past", "codex", time.Now().Add(-time.Minute))
	log.cards = map[string]*feishu.Card{}
	b.tick(ctx, log)
	check("past")
	if log.cards["a"] != nil || log.cards["old"] != nil {
		t.Fatal("unexpected patch")
	}
	b.SaveResetsStatus(&resets.Status{})
	b.tick(ctx, log)
	check("e")
	if len(b.clocks()) != 0 {
		t.Fatal("retained expired clocks")
	}
}

func TestOneClockPerChat(t *testing.T) {
	st := newFakeStore()
	b := newTestBot(st)
	until := time.Now().Add(time.Hour)
	b.saveClocks([]clockView{{ID: "old", Until: until}, {ID: "new", Until: until}})
	b.MigrateClocks("A")
	b.track("B", "other", "", until)
	b.track("A", "old", "codex", until)
	b.track("A", "old", "codex", until)
	b = newTestBot(st)
	active := map[string]string{}
	for _, v := range b.clocks() {
		if !v.Retired {
			if active[v.Chat] != "" {
				t.Fatal("duplicate clock")
			}
			active[v.Chat] = v.ID
		}
	}
	if active["A"] != "old" || active["B"] != "other" {
		t.Fatal(active)
	}
	select {
	case <-b.retire:
		t.Fatal("unexpected startup wake")
	default:
	}
	b.track("A", "latest", "", until)
	select {
	case <-b.retire:
	default:
		t.Fatal("retirement not scheduled")
	}
}

func TestHourlyGuestClock(t *testing.T) {
	st := newFakeStore()
	b := New(&queryRecorder{}, st)
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: time.Now().Add(4 * time.Hour)}
	b.SaveResetsStatus(s)
	for _, id := range []string{"bound", "guest"} {
		b.MenuCard().OnSent(id, id)
	}
	run := func() map[string]*feishu.Card {
		l := &patchLog{cards: map[string]*feishu.Card{}}
		b.tick(context.Background(), l)
		return l.cards
	}
	if m := run(); m["bound"] == nil || m["guest"] != nil {
		t.Fatal(m)
	}
	views := b.clocks()
	views[1].NextRefresh = time.Now().Add(-time.Minute)
	b.saveClocks(views)
	m := run()
	if m["guest"] == nil {
		t.Fatal("missing hourly patch")
	}
	raw, _ := m["guest"].JSON()
	if !strings.Contains(raw, "每小时更新") {
		t.Fatal(raw)
	}
	b = New(&queryRecorder{}, st)
	if m := run(); m["guest"] != nil || m["bound"] == nil {
		t.Fatal(m)
	}
	b.SaveResetsStatus(&resets.Status{})
	if m := run(); m["guest"] == nil || len(b.clocks()) != 0 {
		t.Fatal("expiry delayed")
	}
}

func TestClockLifetime(t *testing.T) {
	now := time.Now()
	early, late := now.Add(time.Hour), now.Add(96*time.Hour)
	if !clockDeadline(early, now).Equal(early) || !clockDeadline(late, now).Equal(now.Add(48*time.Hour)) {
		t.Fatal("wrong deadline")
	}
	st := newFakeStore()
	b := New(&queryRecorder{}, st)
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: late}
	b.SaveResetsStatus(s)
	b.MenuCard().OnSent("guest", "id")
	v := b.clocks()[0]
	if v.Until.Before(now.Add(48*time.Hour)) || v.Until.After(time.Now().Add(48*time.Hour)) {
		t.Fatal(v)
	}
	v.Until = early
	b.saveClocks([]clockView{v})
	b.MenuCard().OnSent("guest", "id")
	b.MigrateClocks("bound")
	v = b.clocks()[0]
	if !v.Until.Equal(early) {
		t.Fatal("lifetime extended")
	}
	v.Until = now.Add(-time.Second)
	b.saveClocks([]clockView{v})
	l := &patchLog{cards: map[string]*feishu.Card{}}
	b.tick(context.Background(), l)
	if c := l.cards["id"]; c == nil || c.Header.Template != "grey" || len(b.clocks()) != 0 {
		t.Fatal("hourly clock did not expire")
	}
	b.MenuCard().OnSent("guest", "id")
	if !b.clocks()[0].Until.After(early) {
		t.Fatal("explicit requery failed")
	}
	b.saveClocks([]clockView{{ID: "legacy", Chat: "bound", Until: late}})
	b.MigrateClocks("bound")
	if b.clocks()[0].Until.After(time.Now().Add(48 * time.Hour)) {
		t.Fatal("legacy clock uncapped")
	}
}
