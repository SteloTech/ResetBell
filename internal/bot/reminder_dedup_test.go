package bot

import (
	"context"
	"testing"
	"github.com/SteloTech/ResetBell/internal/resets"
	"time"
)

func TestReminderTimeCorrection(t *testing.T) {
	for _, guest := range []bool{false, true} {
		st := newFakeStore()
		r := &queryRecorder{}
		b := New(r, st)
		ctx := context.Background()
		if guest {
			st.SetKV("private:test", "1")
			b.changeFor("test", "pref_on_codex", "UTC")
			b.changeFor("test", "pref_60", "UTC")
		} else {
			b.ChangePreference("pref_60", "UTC")
		}
		now := time.Now().Truncate(time.Minute)
		send := func(url string, left time.Duration, elapsed time.Duration) {
			b = New(r, st)
			s := &resets.Status{}
			s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: now.Add(left), Source: resets.Source{URL: url}}
			b.SaveResetsStatus(s)
			if guest {
				b.remindGuests(ctx, now.Add(elapsed))
			} else {
				b.remind(ctx, now.Add(elapsed))
			}
		}
		send("https://x.com/thsottiaux/status/2136595292728484104", 13*time.Minute+15*time.Second, 0)
		send("https://twitter.com/thsottiaux/status/2136595292728484104?s=20", 10*time.Minute+41*time.Second, 2*time.Minute)
		if len(r.cards) != 1 {
			t.Errorf("guest=%v got %d cards for one post", guest, len(r.cards))
		}
		send("https://x.com/thsottiaux/status/2136995950824673692", 10*time.Minute+41*time.Second, 3*time.Minute)
		if len(r.cards) != 2 {
			t.Errorf("guest=%v lost new post", guest)
		}
	}
}

func TestLegacyReminderAndSourceID(t *testing.T) {
	st := newFakeStore()
	b := New(&queryRecorder{}, st)
	n := &upcoming{EventID: "ABC", At: time.Unix(1798324595, 0)}
	key := "advance:codex:" + n.reminderID()
	if key != "advance:codex:post:ABC" {
		t.Fatal(key)
	}
	st.SetKV("advance:codex:1798324595", "sent")
	if !b.reminderSeen(key, "advance:codex:1798324595") || !b.reminderSeen(key, "advance:codex:1798324441") {
		t.Fatal("legacy reminder replayed")
	}
}
