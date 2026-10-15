// Package engine 提醒引擎：基于归一化窗口模型计算比例并触发提醒。
package engine

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"tibocheck/internal/feishu"
	"tibocheck/internal/store"
	"tibocheck/internal/sub2api"
)

// Notifier 通知接口。
type Notifier interface {
	SendCard(ctx context.Context, card *feishu.Card) error
}

// Rules 提醒规则阈值。
type Rules struct {
	// 该用了：用量% 落后时间进度% 超过此值（百分点）
	LowUseGap float64
	// 该用了：窗口剩余时间低于此值
	WindowEndSoon time.Duration
	// 该用了：窗口内最少使用量（%），排除纯闲置账号
	GoodTimeMinUsed float64
	// 烧太快：用量% 超前时间进度% 超过此值（百分点）
	BurnFastGap float64
	// 周预算告警阈值（%）
	WeeklyWarn float64
	// 周预算告急阈值（%）
	WeeklyUrgent float64
	// 单个 5h 窗口占 7d 预算的告警阈值（%）
	WindowBudgetShare float64
	// 燃烧速率预警阈值（用量%/时间%）
	BurnRateThreshold float64
	// 燃烧速率预警的用量下限（低于此值不预警，避免窗口初噪声）
	BurnRateMinUsed float64
	// 数据陈旧阈值：快照超过此时间不发比例类提醒
	StaleAfter time.Duration

	// 推送开关（空 = 全开）：
	// DisabledRules 关闭的规则名（good_time/burn_fast/weekly_warn/weekly_urgent/
	// window_burn/credits_expire/anomaly）；
	// DisabledWindows 关闭的窗口类型（比例类提醒不对这些窗口生效）。
	DisabledRules   map[string]bool
	DisabledWindows map[sub2api.WindowKind]bool
}

// DefaultRules 默认阈值。
func DefaultRules() Rules {
	return Rules{
		LowUseGap:         30,
		WindowEndSoon:     2 * time.Hour,
		GoodTimeMinUsed:   5,
		BurnFastGap:       20,
		WeeklyWarn:        80,
		WeeklyUrgent:      95,
		WindowBudgetShare: 15,
		BurnRateThreshold: 1.5,
		BurnRateMinUsed:   20,
		StaleAfter:        1 * time.Hour,
	}
}

// Store 持久化接口（冷却记录 + 用量历史 + KV）。
type Store interface {
	ReminderFiredWithin(dedupKey string, dur time.Duration) (bool, error)
	RecordReminder(dedupKey string, accountID int64, rule string) error
	RecordUsage(accountID int64, windowKind string, usedPercent float64) error
	GetKV(key string) (string, bool, error)
	SetKV(key, value string) error
	// UsageSeries 查询趋势采样（图表用）
	UsageSeries(accountID int64, windowKind string, lookback time.Duration, maxPoints int) ([]store.UsagePoint, error)
}

// Engine 提醒引擎。
type Engine struct {
	rules    Rules
	store    Store
	notifier Notifier
	logger   *slog.Logger
	tracker  *sub2api.Tracker // 提醒前校验用
}

// New 创建引擎。
func New(rules Rules, st Store, notifier Notifier, tracker *sub2api.Tracker, logger *slog.Logger) *Engine {
	return &Engine{
		rules:    rules,
		store:    st,
		notifier: notifier,
		logger:   logger,
		tracker:  tracker,
	}
}

// Alert 引擎产出的提醒（用于测试与卡片渲染）。
type Alert struct {
	Rule      string // good_time | window_burn | weekly_warn | weekly_urgent | burn_rate | anomaly
	AccountID int64
	DedupKey  string
	Card      *feishu.Card
}

// Evaluate 评估一轮快照，返回应发送的提醒。
// probe：提醒前校验函数（可为 nil，测试用）；返回探测后的账号。
func (e *Engine) Evaluate(ctx context.Context, snap *sub2api.Snapshot) []Alert {
	var alerts []Alert
	now := time.Now()

	for _, acc := range snap.Accounts {
		alerts = append(alerts, e.evalAccount(ctx, acc, now)...)
	}
	return alerts
}

// evalAccount 评估单账号。
func (e *Engine) evalAccount(ctx context.Context, acc *sub2api.Account, now time.Time) []Alert {
	var alerts []Alert

	// ---- 异常检测（不依赖窗口数据）----
	alerts = append(alerts, e.evalAnomalies(acc, now)...)

	// ---- 窗口比例检测 ----
	stale := !acc.SnapshotAt.IsZero() && now.Sub(acc.SnapshotAt) > e.rules.StaleAfter
	if stale {
		e.logger.Debug("快照陈旧，跳过比例提醒", "account", acc.Name, "snapshot_at", acc.SnapshotAt)
		return alerts
	}

	for _, w := range acc.Windows {
		alerts = append(alerts, e.evalWindow(acc, w, now)...)
	}

	// ---- codex 衍生规则 ----
	alerts = append(alerts, e.evalCodexSpecific(acc, now)...)
	alerts = append(alerts, e.evalResetCredits(acc, now)...)

	return alerts
}

// evalWindow 通用窗口规则：该用了 / 烧太快 / 告急。
func (e *Engine) evalWindow(acc *sub2api.Account, w *sub2api.Window, now time.Time) []Alert {
	var alerts []Alert
	// 窗口粒度开关：被关闭的窗口类型不跑比例类提醒
	if e.rules.DisabledWindows[w.Kind] {
		return alerts
	}
	timePct := w.TimeProgress(now)
	if timePct < 0 {
		return alerts // 无法计算时间进度
	}
	used := w.UsedPercent
	remaining := w.TimeRemaining(now)
	windowKey := windowDedupKey(w)

	// 🔴 告急
	if used >= e.rules.WeeklyUrgent {
		if a := e.tryAlert("weekly_urgent", acc, windowKey, 12*time.Hour, func() *feishu.Card {
			return e.cardUrgent(acc, w, timePct, now)
		}); a != nil {
			alerts = append(alerts, *a)
		}
		return alerts
	}

	// 🟡 告警
	if used >= e.rules.WeeklyWarn {
		if a := e.tryAlert("weekly_warn", acc, windowKey, 12*time.Hour, func() *feishu.Card {
			return e.cardWeeklyWarn(acc, w, timePct, now)
		}); a != nil {
			alerts = append(alerts, *a)
		}
	}

	// 🟢 该用了：窗口快重置 && 用量显著落后时间进度
	// 排除纯闲置账号：要求窗口内有一定使用量（用过才谈得上"趁重置前用"）
	if remaining <= e.rules.WindowEndSoon && e.rules.WindowEndSoon > 0 &&
		timePct-used >= e.rules.LowUseGap && used >= e.rules.GoodTimeMinUsed {
		if a := e.tryAlert("good_time", acc, windowKey, 2*time.Hour, func() *feishu.Card {
			return e.cardGoodTime(acc, w, timePct, now)
		}); a != nil {
			alerts = append(alerts, *a)
		}
	}

	// 🟠 烧太快：用量显著超前时间进度
	if used-timePct >= e.rules.BurnFastGap && used >= 30 {
		if a := e.tryAlert("burn_fast", acc, windowKey, 4*time.Hour, func() *feishu.Card {
			return e.cardBurnFast(acc, w, timePct, now)
		}); a != nil {
			alerts = append(alerts, *a)
		}
	}

	return alerts
}

// evalCodexSpecific codex 专属：单 5h 窗口吃掉过多 7d 预算。
func (e *Engine) evalCodexSpecific(acc *sub2api.Account, now time.Time) []Alert {
	if acc.Platform != "openai" {
		return nil
	}
	share := acc.SecondaryShareOfPrimary()
	if share < 0 || share < e.rules.WindowBudgetShare {
		return nil
	}
	w5 := acc.Window(sub2api.Window5h)
	// 同一 5h 窗口只提醒一次
	windowKey := "budget"
	if w5 != nil && !w5.ResetsAt.IsZero() {
		windowKey = w5.ResetsAt.Format(time.RFC3339)
	}
	if a := e.tryAlert("window_burn", acc, windowKey, 10*time.Hour, func() *feishu.Card {
		return e.cardWindowBurn(acc, share, now)
	}); a != nil {
		return []Alert{*a}
	}
	return nil
}

// evalResetCredits banked reset credits 即将过期提醒。
func (e *Engine) evalResetCredits(acc *sub2api.Account, now time.Time) []Alert {
	rc := acc.ResetCredits
	if rc == nil || rc.NearestExpiry == nil {
		return nil
	}
	days := rc.NearestExpiry.Sub(now).Hours() / 24
	if days > 3 {
		return nil
	}
	key := fmt.Sprintf("credits-%s", rc.NearestExpiry.Format("2006-01-02"))
	if a := e.tryAlert("credits_expire", acc, key, 24*time.Hour, func() *feishu.Card {
		return e.cardCreditsExpire(acc, rc, now)
	}); a != nil {
		return []Alert{*a}
	}
	return nil
}

// evalAnomalies 账号级异常。
func (e *Engine) evalAnomalies(acc *sub2api.Account, now time.Time) []Alert {
	var alerts []Alert
	if e.rules.DisabledRules["anomaly"] {
		return alerts
	}

	if acc.Status != "active" {
		msg := fmt.Sprintf("账号状态异常：**%s**", acc.Status)
		if acc.ErrorMessage != "" {
			msg += "\n错误信息：" + acc.ErrorMessage
		}
		if a := e.tryAlert("anomaly_status", acc, "status-"+acc.Status, 1*time.Hour, func() *feishu.Card {
			return anomalyCard(acc.Name, acc.Platform, msg)
		}); a != nil {
			alerts = append(alerts, *a)
		}
	}

	if acc.RateLimited && acc.RateLimitReset != nil && acc.RateLimitReset.After(now) {
		msg := fmt.Sprintf("账号被限流，预计 **%s** 解除", fmtTime(acc.RateLimitReset))
		if a := e.tryAlert("anomaly_ratelimit", acc, "ratelimit", 30*time.Minute, func() *feishu.Card {
			return anomalyCard(acc.Name, acc.Platform, msg)
		}); a != nil {
			alerts = append(alerts, *a)
		}
	}

	if acc.ExpiresAt != nil {
		days := acc.ExpiresAt.Sub(now).Hours() / 24
		if days < 7 {
			msg := fmt.Sprintf("账号凭据 **%s** 过期（%.1f 天后）", fmtTime(acc.ExpiresAt), days)
			if a := e.tryAlert("anomaly_expire", acc, "expire", 24*time.Hour, func() *feishu.Card {
				return anomalyCard(acc.Name, acc.Platform, msg)
			}); a != nil {
				alerts = append(alerts, *a)
			}
		}
	}

	return alerts
}

// tryAlert 包装冷却判断：冷却期内返回 nil。
// 同时承担规则开关拦截：DisabledRules 中的规则不产生提醒。
func (e *Engine) tryAlert(rule string, acc *sub2api.Account, windowKey string, cooldown time.Duration, build func() *feishu.Card) *Alert {
	if e.rules.DisabledRules[rule] {
		return nil
	}
	dedup := fmt.Sprintf("%d|%s|%s", acc.ID, rule, windowKey)
	if e.store != nil {
		fired, err := e.store.ReminderFiredWithin(dedup, cooldown)
		if err != nil {
			e.logger.Warn("查询冷却失败", "err", err)
		} else if fired {
			return nil
		}
	}
	return &Alert{
		Rule:      rule,
		AccountID: acc.ID,
		DedupKey:  dedup,
		Card:      build(),
	}
}

// Dispatch 发送一批提醒并记录冷却。
// 同一规则命中多个账号时聚合成一张卡片，避免刷屏。
func (e *Engine) Dispatch(ctx context.Context, alerts []Alert) {
	if len(alerts) == 0 {
		return
	}

	// 按规则分组
	groups := map[string][]Alert{}
	var order []string
	for _, a := range alerts {
		if _, ok := groups[a.Rule]; !ok {
			order = append(order, a.Rule)
		}
		groups[a.Rule] = append(groups[a.Rule], a)
	}

	for _, rule := range order {
		group := groups[rule]
		var card *feishu.Card
		if len(group) == 1 {
			card = group[0].Card
		} else {
			card = e.mergeCards(rule, group)
		}

		if err := e.notifier.SendCard(ctx, card); err != nil {
			e.logger.Error("发送提醒失败", "rule", rule, "err", err)
			continue
		}
		for _, a := range group {
			if e.store != nil {
				if err := e.store.RecordReminder(a.DedupKey, a.AccountID, a.Rule); err != nil {
					e.logger.Warn("记录提醒失败", "err", err)
				}
			}
		}
		e.logger.Info("提醒已发送", "rule", rule, "accounts", len(group))
	}
}

// mergeCards 把同类提醒合并为一张汇总卡。
func (e *Engine) mergeCards(rule string, group []Alert) *feishu.Card {
	// 取第一张卡的主视觉（标题模板），正文改为列表
	first := group[0].Card
	card := feishu.NewCard(mergeTitle(rule, len(group)), first.Header.Template)

	md := ""
	for i, a := range group {
		if i > 0 {
			md += "\n---\n"
		}
		md += extractCardBody(a.Card)
	}
	card.Markdown(md)
	card.Note("TiboCheck · Sub2API 用量提醒")
	return card
}

func mergeTitle(rule string, n int) string {
	switch rule {
	case "good_time":
		return fmt.Sprintf("🟢 现在是好时机：%d 个账号额度快重置了", n)
	case "burn_fast":
		return fmt.Sprintf("🟠 烧得太快了（%d 个账号）", n)
	case "weekly_warn":
		return fmt.Sprintf("🟡 周预算接近上限（%d 个账号）", n)
	case "weekly_urgent":
		return fmt.Sprintf("🔴 额度即将耗尽（%d 个账号）", n)
	case "window_burn":
		return fmt.Sprintf("🟠 这一波 5h 吃掉不少周预算（%d 个账号）", n)
	case "anomaly_status":
		return fmt.Sprintf("⚠️ %d 个账号状态异常", n)
	case "anomaly_ratelimit":
		return fmt.Sprintf("⚠️ %d 个账号被限流", n)
	case "anomaly_expire":
		return fmt.Sprintf("⚠️ %d 个账号凭据即将过期", n)
	}
	return fmt.Sprintf("📋 %s（%d 个账号）", rule, n)
}

// extractCardBody 提取卡片中第一个 markdown 元素的内容。
func extractCardBody(card *feishu.Card) string {
	for _, el := range card.Body.Elements {
		if el.Tag == "markdown" {
			return el.Content
		}
	}
	return ""
}

// RecordUsage 记录用量采样（每轮追踪后调用，供趋势计算）。
func (e *Engine) RecordUsage(snap *sub2api.Snapshot) {
	if e.store == nil {
		return
	}
	for _, acc := range snap.Accounts {
		for _, w := range acc.Windows {
			if err := e.store.RecordUsage(acc.ID, string(w.Kind), w.UsedPercent); err != nil {
				e.logger.Warn("记录用量失败", "err", err)
			}
		}
	}
}

func windowDedupKey(w *sub2api.Window) string {
	if w.ResetsAt.IsZero() {
		return string(w.Kind)
	}
	return string(w.Kind) + "@" + w.ResetsAt.Format("20060102-1504")
}

// ---- 卡片渲染 ----

func fmtTime(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.In(time.FixedZone("CST", 8*3600)).Format("01-02 15:04")
}

func accountLine(acc *sub2api.Account) string {
	return fmt.Sprintf("**%s**（%s）", acc.Name, feishu.DisplayPlatform(acc.Platform))
}

func (e *Engine) cardGoodTime(acc *sub2api.Account, w *sub2api.Window, timePct float64, now time.Time) *feishu.Card {
	card := feishu.NewCard("🟢 现在是好时机：额度快重置了", "green")
	remain := w.TimeRemaining(now).Round(time.Minute)
	md := fmt.Sprintf("%s 的 **%s 窗口**即将重置\n\n", accountLine(acc), windowLabel(w.Kind))
	md += fmt.Sprintf("%s **%.0f%%** 已用（时间进度 %.0f%%）\n", feishu.ProgressBar(w.UsedPercent), w.UsedPercent, timePct)
	md += fmt.Sprintf("⏳ %s 后重置（%s）\n", remain, fmtTime(&w.ResetsAt))
	md += "\n剩余额度即将清零，现在用正合适 💡"
	card.Markdown(md)
	card.Note("TiboCheck · Sub2API 用量提醒")
	return card
}

func (e *Engine) cardBurnFast(acc *sub2api.Account, w *sub2api.Window, timePct float64, now time.Time) *feishu.Card {
	card := feishu.NewCard("🟠 烧得太快了", "orange")
	md := fmt.Sprintf("%s 的 **%s 窗口**消耗过快\n\n", accountLine(acc), windowLabel(w.Kind))
	md += fmt.Sprintf("%s **%.0f%%** 已用（时间进度才 %.0f%%）\n", feishu.ProgressBar(w.UsedPercent), w.UsedPercent, timePct)
	md += fmt.Sprintf("⏳ 距重置还有 %s\n", w.TimeRemaining(now).Round(time.Minute))
	card.Markdown(md)
	card.Note("TiboCheck · Sub2API 用量提醒")
	return card
}

func (e *Engine) cardWeeklyWarn(acc *sub2api.Account, w *sub2api.Window, timePct float64, now time.Time) *feishu.Card {
	card := feishu.NewCard("🟡 周预算接近上限", "yellow")
	md := fmt.Sprintf("%s 的 **%s 窗口**用量 %.0f%%\n\n", accountLine(acc), windowLabel(w.Kind), w.UsedPercent)
	md += fmt.Sprintf("%s %.0f%%（时间进度 %.0f%%）\n", feishu.ProgressBar(w.UsedPercent), w.UsedPercent, timePct)
	md += fmt.Sprintf("⏳ %s 重置\n", fmtTime(&w.ResetsAt))
	card.Markdown(md)
	card.Note("TiboCheck · Sub2API 用量提醒")
	return card
}

func (e *Engine) cardUrgent(acc *sub2api.Account, w *sub2api.Window, timePct float64, now time.Time) *feishu.Card {
	card := feishu.NewCard("🔴 额度即将耗尽", "red")
	md := fmt.Sprintf("%s 的 **%s 窗口**用量已达 **%.0f%%**\n\n", accountLine(acc), windowLabel(w.Kind), w.UsedPercent)
	md += fmt.Sprintf("%s %.0f%%\n", feishu.ProgressBar(w.UsedPercent), w.UsedPercent)
	md += fmt.Sprintf("⏳ %s 重置，建议切换其他账号\n", fmtTime(&w.ResetsAt))
	card.Markdown(md)
	card.Note("TiboCheck · Sub2API 用量提醒")
	return card
}

func (e *Engine) cardWindowBurn(acc *sub2api.Account, share float64, now time.Time) *feishu.Card {
	card := feishu.NewCard("🟠 这一波 5h 吃掉不少周预算", "orange")
	md := fmt.Sprintf("%s 当前 5h 窗口已消耗 **周预算的 %.1f%%**\n\n", accountLine(acc), share)
	if w7 := acc.Window(sub2api.WindowWeekly); w7 != nil {
		md += fmt.Sprintf("周预算总消耗：%s %.0f%%\n", feishu.ProgressBar(w7.UsedPercent), w7.UsedPercent)
		md += fmt.Sprintf("⏳ 周窗口 %s 重置\n", fmtTime(&w7.ResetsAt))
	}
	card.Markdown(md)
	card.Note("TiboCheck · Sub2API 用量提醒")
	return card
}

func (e *Engine) cardCreditsExpire(acc *sub2api.Account, rc *sub2api.ResetCredit, now time.Time) *feishu.Card {
	card := feishu.NewCard("🏦 Banked Reset 额度即将过期", "turquoise")
	md := fmt.Sprintf("%s 有 **%d 个** banked reset credits\n\n", accountLine(acc), rc.AvailableCount)
	if rc.NearestExpiry != nil {
		days := rc.NearestExpiry.Sub(now).Hours() / 24
		md += fmt.Sprintf("最近的将于 **%s** 过期（%.1f 天后）\n", fmtTime(rc.NearestExpiry), days)
	}
	md += "\n不用就作废了，考虑触发一次重置或规划使用 💡"
	card.Markdown(md)
	card.Note("TiboCheck · Sub2API 用量提醒")
	return card
}

func anomalyCard(name, platform, msg string) *feishu.Card {
	card := feishu.NewCard("⚠️ 账号异常", "grey")
	card.Markdown(fmt.Sprintf("**%s**（%s）\n\n%s", name, platform, msg))
	card.Note("TiboCheck · Sub2API 状态监控")
	return card
}

func windowLabel(k sub2api.WindowKind) string {
	switch k {
	case sub2api.Window5h:
		return "5 小时"
	case sub2api.WindowWeekly:
		return "周"
	case sub2api.WindowMonthly:
		return "月"
	}
	return string(k)
}
