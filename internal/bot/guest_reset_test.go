package bot

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestGuestExecutedReset(t *testing.T) {
	for _, tc := range []struct {
		name              string
		executed          bool
		afterSubscription bool
		want              int
	}{
		{"new reset without forecast", true, true, 1},
		{"late discovery of old reset", true, false, 0},
		{"executed notifications disabled", false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := newFakeStore()
			r := &queryRecorder{}
			b := New(r, st)
			b.Executed = tc.executed
			if err := st.SetKV("private:test", "1"); err != nil {
				t.Fatal(err)
			}
			if msg, c := b.changeFor("test", "pref_on_antigravity", "UTC"); c == nil {
				t.Fatal(msg)
			}
			now := time.Now().Add(3 * time.Minute)
			at := now.Add(-time.Minute)
			if !tc.afterSubscription {
				at = now.Add(-5 * time.Minute)
			}
			e := event{Kind: "已重置", At: at, Link: "https://x.com/example/status/123", Site: "Antigravity Resets"}
			h := history{Since: now.Add(-time.Hour), Checked: now, Rows: []event{e}}
			b.put("history:antigravity", h)
			b.remindGuests(ctx, now)
			if len(r.cards) != tc.want {
				t.Fatalf("got %d cards, want %d", len(r.cards), tc.want)
			}
			if tc.want == 1 {
				if r.target != "test" || !strings.Contains(r.cards[0].Header.Title.Content, "Antigravity") {
					t.Fatalf("unexpected target %q or title %q", r.target, r.cards[0].Header.Title.Content)
				}
			}

			// A second tracker reports the same post after the bot restarts.
			b = New(r, st)
			b.Executed = tc.executed
			h.Rows[0].Site = "Reset Tracker"
			h.Rows[0].Link = "https://twitter.com/example/status/123?s=20"
			h.Checked = now.Add(time.Minute)
			b.put("history:antigravity", h)
			b.remindGuests(ctx, h.Checked)
			if len(r.cards) != tc.want {
				t.Fatalf("after restart got %d cards, want %d", len(r.cards), tc.want)
			}
		})
	}
}

func TestMutedBatchDoesNotReplay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &queryRecorder{}
	b := New(r, newFakeStore())
	b.Window = time.Hour
	b.put("history:antigravity", history{Since: time.Now().Add(-time.Hour)})
	e := event{Kind: "已重置", At: time.Now(), Link: "https://x.com/example/status/123"}
	if err := b.merge(ctx, "antigravity", []event{e}, true); err != nil {
		t.Fatal(err)
	}
	b.ChangePreference("pref_off_antigravity", "UTC")
	if err := b.flush(ctx); err != nil {
		t.Fatal(err)
	}
	b.ChangePreference("pref_on_antigravity", "UTC")
	if err := b.merge(ctx, "antigravity", []event{e}, true); err != nil {
		t.Fatal(err)
	}
	if len(r.cards) != 0 || len(b.pending) != 0 {
		t.Fatal("muted notification replayed")
	}
}
