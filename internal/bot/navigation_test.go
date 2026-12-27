package bot

import (
	"context"
	"strings"
	"testing"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
	"time"
)

func TestNavigationRoutes(t *testing.T) {
	r := &queryRecorder{}
	b := New(r, newFakeStore())
	ctx := context.Background()
	for _, s := range []string{"菜单", "帮助", "?", "未知"} {
		if err := b.HandleMessage(ctx, "one", "p2p", s, "msg"); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.cards) != 1 {
		t.Fatal("duplicate menu")
	}
	if err := b.Welcome(ctx, "two"); err != nil {
		t.Fatal(err)
	}
	b.Welcome(ctx, "two")
	if len(r.cards) != 2 || r.target != "two" {
		t.Fatal("welcome isolation")
	}
	for _, el := range r.cards[0].Body.Elements {
		for _, opt := range el.Options {
			_, c := b.Navigate("one", "msg", map[string]any{"action": opt.Value}, "Asia/Shanghai")
			if c == nil {
				t.Fatal(opt.Value)
			}
			raw, _ := c.JSON()
			if !strings.Contains(raw, "返回菜单") {
				t.Fatal(opt.Value)
			}
		}
	}
	for _, word := range []string{"重置", "预测", "日历", "历史", "AG", "设置", "Codex 什么时候重置？", "订阅"} {
		before := len(r.cards)
		if err := b.HandleMessage(ctx, "one", "p2p", word, "m"); err != nil || len(r.cards) != before+1 {
			t.Fatal(word)
		}
	}
	if _, c := b.changeFor("unverified", "pref_on_codex", ""); c != nil {
		t.Fatal("unverified chat")
	}
}
func TestPersonalNotifications(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	r := &queryRecorder{}
	b := New(r, st)
	now := time.Now()
	for _, id := range []string{"a", "b"} {
		b.HandleMessage(ctx, id, "p2p", "订阅", "m")
	}
	if !guestPrefs(nil, "a").Off["codex"] {
		t.Fatal("default subscription")
	}
	b.changeFor("a", "pref_on_codex", "America/New_York")
	b.changeFor("a", "pref_15", "America/New_York")
	b.changeFor("b", "pref_on_claude", "Asia/Shanghai")
	b = New(r, st)
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: now.Add(time.Hour)}
	b.SaveResetsStatus(s)
	r.cards = nil
	b.remindGuests(ctx, now)
	b.remindGuests(ctx, now)
	if len(r.cards) != 1 || r.target != "a" {
		t.Fatal("wrong recipient or duplicate", r.target, len(r.cards))
	}
	b.remindGuests(ctx, now.Add(46*time.Minute))
	b.remindGuests(ctx, now.Add(47*time.Minute))
	if len(r.cards) != 2 {
		t.Fatal("advance", len(r.cards))
	}
	b.HandleMessage(ctx, "a", "p2p", "取消订阅", "m2")
	s.Data.ScheduledReset.ScheduledFor = now.Add(2 * time.Hour)
	b.SaveResetsStatus(s)
	r.cards = nil
	b.remindGuests(ctx, now)
	all, _ := b.subscribers()
	if len(r.cards) != 0 || len(all) != 1 || all["b"].Off["claude"] || b.prefs().Off["codex"] {
		t.Fatal("unsubscribe isolation")
	}
}
func TestGuestQuietAndClock(t *testing.T) {
	ctx := context.Background()
	r := &queryRecorder{}
	b := New(r, newFakeStore())
	b.Welcome(ctx, "a")
	b.changeFor("a", "pref_on_codex", "UTC")
	b.changeFor("a", "pref_quiet_on", "UTC")
	now := time.Now().UTC().Truncate(24 * time.Hour).Add(23 * time.Hour)
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: now.Add(48 * time.Hour)}
	b.SaveResetsStatus(s)
	r.cards = nil
	b.remindGuests(ctx, now)
	b.remindGuests(ctx, now.Add(10*time.Hour))
	if len(r.cards) != 0 {
		t.Fatal("quiet reminder replayed")
	}
	b.Navigate("a", "m", map[string]any{"action": "menu"}, "UTC")
	v := b.clocks()[0]
	v.NextRefresh = time.Time{}
	b.saveClocks([]clockView{v})
	l := &patchLog{cards: map[string]*feishu.Card{}}
	b.tick(ctx, l)
	raw, _ := l.cards["m"].JSON()
	if !strings.Contains(raw, "返回菜单") {
		t.Fatal("lost navigation")
	}
	b.Navigate("a", "m", map[string]any{"action": "home"}, "UTC")
	if len(b.clocks()) != 0 {
		t.Fatal("clock remained after back")
	}
}
