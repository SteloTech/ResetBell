package bot

import (
	"errors"
	"testing"
	"time"

	"github.com/SteloTech/ResetBell/internal/resets"
)

func TestResetSignalWindow(t *testing.T) {
	now := time.Now()
	seen := now.Add(-time.Hour)
	early := seen.Add(time.Minute)
	eta := now.Add(-15 * time.Minute)
	for _, p := range products {
		t.Run(p, func(t *testing.T) {
			b := newTestBot(newFakeStore())
			n := &upcoming{At: eta}
			h := history{Checked: now, Rows: []event{
				{Kind: "已重置", At: seen},
				{Kind: "已重置", At: seen.Add(-time.Hour)},
				{Kind: "已重置", At: now.Add(time.Hour)},
				{Kind: "预告", At: early},
				{Kind: "可领取重置机会", At: early},
			}}
			b.put("history:"+p, h)
			if at, stale := b.resetSignal(p, n, seen); !at.IsZero() || stale {
				t.Fatalf("unrelated reset: %v, stale=%v", at, stale)
			}
			h.Rows = append(h.Rows, event{Kind: "已重置", At: now}, event{Kind: "已重置", At: eta}, event{Kind: "已重置", At: early})
			b.put("history:"+p, h)
			if at, _ := b.resetSignal(p, n, seen); !at.Equal(early) {
				t.Fatalf("missed early reset: %v", at)
			}
			if at, _ := b.resetSignal(p, n, time.Time{}); !at.Equal(eta) {
				t.Fatalf("without baseline expected ETA match: %v", at)
			}
		})
	}
}

func TestResetSignalCodex(t *testing.T) {
	b := newTestBot(newFakeStore())
	n := &upcoming{At: time.Now().Add(time.Hour)}
	seen := time.Now().Add(-time.Hour)
	s := &resets.Status{}
	s.Data.LatestReset = &resets.Reset{ResetType: "banked", AnnouncedAt: time.Now()}
	b.SaveResetsStatus(s)
	b.CodexHealth(nil)
	if at, stale := b.resetSignal("codex", n, seen); !at.IsZero() || stale {
		t.Fatalf("banked reset: %v, stale=%v", at, stale)
	}
	s.Data.LatestReset.ResetType = "regular"
	b.SaveResetsStatus(s)
	if at, _ := b.resetSignal("codex", n, seen); !at.Equal(s.Data.LatestReset.AnnouncedAt) {
		t.Fatalf("missing confirmation: %v", at)
	}
	if at, _ := b.resetSignal("claude", n, seen); !at.IsZero() {
		t.Fatalf("cross-platform confirmation: %v", at)
	}
}

func TestResetSignalSourceHealth(t *testing.T) {
	b := newTestBot(newFakeStore())
	p := "antigravity"
	n := &upcoming{At: time.Now().Add(-time.Hour)}
	b.health(p, "预告接口", nil)
	b.put("history:"+p, history{Checked: time.Now()})
	b.health(p, "Reset Tracker", errors.New("offline"))
	b.put("health:"+p+":Antigravity Resets", sourceCheck{At: time.Now().Add(-time.Hour), OK: true})
	if _, stale := b.resetSignal(p, n, time.Time{}); !stale {
		t.Fatal("only forecast API is fresh")
	}
	b.health(p, "Antigravity Resets", nil)
	if _, stale := b.resetSignal(p, n, time.Time{}); stale {
		t.Fatal("a reset feed recovered")
	}
}
