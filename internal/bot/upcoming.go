package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type upcoming struct {
	EventID  string
	At       time.Time
	URL      string
	Deadline bool
}
type agState struct {
	Checked time.Time
	Next    *upcoming
}

const agKey = "antigravity:upcoming"

func (b *Bot) forecast(p string) (*upcoming, string) {
	h, _ := b.load(p)
	missing := "暂无公开预告"
	if h.Checked.IsZero() {
		missing = "等待同步"
	} else if time.Since(h.Checked) > 10*time.Minute {
		missing = "数据未更新，暂时无法确认"
	}
	switch p {
	case "codex":
		if status := b.loadResetsStatus(); status != nil {
			if s := status.Data.ScheduledReset; s != nil {
				if !s.ScheduledFor.IsZero() && !s.ScheduledFor.After(time.Now()) {
					return nil, "预告时间已过，等待新安排"
				}
				return scheduledForecast(s), ""
			}
		}
	case "antigravity":
		var state agState
		raw, ok, _ := b.st.GetKV(agKey)
		if !ok || json.Unmarshal([]byte(raw), &state) != nil {
			return nil, "等待同步"
		}
		if time.Since(state.Checked) > 10*time.Minute {
			return nil, "数据未更新，暂时无法确认"
		}
		return state.Next, "暂无公开预告"
	}
	for _, e := range h.Rows {
		if e.Kind == "已重置" {
			break
		}
		if e.Kind == "预告" && time.Since(e.At) < 24*time.Hour {
			return &upcoming{URL: e.Link}, ""
		}
	}
	return nil, missing
}

const confirmationTimeout = 12 * time.Hour

func (t clockTimer) presumed(now time.Time) bool {
	return t.Confirmed.IsZero() && !t.Forecast.At.IsZero() && now.Sub(t.Forecast.At) >= confirmationTimeout
}

type clockTimer struct {
	Forecast        upcoming
	Seen, Confirmed time.Time
}
type clockTimers [3]clockTimer

// Remember the first observation across polls and restarts. Do not revive
// schedules withdrawn before their ETA when a new query arrives later.
func (b *Bot) rememberSchedule(p string, n *upcoming) {
	key := "clock_last:" + p
	var last clockTimer
	b.get(key, &last)
	now := time.Now()
	if n == nil || n.At.IsZero() {
		if last.Forecast.At.After(now) || (n != nil && !last.Forecast.At.IsZero() && n.reminderID() != last.Forecast.reminderID()) {
			b.put(key, clockTimer{})
		}
		return
	}
	if last.Forecast.At.IsZero() || last.Forecast.reminderID() != n.reminderID() {
		last = clockTimer{}
		if n.At.After(now) {
			last.Seen = now
		}
	}
	if last.Forecast != *n {
		last.Forecast = *n
		b.put(key, last)
	}
}

func (b *Bot) next(product string) *feishu.Card {
	c, _ := b.renderClock(product, &clockTimers{})
	return c
}

// Keep timed forecasts on the original message, independently of the
// notification pipeline. A disappearing schedule is not proof of a reset.
func (b *Bot) clockForecast(p string, t *clockTimer, now time.Time) (*upcoming, string, bool) {
	n, msg := b.forecast(p)
	if p == "codex" {
		if s := b.loadResetsStatus(); s != nil {
			if r := s.Data.ScheduledReset; r != nil && !r.ScheduledFor.IsZero() {
				n = scheduledForecast(r)
			}
		}
	}
	var last clockTimer
	b.get("clock_last:"+p, &last)
	// A newly published schedule can precede the ETA feed. Never attach
	// the previous round's elapsed time to a different announcement.
	previous := last.Forecast
	if previous.At.IsZero() {
		previous = t.Forecast
	}
	if n != nil && !n.At.IsZero() {
		previous = *n
	}
	if !previous.At.IsZero() && !previous.At.After(now) && (n == nil || !n.At.IsZero() || n.reminderID() == previous.reminderID()) {
		h, _ := b.load(p)
		for _, e := range h.Rows {
			if !e.At.After(previous.At) || e.Kind == "已重置" {
				break
			}
			if e.Kind == "预告" && !e.At.After(now) && now.Sub(e.At) < 24*time.Hour {
				candidate := &upcoming{URL: e.Link}
				if candidate.reminderID() != previous.reminderID() {
					n = candidate
				}
				break
			}
		}
	}
	if n != nil && n.At.IsZero() && n.reminderID() != previous.reminderID() {
		*t = clockTimer{Forecast: *n}
		return n, msg, false
	}
	if (n == nil || n.At.IsZero()) && !previous.At.IsZero() && !previous.At.After(now) && now.Sub(previous.At) < clockLifetime {
		n = &previous
	}
	if n != nil && !n.At.IsZero() && now.Sub(n.At) < clockLifetime {
		if t.Forecast.At.IsZero() || t.Forecast.reminderID() != n.reminderID() {
			*t = clockTimer{}
			if !last.Seen.IsZero() && last.Forecast.reminderID() == n.reminderID() {
				t.Seen = last.Seen
			} else if n.At.After(now) {
				t.Seen = now
			}
		}
		t.Forecast = *n
	} else if t.Forecast.At.IsZero() {
		if n != nil && !n.At.IsZero() {
			return nil, "暂无公开预告", false
		}
		return n, msg, false
	}
	at, stale := b.resetSignal(p, &t.Forecast, t.Seen)
	if t.Confirmed.IsZero() {
		t.Confirmed = at
	}
	if t.Confirmed.IsZero() && t.Forecast.At.After(now) && (n == nil || n.At.IsZero()) && msg != "数据未更新，暂时无法确认" {
		*t = clockTimer{}
		return n, msg, false
	}
	return &t.Forecast, msg, stale
}

func scheduledForecast(s *resets.Scheduled) *upcoming {
	return &upcoming{EventID: s.ID, At: s.ScheduledFor, URL: s.Source.URL, Deadline: strings.Contains(" "+strings.ToLower(s.Text), " by ")}
}

func (b *Bot) renderClock(product string, timers *clockTimers) (*feishu.Card, bool) {
	title := "下次重置"
	if product != "" {
		title = names[product] + " · " + title
	}
	c := feishu.NewCard(title, "blue")
	now := time.Now()
	active, confirmed, waiting, presumed := false, false, false, false
	for i, p := range products {
		if product != "" && p != product {
			continue
		}
		if len(c.Body.Elements) > 0 {
			c.HR()
		}
		t := &timers[i]
		tracked := !t.Forecast.At.IsZero()
		n, msg, stale := b.clockForecast(p, t, now)
		key, label := b.icon(p), "**"+names[p]+"**　"
		if !tracked && (!t.Confirmed.IsZero() || t.presumed(now)) {
			n, msg = nil, "暂无公开预告"
			*t = clockTimer{}
		}
		if n == nil {
			c.ProductLine(label+"<font color='grey'>"+msg+"</font>", key)
			continue
		}
		when := localDateTime(n.At)
		if n.Deadline {
			when += " 前"
		}
		switch {
		case n.At.IsZero():
			active = true
			c.ProductLine(label+"<text_tag color='blue'>重置预告</text_tag>\n具体时间待确认", key)
		case !t.Confirmed.IsZero():
			confirmed = true
			diff := t.Confirmed.Sub(n.At)
			offset := "与预计时间一致"
			if diff > 0 {
				offset = "比预计时间晚 " + fmtRelDuration(diff) + " 确认"
			}
			if diff < 0 {
				offset = "比预计时间早 " + fmtRelDuration(-diff) + " 确认"
			}
			c.ProductLine(label+"<text_tag color='green'>已确认重置</text_tag>\n确认时间 "+localDateTime(t.Confirmed)+"\n"+offset, key)
		case t.presumed(now):
			presumed = true
			c.ProductLine(label+"<text_tag color='neutral'>推定已重置</text_tag>\n预计时间 "+when+"\n已过 12 小时，未收到确认信号。", key)
		case n.At.After(now):
			active = true
			c.ProductLine(label+"<text_tag color='blue'>重置预告</text_tag>\n"+when, key)
			c.Countdown(n.At.Sub(now))
		default:
			active, waiting = true, true
			c.ProductLine(label+"<text_tag color='orange'>等待确认</text_tag>\n预计时间 "+when, key)
			c.MarkdownAligned("已超出预计时间", "center", "footnote")
			c.Elapsed(now.Sub(n.At))
		}
		if u, err := url.Parse(n.URL); err == nil && u.Scheme == "https" && u.Hostname() != "" {
			host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
			if host == "x.com" || host == "twitter.com" || host == "mobile.twitter.com" {
				host = "X.com"
			}
			c.MarkdownAligned("[来源("+host+")]("+u.String()+")", "center", "footnote")
		}
		if stale && t.Confirmed.IsZero() {
			c.MarkdownAligned("数据源异常，暂时无法核实重置状态", "center", "footnote")
		}
	}
	if waiting {
		c.Header.Template = "orange"
		c.Header.Title.Content = strings.Replace(title, "下次重置", "等待重置确认", 1)
	}
	if presumed && !active {
		c.Header.Template = "grey"
		result := "推定已重置"
		if confirmed {
			result = "重置结果"
		}
		c.Header.Title.Content = strings.Replace(title, "下次重置", result, 1)
	} else if confirmed && !active {
		c.Header.Template = "green"
		c.Header.Title.Content = strings.Replace(title, "下次重置", "已确认重置", 1)
	}
	if active {
		c.MarkdownAligned("最近刷新 "+localDateTime(now), "left", "footnote")
		c.OnSent = func(chat, id string) {
			b.trackView(chat, id, product, time.Now().Add(clockLifetime), c.Navigation, *timers)
		}
	}
	return c, (confirmed || presumed) && !active
}
func mapAction(p string) string {
	if p == "" {
		return "menu"
	}
	return p
}

func (b *Bot) MonitorUpcoming(ctx context.Context, push bool) {
	for ctx.Err() == nil {
		err := b.checkAG(ctx, push)
		b.health("antigravity", "预告接口", err)
		if err != nil {
			slog.Warn("Antigravity 预告同步失败", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
	}
}
func (b *Bot) checkAG(ctx context.Context, push bool) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://antigravity-resets.com/api/v1/status", nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var body struct {
		Service       string
		UpcomingReset json.RawMessage
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return err
	}
	if body.Service != "antigravity-resets" || len(body.UpcomingReset) == 0 {
		return fmt.Errorf("无效预告响应")
	}
	state := agState{Checked: time.Now()}
	var key string
	if string(body.UpcomingReset) != "null" {
		var u struct{ URL, ID, ScheduledFor string }
		if err = json.Unmarshal(body.UpcomingReset, &u); err != nil {
			return err
		}
		at, _ := time.Parse(time.RFC3339, u.ScheduledFor)
		id := resets.PostID(u.URL, u.ID)
		if id == "" {
			id = at.UTC().Format("2006-01-02")
		}
		if resets.PostID(u.URL, "") == "" {
			u.URL = "https://antigravity-resets.com/"
		}
		state.Next = &upcoming{At: at, URL: u.URL, EventID: u.ID}
		key = "antigravity:sched:" + id
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rememberSchedule("antigravity", state.Next)
	data, _ := json.Marshal(state)
	if err = b.st.SetKV(agKey, string(data)); err != nil {
		return err
	}
	if !push || state.Next == nil || (!state.Next.At.IsZero() && state.Next.At.Before(time.Now())) {
		return nil
	}
	if _, ok, err := b.st.GetKV("sent:" + key); ok || err != nil {
		return err
	}
	c := b.notice("antigravity", state.Next)
	c.DeliveryKey = key
	if err = b.sendAnnouncement(ctx, "antigravity", state.Next, c); err != nil {
		return err
	}
	return b.st.SetKV("sent:"+key, "Antigravity Resets")
}

// Feishu renders both date and time in the viewer's timezone.
func localDateTime(t time.Time) string {
	return fmt.Sprintf("<local_datetime millisecond='%[1]d' format_type='date_short'></local_datetime> <local_datetime millisecond='%[1]d' format_type='time'></local_datetime>", t.UnixMilli())
}
