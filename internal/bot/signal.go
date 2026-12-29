package bot

import (
	"time"

	"github.com/SteloTech/ResetBell/internal/resets"
)

// resetSignal returns a confirmation timestamp, not an exact execution time:
// RSS publication and Codex's announced_at may lag the actual reset.
func (b *Bot) resetSignal(p string, n *upcoming, seen time.Time) (actual time.Time, stale bool) {
	now := time.Now()
	h, err := b.load(p)
	stale = !b.resetSourcesFresh(p, now, h.Checked)
	if n == nil || (seen.IsZero() && n.At.IsZero()) {
		return
	}

	// An early reset must follow our first observation of this forecast.
	// Without that baseline, only trust confirmations at or after its ETA.
	// One post can confirm the first round and announce a second.
	forecastID := resets.PostID(n.URL, n.EventID)
	consider := func(at time.Time, id string) {
		if forecastID != "" && forecastID == id && at.Before(n.At) {
			return
		}
		if at.IsZero() || at.After(now) {
			return
		}
		if seen.IsZero() {
			if at.Before(n.At) {
				return
			}
		} else if !at.After(seen) {
			return
		}
		// Keep the first matching event even after a later reset arrives.
		if actual.IsZero() || at.Before(actual) {
			actual = at
		}
	}

	if err == nil {
		for _, e := range h.Rows {
			if e.Kind == "已重置" {
				consider(e.At, resets.PostID(e.Link, ""))
			}
		}
	}
	if p == "codex" {
		if s := b.loadResetsStatus(); s != nil {
			if r := s.Data.LatestReset; r != nil && r.ResetType != "banked" {
				consider(r.AnnouncedAt, resets.PostID(r.Source.URL, r.ID))
			}
		}
	}
	return
}

// A forecast-only endpoint cannot confirm execution. Any healthy reset
// feed suffices; an explicit failure takes precedence over its saved cache.
func (b *Bot) resetSourcesFresh(p string, now, checked time.Time) bool {
	fresh := func(t time.Time) bool {
		return !t.After(now) && now.Sub(t) <= 10*time.Minute
	}
	observed := false
	healthy := func(site string) bool {
		var check sourceCheck
		if !b.get("health:"+p+":"+site, &check) {
			return false
		}
		observed = true
		return check.OK && fresh(check.At)
	}
	if p == "codex" && healthy("Codex Resets") {
		return true
	}
	for _, src := range sources(p) {
		if healthy(src.site) {
			return true
		}
	}
	return !observed && fresh(checked)
}
