package bot

import (
	"context"
	"fmt"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"log/slog"
	"strings"
	"time"
	_ "time/tzdata"
)

type preferences struct {
	MentionAll bool
	Off        map[string]bool
	ResetSince map[string]time.Time
	Lead       int
	Quiet      bool
	Zone       string
}

func (b *Bot) prefs() preferences {
	var p preferences
	b.get("menu_prefs", &p)
	if p.Off == nil {
		p.Off = map[string]bool{}
	}
	return p
}
func (b *Bot) allow(product string, now time.Time) bool {
	return b.prefs().allows(product, now)
}
func (p preferences) allows(product string, now time.Time) bool {
	if p.Off[product] {
		return false
	}
	if p.Quiet {
		loc, err := time.LoadLocation(p.Zone)
		if err == nil {
			h := now.In(loc).Hour()
			return h >= 8 && h < 22
		}
	}
	return true
}
func (b *Bot) settings() *feishu.Card {
	return settingsCard(b.prefs())
}
func settingsCard(p preferences) *feishu.Card {
	c := feishu.NewCard("提醒设置", "blue")
	var options []choice
	var states []string
	for _, k := range products {
		name := names[k]
		state, verb, prefix := "已开启", "关闭", "pref_off_"
		if p.Off[k] {
			state, verb, prefix = "已关闭", "开启", "pref_on_"
		}
		states = append(states, statusLabel(state)+"  "+name)
		options = append(options, choice{verb + " " + name + " 通知", prefix + k})
	}
	c.Markdown("**平台通知**\n" + strings.Join(states, "\n"))
	options = append(options, choice{"关闭全部推送", "pref_stop"})
	dropdown(c, "platform_menu", "调整平台推送", options...)
	lead := "关闭"
	if p.Lead > 0 {
		lead = fmt.Sprintf("提前 %d 分钟", p.Lead)
		if p.Lead == 60 {
			lead = "提前 1 小时"
		}
	}
	dropdown(c, "lead_menu", "额外提醒 · "+lead, choice{"关闭额外提醒", "pref_none"}, choice{"提前 15 分钟", "pref_15"}, choice{"提前 1 小时", "pref_60"})
	quiet := "关闭"
	if p.Quiet {
		quiet = "开启 · " + p.Zone
	}
	dropdown(c, "quiet_menu", "夜间免打扰 · "+quiet, choice{"开启夜间免打扰", "pref_quiet_on"}, choice{"关闭夜间免打扰", "pref_quiet_off"})
	c.MarkdownAligned("仅影响当前会话。免打扰时段 22:00–08:00，提醒不补发。", "left", "footnote")
	return c
}
func (b *Bot) ChangePreference(a, zone string) (string, *feishu.Card) {
	b.prefsMu.Lock()
	defer b.prefsMu.Unlock()
	p := b.prefs()
	if !applyPreference(&p, a, zone) {
		return "", nil
	}
	b.put("menu_prefs", p)
	return "提醒设置已更新", b.settings()
}
func (p *preferences) setOff(product string, off bool) {
	if p.Off[product] && !off {
		if p.ResetSince == nil {
			p.ResetSince = make(map[string]time.Time)
		}
		p.ResetSince[product] = time.Now()
	}
	p.Off[product] = off
}

func applyPreference(p *preferences, a, zone string) bool {
	switch a {
	case "pref_stop":
		p.MentionAll = false
		for _, k := range products {
			p.Off[k] = true
		}
		p.Lead = 0
	case "pref_none":
		p.Lead = 0
	case "pref_15":
		p.Lead = 15
	case "pref_60":
		p.Lead = 60
	case "pref_quiet", "pref_quiet_on", "pref_quiet_off":
		p.Quiet = a == "pref_quiet_on" || (a == "pref_quiet" && !p.Quiet)
		if p.Quiet {
			if _, err := time.LoadLocation(zone); err != nil || zone == "" {
				zone = "Asia/Shanghai"
			}
			p.Zone = zone
		}
	case "pref_on_codex", "pref_off_codex", "pref_on_claude", "pref_off_claude", "pref_on_antigravity", "pref_off_antigravity":
		parts := strings.Split(a, "_")
		p.setOff(parts[2], parts[1] == "off")
	case "pref_codex", "pref_claude", "pref_antigravity":
		k := a[5:]
		p.setOff(k, !p.Off[k])
	default:
		return false
	}
	return true
}
func (b *Bot) RunExtras(ctx context.Context) {
	go func() {
		for ctx.Err() == nil {
			b.refreshModels(ctx)
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Minute):
			}
		}
	}()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			b.remind(ctx, now)
			b.remindGuests(ctx, now)
		}
	}
}
func (b *Bot) remind(ctx context.Context, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	prefs := b.prefs()
	if prefs.Lead == 0 {
		return
	}
	for _, p := range products {
		if !b.allow(p, now) {
			continue
		}
		n, _ := b.forecast(p)
		if n == nil || !n.At.After(now) || n.At.Sub(now) > time.Duration(prefs.Lead)*time.Minute {
			continue
		}
		if err := b.sendDue(ctx, p, n, now); err != nil {
			slog.Warn("提前提醒发送失败", "product", p, "err", err)
		}
	}
}

// Both paths hold b.mu through the send and checkpoint. Inside the lead
// window the announcement also fulfills the reminder, in either order.
func (b *Bot) sendDue(ctx context.Context, p string, n *upcoming, now time.Time) error {
	key := "advance:" + p + ":" + n.reminderID()
	legacy := fmt.Sprintf("advance:%s:%d", p, n.At.Unix())
	if seen, err := b.lookupReminder(key, legacy); seen || err != nil {
		return err
	}
	c := b.notice(p, n)
	c.DeliveryKey = key
	if err := b.client.SendCard(ctx, c); err != nil {
		return err
	}
	return b.st.SetKV(key, fmt.Sprintf("%q", now.Format(time.RFC3339Nano)))
}

func (b *Bot) sendAnnouncement(ctx context.Context, p string, n *upcoming, c *feishu.Card) error {
	now := time.Now()
	prefs := b.prefs()
	if !prefs.allows(p, now) {
		return nil
	}
	if n != nil && prefs.Lead > 0 && n.At.After(now) && n.At.Sub(now) <= time.Duration(prefs.Lead)*time.Minute {
		return b.sendDue(ctx, p, n, now)
	}
	return b.client.SendCard(ctx, c)
}
