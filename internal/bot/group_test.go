package bot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
)

type groupRecorder struct {
	queryRecorder
	allowed bool
}

func (g *groupRecorder) GroupAdmin(_ context.Context, chat, actor string) (bool, error) {
	return chat == "room" && actor == "manager", nil
}
func (g *groupRecorder) CanMentionAll(context.Context, string) (bool, error) { return g.allowed, nil }

func TestGroupControlsAndSnapshot(t *testing.T) {
	ctx := context.Background()
	r := &groupRecorder{allowed: true}
	st := newFakeStore()
	b := New(r, st)
	send := func(text, actor string) {
		t.Helper()
		if err := b.HandleMessage(ctx, "room", "group", text, "message", actor); err != nil {
			t.Fatal(err)
		}
	}
	send("订阅", "member")
	if len(r.cards) != 1 || r.target != "room" {
		t.Fatal("missing group setup")
	}
	raw, _ := r.cards[0].JSON()
	if !strings.Contains(raw, "@所有人 · 关闭") {
		t.Fatal(raw)
	}
	change := func(action, actor string) *feishu.Card {
		_, card := b.Navigate("room", "id", map[string]any{"action": action, "actor": "manager"}, "UTC", actor)
		return card
	}
	if change("pref_on_codex", "member") != nil || change("pref_atall_on", "member") != nil {
		t.Fatal("role bypass")
	}
	if change("pref_on_codex", "manager") == nil {
		t.Fatal("admin rejected")
	}
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ID: "42", ScheduledFor: time.Now().Add(time.Hour)}
	b.SaveResetsStatus(s)
	send("重置", "member")
	if r.cards[len(r.cards)-1].OnSent != nil || change("menu", "member").OnSent != nil || len(b.clocks()) != 0 {
		t.Fatal("live group clock")
	}
	if change("pref_atall_on", "manager") == nil {
		t.Fatal("opt in failed")
	}
	b = New(r, st)
	r.cards = nil
	now := time.Now().Add(time.Minute)
	b.remindGuests(ctx, now)
	if len(r.cards) != 1 {
		t.Fatal("forecast missing")
	}
	assertMention := func(want bool) {
		t.Helper()
		raw, _ := r.cards[len(r.cards)-1].JSON()
		if strings.Contains(raw, "id=all") != want {
			t.Fatal(raw)
		}
	}
	assertMention(false)
	reset := func(id string) {
		t.Helper()
		r.cards = nil
		b.put("history:codex", history{Since: now.Add(-time.Hour), Rows: []event{{At: now, Kind: "已重置", Link: "https://x.com/test/status/" + id}}})
		b.remindGuests(ctx, now)
		b.remindGuests(ctx, now)
		if len(r.cards) != 1 || r.target != "room" {
			t.Fatal("wrong reset delivery", len(r.cards))
		}
	}
	reset("100")
	assertMention(true)
	r.allowed = false
	reset("101")
	assertMention(false)
	if change("pref_atall_off", "manager") == nil {
		t.Fatal("opt out failed")
	}
	r.allowed = true
	reset("102")
	assertMention(false)
	send("取消订阅", "member")
	all, _ := b.subscribers()
	if all["room"].Off == nil {
		t.Fatal("member cancelled")
	}
	send("取消订阅", "manager")
	all, _ = b.subscribers()
	if len(all) != 0 || b.prefs().MentionAll {
		t.Fatal("subscription leaked")
	}
}
