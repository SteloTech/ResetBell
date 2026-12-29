package bot

import (
	"context"
	"encoding/json"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"log/slog"
	"slices"
	"strings"
	"time"
)

type clockView struct {
	ID, Product, Chat string
	Until             time.Time
	NextRefresh       time.Time
	Retired           bool
	Navigation        bool
	Timers            clockTimers
}

const clockKey = "active_clocks"
const clockLifetime = 48 * time.Hour

// Until limits automatic updates only. The displayed date comes from the forecast.
func clockDeadline(forecast, now time.Time) time.Time {
	if limit := now.Add(clockLifetime); forecast.After(limit) {
		return limit
	}
	return forecast
}

func (b *Bot) clocks() []clockView {
	var views []clockView
	raw, _, err := b.st.GetKV(clockKey)
	if err != nil {
		slog.Warn("读取倒计时失败", "err", err)
		return nil
	}
	if raw != "" {
		if err = json.Unmarshal([]byte(raw), &views); err != nil {
			slog.Warn("倒计时记录无效", "err", err)
		}
	}
	return views
}

// The bound conversation gets minute updates. Never trust a sender-provided role.
func (b *Bot) hourly(chat string) bool {
	client, ok := b.client.(interface{ ChatID() string })
	return ok && (chat == "" || chat != client.ChatID())
}
func (b *Bot) MarkCadence(chat string, c *feishu.Card) {
	if c == nil || c.OnSent == nil || !b.hourly(chat) {
		return
	}
	for i := range c.Body.Elements {
		e := &c.Body.Elements[i]
		if strings.HasPrefix(e.Content, "最近刷新 ") {
			e.Content = "每小时更新 · " + e.Content
		}
	}
}
func (b *Bot) track(chat, id, p string, until time.Time) {
	b.trackView(chat, id, p, until, false, clockTimers{})
}
func (b *Bot) trackView(chat, id, p string, until time.Time, nav bool, timers clockTimers) {
	if id == "" {
		return
	}
	b.clockMu.Lock()
	defer b.clockMu.Unlock()
	until = clockDeadline(until, time.Now())
	var views []clockView
	for _, v := range b.clocks() {
		if v.ID != id {
			views = append(views, v)
		} else if !v.Retired && v.Until.Before(until) {
			// Repeated callbacks for a live message cannot extend its lifetime.
			until = v.Until
		}
	}
	if !until.IsZero() {
		v := clockView{Timers: timers, Navigation: nav, Chat: chat, ID: id, Product: p, Until: until}
		if b.hourly(chat) {
			v.NextRefresh = time.Now().Add(time.Hour).Truncate(time.Minute)
		}
		views = append(views, v)
	}
	b.reconcile(views)
}

// Older releases only sent cards to the bound conversation.
func (b *Bot) MigrateClocks(bound string) {
	b.clockMu.Lock()
	defer b.clockMu.Unlock()
	views := b.clocks()
	now := time.Now()
	for i := range views {
		// Legacy records have no send timestamp. Persist the cap on first upgrade.
		views[i].Until = clockDeadline(views[i].Until, now)
		if views[i].Chat == "" {
			views[i].Chat = bound
		}
	}
	if len(views) > 0 {
		b.reconcile(views)
	}
}
func (b *Bot) reconcile(views []clockView) {
	seen := map[string]bool{}
	pending := false
	for i := len(views) - 1; i >= 0; i-- {
		v := &views[i]
		if v.Retired || seen[v.Chat] || !v.Until.After(time.Now()) {
			v.Retired = true
			pending = true
			continue
		}
		seen[v.Chat] = true
	}
	b.saveClocks(views)
	if pending {
		select {
		case b.retire <- struct{}{}:
		default:
		}
	}
}
func (b *Bot) saveClocks(views []clockView) {
	raw, _ := json.Marshal(views)
	if err := b.st.SetKV(clockKey, string(raw)); err != nil {
		slog.Warn("保存倒计时失败", "err", err)
	}
}
func (b *Bot) TrackView(chat, id string, c *feishu.Card) {
	if c.OnSent != nil {
		c.OnSent(chat, id)
	} else {
		b.track(chat, id, "", time.Time{})
	}
}

type updater interface {
	UpdateCard(context.Context, string, *feishu.Card) error
}

func (b *Bot) RunClocks(ctx context.Context, u updater) {
	for {
		next := time.Now().Truncate(time.Minute).Add(time.Minute)
		select {
		case <-ctx.Done():
			return
		case <-b.retire:
			b.clockMu.Lock()
			views := b.clocks()
			b.clockMu.Unlock()
			for _, v := range views {
				if v.Retired {
					b.updateClock(ctx, u, v)
				}
			}
			continue
		case <-time.After(time.Until(next)):
		}
		b.tick(ctx, u)
	}
}
func expiredCard(product string) *feishu.Card {
	title := "该卡片已失效"
	if product != "" {
		title = names[product] + " · 该卡片已失效"
	}
	c := feishu.NewCard(title, "grey")
	c.Subtitle("倒计时已停止，点击下方按钮查看最新预告。")
	c.Countdown(0)
	c.Button("重新查询", "primary", mapAction(product), nil)
	return c
}

func (b *Bot) tick(ctx context.Context, u updater) {
	b.clockMu.Lock()
	views := b.clocks()
	b.clockMu.Unlock()
	for _, v := range views {
		if ctx.Err() != nil {
			return
		}
		b.updateClock(ctx, u, v)
	}
}

func (b *Bot) updateClock(ctx context.Context, u updater, v clockView) {
	timers := v.Timers
	c, finished := b.renderClock(v.Product, &timers)
	expired := v.Retired || !v.Until.After(time.Now()) || (c.OnSent == nil && !finished)
	if expired {
		c = expiredCard(v.Product)
	} else if b.hourly(v.Chat) {
		if time.Now().Before(v.NextRefresh) && !finished && timers == v.Timers {
			return
		}
		b.MarkCadence(v.Chat, c)
	}
	if b.hourly(v.Chat) || v.Navigation {
		back(c)
	}
	// Recheck after earlier network calls in case a button changed this view.
	b.clockMu.Lock()
	current := b.clocks()
	i := slices.Index(current, v)
	if i < 0 {
		b.clockMu.Unlock()
		return
	}
	if expired && !v.Retired {
		v.Retired = true
		current[i] = v
		b.saveClocks(current)
	}
	b.clockMu.Unlock()
	if err := u.UpdateCard(ctx, v.ID, c); err != nil {
		slog.Warn("倒计时刷新失败", "err", err)
		if time.Since(v.Until) < 24*time.Hour {
			return
		}
	} else {
		slog.Debug("倒计时原卡已更新", "expired", expired)
		if !expired && c.OnSent != nil {
			if b.hourly(v.Chat) || timers != v.Timers {
				b.clockMu.Lock()
				views := b.clocks()
				if index := slices.Index(views, v); index >= 0 {
					views[index].Timers = timers
					if b.hourly(v.Chat) {
						views[index].NextRefresh = time.Now().Add(time.Hour).Truncate(time.Minute)
					}
					b.saveClocks(views)
				}
				b.clockMu.Unlock()
			}
			return
		}
	}
	b.clockMu.Lock()
	defer b.clockMu.Unlock()
	current = b.clocks()
	if i := slices.Index(current, v); i >= 0 {
		b.saveClocks(slices.Delete(current, i, i+1))
	}
}
