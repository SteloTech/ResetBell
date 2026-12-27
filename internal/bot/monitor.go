package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"sort"
	"strings"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
	"time"
)

var names = map[string]string{"codex": "Codex", "claude": "Claude", "antigravity": "Antigravity"}

type history struct {
	Since, Checked time.Time
	Rows           []event
}

func (b *Bot) load(p string) (history, error) {
	var h history
	raw, ok, err := b.st.GetKV("history:" + p)
	if err == nil && ok {
		err = json.Unmarshal([]byte(raw), &h)
	}
	return h, err
}
func (b *Bot) Monitor(ctx context.Context, p string, push bool) {
	for _, src := range sources(p) {
		go func() {
			for ctx.Err() == nil {
				rows, err := src.read(ctx)
				b.health(p, src.site, err)
				if err == nil {
					err = b.merge(ctx, p, rows, push)
				}
				if err != nil {
					slog.Warn("公告同步失败", "product", p, "site", src.site, "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Minute):
				}
			}
		}()
	}
}

// Serialize competing sources through the SQLite checkpoint and the send.
func (b *Bot) merge(ctx context.Context, p string, rows []event, push bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	h, err := b.load(p)
	if err != nil {
		return err
	}
	h.Checked = time.Now()
	if h.Since.IsZero() {
		h.Since = h.Checked
	}
	known := map[string]int{}
	for i, e := range h.Rows {
		known[e.key()] = i
	}
	for _, e := range rows {
		k := e.key()
		if k == "" {
			continue
		}
		if i, ok := known[k]; ok {
			prev := &h.Rows[i]
			if prev.Seen == nil {
				prev.Seen = map[string]time.Time{}
			}
			if _, ok := prev.Seen[e.Site]; !ok {
				prev.Seen[e.Site] = h.Checked
				if first, ok := prev.Seen[prev.Site]; ok && e.At.After(h.Since) {
					slog.Info("多源公告核对", "product", p, "key", k, "first", prev.Site, "also", e.Site, "delay", h.Checked.Sub(first))
				}
			}
			if h.Rows[i].Scope == "" {
				h.Rows[i].Scope = e.Scope
			}
			continue
		}
		e.Seen = map[string]time.Time{e.Site: h.Checked}
		known[k] = len(h.Rows)
		h.Rows = append(h.Rows, e)
	}
	sort.SliceStable(h.Rows, func(i, j int) bool { return h.Rows[i].At.After(h.Rows[j].At) })
	if len(h.Rows) > 60 {
		h.Rows = h.Rows[:60]
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err = b.st.SetKV("history:"+p, string(raw)); err != nil {
		return err
	}
	for _, e := range h.Rows {
		if !push || !e.At.After(h.Since) || e.At.Before(h.Checked.Add(-24*time.Hour)) || e.At.After(h.Checked) {
			continue
		}
		if p == "codex" && e.Kind == "预告" && !b.Scheduled {
			continue
		}
		if e.Kind != "预告" && !b.Executed {
			continue
		}
		key := p + ":" + e.key()
		if _, ok, err := b.st.GetKV("sent:" + key); err != nil {
			return err
		} else if ok {
			continue
		}
		if b.Window > 0 && e.Kind != "预告" {
			b.enqueue(ctx, key, p, e)
			continue
		}
		c := feishu.NewCard(names[p]+" "+e.Kind, noticeColor(e.Kind == "已重置")).WithPreview()
		c.DeliveryKey = key
		if e.Kind == "预告" {
			n, _ := b.forecast(p)
			if n == nil || resets.PostID(n.URL, "") != resets.PostID(e.Link, "") {
				n = &upcoming{URL: e.Link}
			}
			c = b.notice(p, n)
			c.DeliveryKey = key
		} else {

			c.Markdown(e.line())
		}
		if b.allow(p, time.Now()) {
			if err := b.client.SendCard(ctx, c); err != nil {
				return err
			}
		}
		if err := b.st.SetKV("sent:"+key, e.Site); err != nil {
			return err
		}
		slog.Info("重置公告已处理", "event", key, "first", e.Site)
	}
	return nil
}
func (e event) summary(name string) string {
	color, label, tip := "green", "已重置", "可到用量页查看更新后的额度。"
	switch e.Kind {
	case "预告":
		color, label, tip = "blue", "重置预告", "尚未确认完成，请等待后续公告。"
	case "可领取重置机会":
		color, label, tip = "orange", "需手动领取", "请查原帖确认领取期限和入口，额度不会自动恢复。"
	}
	scope := strings.TrimSpace(e.Scope)
	if scope == "" || strings.HasPrefix(strings.ToLower(scope), "not stated") {
		scope = "适用范围未说明"
	} else {
		scope = "适用范围：" + html.EscapeString(scope)
	}
	return fmt.Sprintf("**%s**　<text_tag color='%s'>%s</text_tag>　%s\n%s\n%s", name, color, label, localDateTime(e.At), scope, tip)
}
func (e event) links() string {
	credit := fmt.Sprintf("[查看原帖](%s) · [%s](%s)", e.Link, e.Site, e.Page)
	if len(e.Seen) > 1 {
		credit += fmt.Sprintf(" · %d 站收录", len(e.Seen))
	}
	if _, ok := e.Seen["Retro AI Tracker"]; ok && e.Site != "Retro AI Tracker" {
		credit += " · [Retro AI Tracker](https://retroaitracker.com)"
	}
	return credit
}
func (e event) line() string {
	return e.summary("公告") + "\n" + e.links()
}
func (b *Bot) recent(p string) *feishu.Card {
	c := feishu.NewCard(names[p]+" · 近期重置", "blue")
	dropdown(c, "view_menu", "切换平台", choice{"Codex 历史", "history_codex"}, choice{"Antigravity 历史", "history_antigravity"}, choice{"Claude 历史", "history_claude"})

	h, err := b.load(p)
	if err != nil || len(h.Rows) == 0 {
		c.Markdown("暂未取得公告，请稍后刷新。")
	} else {

		for i, e := range h.Rows[:min(5, len(h.Rows))] {
			if i > 0 {
				c.HR()
			}
			c.Markdown(e.line())
		}
		note := "最近同步 " + localDateTime(h.Checked)
		if time.Since(h.Checked) > 10*time.Minute {
			note = "⚠️ 数据可能已过期 · " + note
		}
		c.MarkdownAligned(note, "left", "footnote")
	}

	return c
}

// SendCard shares the delivery ledger with the original Codex poller.
func (b *Bot) SendCard(ctx context.Context, c *feishu.Card) error {
	if c.DeliveryKey == "" {
		return b.client.SendCard(ctx, c)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.HasPrefix(c.DeliveryKey, "sched:") {
		if n, _ := b.forecast("codex"); n != nil {
			if !n.At.IsZero() && !n.At.After(time.Now()) {
				return nil
			}
			next := b.notice("codex", n)
			next.DeliveryKey = c.DeliveryKey
			c = next
		}
	}
	c.DeliveryKey = "codex:" + c.DeliveryKey
	if _, pending := b.pending[c.DeliveryKey]; pending {
		return nil
	}
	k := "sent:" + c.DeliveryKey
	if _, ok, err := b.st.GetKV(k); err != nil || ok {
		return err
	}
	if b.allow("codex", time.Now()) {
		if err := b.client.SendCard(ctx, c); err != nil {
			return err
		}
	}
	return b.st.SetKV(k, "Codex Resets")
}

func (b *Bot) RecordCodex(ctx context.Context, s *resets.Status) {
	if r := s.Data.LatestReset; r != nil {
		kind := "已重置"
		if r.ResetType == "banked" {
			kind = "可领取重置机会"
		}
		if err := b.merge(ctx, "codex", []event{{At: r.AnnouncedAt, Kind: kind, Link: r.Source.URL, Site: "Codex Resets", Page: "https://codex-resets.com"}}, true); err != nil {
			slog.Warn("Codex 同步失败", "err", err)
		}
	}
}
