package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
	"log/slog"
	"strings"
	"time"
)

const subscriberKey = "personal_subscriptions_v1"

func (b *Bot) owner(chat string) bool {
	c, ok := b.client.(chatClient)
	return chat != "" && ok && chat == c.ChatID()
}
func (b *Bot) subscribers() (map[string]preferences, error) {
	all := map[string]preferences{}
	raw, ok, err := b.st.GetKV(subscriberKey)
	if err != nil || !ok {
		return all, err
	}
	if err = json.Unmarshal([]byte(raw), &all); err != nil || all == nil {
		return nil, fmt.Errorf("invalid subscriber records")
	}
	return all, nil
}
func guestPrefs(all map[string]preferences, chat string) preferences {
	if p, ok := all[chat]; ok && p.Off != nil {
		return p
	}
	return preferences{Off: map[string]bool{"codex": true, "antigravity": true, "claude": true}}
}
func (b *Bot) personalSettings(chat string) *feishu.Card {
	if b.owner(chat) {
		return b.settings()
	}
	all, err := b.subscribers()
	if err != nil {
		return feishu.NewCard("暂时无法读取提醒设置", "grey")
	}
	return settingsCard(guestPrefs(all, chat))
}
func (b *Bot) changeFor(chat, a, zone string) (string, *feishu.Card) {
	if b.owner(chat) {
		return b.ChangePreference(a, zone)
	}
	if _, ok, err := b.st.GetKV("private:" + chat); chat == "" || err != nil || !ok {
		return "请先私聊发送「订阅」", nil
	}
	return b.savePreference(chat, a, zone, false)
}
func (b *Bot) savePreference(chat, a, zone string, group bool) (string, *feishu.Card) {
	b.prefsMu.Lock()
	defer b.prefsMu.Unlock()
	all, err := b.subscribers()
	if err != nil {
		return "读取提醒设置失败", nil
	}
	p := guestPrefs(all, chat)
	if group && b.owner(chat) {
		p = b.prefs()
	}
	if loc, e := time.LoadLocation(zone); zone != "" && zone != "Local" && e == nil {
		p.Zone = loc.String()
	}
	if group && (a == "pref_atall_on" || a == "pref_atall_off") {
		p.MentionAll = a == "pref_atall_on"
	} else if !applyPreference(&p, a, zone) {
		return "无效设置", nil
	}
	if group && b.owner(chat) {
		raw, _ := json.Marshal(p)
		if err := b.st.SetKV("menu_prefs", string(raw)); err != nil {
			return "保存失败，请重试", nil
		}
		return "群通知已更新", settingsCard(p)
	}
	if strings.HasPrefix(a, "pref_on_") {
		product := strings.TrimPrefix(a, "pref_on_")
		n, _ := b.forecast(product)
		if n != nil {
			b.put(guestKey(chat, product, n, false), time.Now())
		}
	}
	if a == "pref_stop" {
		delete(all, chat)
		p = guestPrefs(all, chat)
	} else {
		all[chat] = p
	}
	raw, err := json.Marshal(all)
	if err != nil || b.st.SetKV(subscriberKey, string(raw)) != nil {
		return "保存失败，请重试", nil
	}
	return "提醒设置已更新", settingsCard(p)
}

// Use the announcement identity even if a tracker revises the ETA.
func (n *upcoming) reminderID() string {
	if id := resets.PostID(n.URL, n.EventID); id != "" {
		return "post:" + id
	}
	return fmt.Sprint(n.At.Unix())
}

// Recognize a notification already delivered before the key format changed.
func (b *Bot) reminderSeen(key, legacy string) bool {
	seen, err := b.lookupReminder(key, legacy)
	if err != nil {
		slog.Warn("提前提醒记录读取失败", "err", err)
	}
	return seen || err != nil
}

func (b *Bot) lookupReminder(key, legacy string) (bool, error) {
	if _, seen, err := b.st.GetKV(key); seen || err != nil || legacy == "" || key == legacy {
		return seen, err
	}
	raw, seen, err := b.st.GetKV(legacy)
	if seen && err == nil {
		err = b.st.SetKV(key, raw)
	}
	return seen, err
}
func guestKey(chat, product string, n *upcoming, lead bool) string {
	id := resets.PostID(n.URL, "")
	if id == "" && n.At.IsZero() {
		id = n.URL
	}
	if lead {
		id = n.reminderID()
	} else if id == "" {
		id = fmt.Sprint(n.At.Unix())
	}
	return fmt.Sprintf("guest:%s:%s:%t:%s", chat, product, lead, id)
}
func (b *Bot) remindGuests(ctx context.Context, now time.Time) {
	client, ok := b.client.(chatClient)
	if !ok {
		return
	}
	all, err := b.subscribers()
	if err != nil {
		slog.Warn("个人订阅读取失败")
		return
	}
	if len(all) == 0 {
		return
	}
	for _, product := range products {
		if b.Executed && !b.DisabledProducts[product] {
			b.guestResets(ctx, client, all, product, now)
		}
		if product == "codex" && !b.Scheduled {
			continue
		}
		n, _ := b.forecast(product)
		if n == nil || (!n.At.IsZero() && !n.At.After(now)) {
			continue
		}
		for chat, p := range all {
			if ctx.Err() != nil {
				return
			}
			if chat == "" || chat == client.ChatID() || p.Off[product] {
				continue
			}
			lead := p.Lead > 0 && !n.At.IsZero() && n.At.Sub(now) <= time.Duration(p.Lead)*time.Minute
			sent := false
			for _, advance := range []bool{false, true} {
				if advance && !lead {
					continue
				}
				key := guestKey(chat, product, n, advance)
				legacy := ""
				if advance {
					legacy = fmt.Sprintf("guest:%s:%s:true:%d", chat, product, n.At.Unix())
				}
				if b.reminderSeen(key, legacy) {
					continue
				}
				if !p.allows(product, now) || sent {
					b.put(key, now)
					continue
				}
				latest, e := b.subscribers()
				if e != nil || !guestPrefs(latest, chat).allows(product, now) || (advance && latest[chat].Lead != p.Lead) {
					break
				}
				loc, e := time.LoadLocation(p.Zone)
				if e != nil || p.Zone == "" {
					loc = time.FixedZone("CST", 8*3600)
				}
				c := b.noticeAt(product, n, loc)
				c.DeliveryKey = key
				if e := client.ReplyChat(ctx, c, chat); e != nil {
					slog.Warn("个人提醒发送失败", "product", product, "err", e)
					break
				}
				sent = true
				b.put(key, now)
			}
		}
	}
}

// Executed resets are independent of forecasts. Checkpoint per subscriber,
// so a send to the bound chat or another subscriber cannot suppress them.
func (b *Bot) guestResets(ctx context.Context, client chatClient, all map[string]preferences, product string, now time.Time) {
	h, err := b.load(product)
	if err != nil {
		slog.Warn("重置记录读取失败", "product", product, "err", err)
		return
	}
	for _, e := range h.Rows {
		if e.Kind != "已重置" || e.key() == "" || !e.At.After(h.Since) || e.At.After(now) || e.At.Before(now.Add(-24*time.Hour)) {
			continue
		}
		for chat, p := range all {
			if ctx.Err() != nil {
				return
			}
			if chat == "" || chat == client.ChatID() || p.Off == nil || p.Off[product] || !e.At.After(p.ResetSince[product]) {
				continue
			}
			key := "guest:" + chat + ":" + product + ":" + e.key()
			if b.reminderSeen(key, "") {
				continue
			}
			latest, err := b.subscribers()
			if err != nil {
				return
			}
			current := guestPrefs(latest, chat)
			if current.Off[product] || !e.At.After(current.ResetSince[product]) {
				continue
			}
			if !current.allows(product, now) || !current.allows(product, e.At) {
				b.put(key, now)
				continue
			}
			c := feishu.NewCard(names[product]+" 已重置", "green").WithPreview()
			c.DeliveryKey = key
			b.mentionReset(ctx, c, chat, current)
			c.Markdown(e.summary(names[product]))
			c.MarkdownAligned(e.links(), "left", "footnote")
			if err := client.ReplyChat(ctx, c, chat); err != nil {
				slog.Warn("个人重置通知发送失败", "product", product, "err", err)
				continue
			}
			b.put(key, now)
		}
	}
}
