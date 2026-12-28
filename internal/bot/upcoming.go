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
				return &upcoming{EventID: s.ID, At: s.ScheduledFor, URL: s.Source.URL, Deadline: strings.Contains(" "+strings.ToLower(s.Text), " by ")}, ""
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
func (b *Bot) next(product string) *feishu.Card {
	title := "下次重置"
	if product != "" {
		title = names[product] + " · 下次重置"
	}
	c := feishu.NewCard(title, "blue")
	first := true
	var until time.Time
	for _, p := range []string{"codex", "antigravity", "claude"} {
		if product != "" && p != product {
			continue
		}
		if !first {
			c.HR()
		}
		first = false
		n, msg := b.forecast(p)
		key := b.icon(p)
		label := names[p]
		if n == nil {
			c.ProductLine("**"+label+"**　<font color='grey'>"+msg+"</font>", key)
		} else {
			var remaining time.Duration
			line := "已发布预告，具体时间待确认"
			if !n.At.IsZero() {
				when := localDateTime(n.At)
				if n.Deadline {
					when += " 前"
				}
				if left := time.Until(n.At); left > 0 {
					line = when
					remaining = left
					if n.At.After(until) {
						until = n.At
					}
				} else {
					line = "预告时间已过，等待新安排"
				}
			}
			c.ProductLine("**"+label+"**　<text_tag color='blue'>重置预告</text_tag>\n"+line, key)
			if remaining > 0 {
				c.Countdown(remaining)
			}
			if u, err := url.Parse(n.URL); err == nil && u.Scheme == "https" && u.Hostname() != "" {
				host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
				switch host {
				case "x.com", "twitter.com", "mobile.twitter.com":
					host = "X.com"
				}
				c.MarkdownAligned("[来源("+host+")]("+u.String()+")", "center", "footnote")
			}
		}
	}

	if !until.IsZero() {
		c.MarkdownAligned("最近刷新 "+localDateTime(time.Now()), "left", "footnote")
		c.OnSent = func(chat, id string) { b.trackView(chat, id, product, until, c.Navigation) }
	}
	return c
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
