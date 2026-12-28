package bot

import (
	"context"
	"testing"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
)

func TestCodexFirstSeenInsideReminderWindow(t *testing.T) {
	for _, tc := range []struct {
		name          string
		reminderFirst bool
		until         time.Duration
		want          int
	}{
		{"announcement first", false, 55 * time.Minute, 1},
		{"reminder first", true, 55 * time.Minute, 1},
		{"early announcement still gets reminder", false, 3 * time.Hour, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := newFakeStore()
			r := &queryRecorder{}
			b := New(r, st)
			b.ChangePreference("pref_60", "UTC")
			now := time.Now().Truncate(time.Second)
			s := &resets.Status{}
			n := &resets.Scheduled{ID: "123", ScheduledFor: now.Add(tc.until), Source: resets.Source{URL: "https://x.com/example/status/123"}}
			s.Data.ScheduledReset = n
			b.SaveResetsStatus(s)
			if tc.reminderFirst {
				b.remind(ctx, now)
			}
			announce := func() {
				card := feishu.NewCard("Codex", "orange")
				card.DeliveryKey = "sched:" + resets.PostID(n.Source.URL, n.ID)
				if err := b.SendCard(ctx, card); err != nil {
					t.Fatal(err)
				}
			}
			announce()
			b.remind(ctx, now)
			if len(r.cards) != 1 {
				t.Fatalf("expected one initial card, got %d", len(r.cards))
			}
			// Restart and run both paths again when the deadline is 54 minutes away.
			b = New(r, st)
			announce()
			b.remind(ctx, n.ScheduledFor.Add(-54*time.Minute))
			if len(r.cards) != tc.want {
				t.Fatalf("expected %d total cards, got %d", tc.want, len(r.cards))
			}
		})
	}
}
