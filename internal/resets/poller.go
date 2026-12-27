package resets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
)

// Notifier 通知发送接口（解耦 feishu.Client 便于测试）。
type Notifier interface {
	SendCard(ctx context.Context, card *feishu.Card) error
}

// KV persists bot state and delivery checkpoints.
type KV interface {
	GetKV(string) (string, bool, error)
	SetKV(string, string) error
}

type Poller struct {
	OnCheck        func(error)
	client         *Client
	notifier       Notifier
	interval       time.Duration
	firstRunNotify bool
	logger         *slog.Logger
	onStatus       func(status *Status) // 每次成功拉取后回调（持久化用）
	enabledEvents  map[string]bool      // 关闭的事件类型（空 = 全开）

	// 上次观察到的状态（用于 diff）
	lastLatestResetID  string
	lastScheduledID    string
	lastWatchSignature string
	lastWatchLevel     string
	lastWatchChance    *int
	lastWatchNotifyAt  time.Time // 上次 watch 推送时间（更新类冷却用）
	watchActive        bool
	hasBaseline        bool

	// scheduled 事件防抖状态：预告出现需连续 scheduledStablePolls 次观察到才推送，
	// 防止上游 scheduled_reset 抖动导致「📢 预告」刷屏；预告消失不再推送。
	pendingScheduledID     string // 出现中、尚未确认的新预告 ID
	pendingScheduledStreak int    // 该 ID 已被连续观察到的次数

	// 事件级去重：同一事件 ID 在去重窗口内只推一次
	//（预告撤回后重新出现、频繁重启等场景不重复推送）。
	notifiedEvents map[string]time.Time
}

// scheduledStablePolls scheduled 出现/消失需连续观察到的轮数（防抖）。
const scheduledStablePolls = 2

// notifyDupeTTL 同一事件 ID 的去重窗口。
const notifyDupeTTL = 24 * time.Hour

// recentlyNotified 该事件 key 是否在去重窗口内已推送过。
func (p *Poller) recentlyNotified(key string) bool {
	if p.notifiedEvents == nil {
		return false
	}
	t, ok := p.notifiedEvents[key]
	return ok && time.Since(t) < notifyDupeTTL
}

// markNotified 记录事件 key 的推送时间（顺带清理过期项）。
func (p *Poller) markNotified(key string, now time.Time) {
	if p.notifiedEvents == nil {
		p.notifiedEvents = map[string]time.Time{}
	}
	for k, t := range p.notifiedEvents {
		if now.Sub(t) >= notifyDupeTTL {
			delete(p.notifiedEvents, k)
		}
	}
	p.notifiedEvents[key] = now
}

// NewPoller 创建轮询器。
func NewPoller(client *Client, notifier Notifier, interval time.Duration, firstRunNotify bool, logger *slog.Logger) *Poller {
	return &Poller{
		client:         client,
		notifier:       notifier,
		interval:       interval,
		firstRunNotify: firstRunNotify,
		logger:         logger,
	}
}

// SetEnabledEvents 设置关闭的事件类型集合（reset_executed / scheduled / watch）。
// 传入的集合中的事件不推送；传 nil 全部开启。
func (p *Poller) SetEnabledEvents(disabled map[string]bool) {
	p.enabledEvents = disabled
}

// eventEnabled 事件类型是否推送（默认开启）。
func (p *Poller) eventEnabled(event string) bool {
	return !p.enabledEvents[event]
}

// OnStatus 注册状态回调（每次成功拉取后触发，用于持久化最新状态）。
func (p *Poller) OnStatus(fn func(status *Status)) {
	p.onStatus = fn
}

// Run 阻塞轮询直到 ctx 取消。
func (p *Poller) Run(ctx context.Context) error {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	p.logger.Info("resets 轮询已启动", "interval", p.interval.String())

	// 立即执行一次
	p.pollWithBackoff(ctx)

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			backoff := p.pollWithBackoff(ctx)
			if backoff > 0 {
				// 命中限流：按 Retry-After 重置轮询节奏
				ticker.Reset(backoff)
				p.logger.Warn("触发限流，退避后继续", "backoff", backoff.String())
			}
		}
	}
}

// pollWithBackoff 轮询一次，返回需要退避的时长（0 表示无需退避）。
func (p *Poller) pollWithBackoff(ctx context.Context) time.Duration {
	err := p.poll(ctx)
	if p.OnCheck != nil {
		if errors.Is(err, ErrNotModified) {
			p.OnCheck(nil)
		} else {
			p.OnCheck(err)
		}
	}
	if err == nil {
		return 0
	}
	if errors.Is(err, ErrNotModified) {
		return 0 // 304：资源未变化，正常静默
	}
	var rl *ErrRateLimited
	if errors.As(err, &rl) {
		if rl.RetryAfter > 0 {
			return rl.RetryAfter
		}
		return p.interval // 未提供 Retry-After 时按原间隔重试
	}
	p.logger.Warn("轮询失败", "err", err)
	return 0
}

// poll 执行一次轮询：拉取状态 → diff → 推送事件。
func (p *Poller) poll(ctx context.Context) error {
	status, err := p.client.GetStatus(ctx)
	if err != nil {
		return err
	}
	p.handle(ctx, status)
	return nil
}

// handle 处理一个状态：首次建立基线，之后做 diff 并推送。
func (p *Poller) handle(ctx context.Context, status *Status) {
	if p.onStatus != nil {
		p.onStatus(status)
	}
	if !p.hasBaseline {
		p.hasBaseline = true
		p.recordBaseline(status)
		// 首轮基线：预告直接采信（防抖只作用于后续 diff）
		if s := status.Data.ScheduledReset; s != nil {
			p.lastScheduledID = s.ID
		}
		if p.firstRunNotify {
			p.sendInitialStatus(ctx, status)
		}
		return
	}

	p.detectAndNotify(ctx, status)
	p.recordBaseline(status)
}

// RestoreBaseline 从持久化状态恢复 diff 基线（进程启动时、首次轮询前调用），
// 避免重启后把重启前已通知过的事件再推一遍。仅在尚未建立基线时生效。
func (p *Poller) RestoreBaseline(status *Status) {
	if p.hasBaseline {
		return
	}
	p.hasBaseline = true
	p.recordBaseline(status)
	if s := status.Data.ScheduledReset; s != nil {
		p.lastScheduledID = s.ID
	}
}

// recordBaseline 记录当前状态作为下次 diff 基线。
// 注意：lastScheduledID 不在这里更新——它由 detectAndNotify 在防抖确认后维护，
// 否则预告消失的第一轮就会把基线清空，防抖失效。
func (p *Poller) recordBaseline(status *Status) {
	if status.Data.LatestReset != nil {
		p.lastLatestResetID = status.Data.LatestReset.ID
	}
	if w := status.Data.ActiveWatch; w != nil {
		p.lastWatchSignature = watchSignature(w)
		p.lastWatchLevel = w.Level
		p.lastWatchChance = w.ResetChancePercent
		p.watchActive = true
	} else {
		p.lastWatchSignature = ""
		p.lastWatchLevel = ""
		p.lastWatchChance = nil
		p.watchActive = false
	}
}

// detectAndNotify diff 检测变化并推送。
func (p *Poller) detectAndNotify(ctx context.Context, status *Status) {
	d := status.Data

	// 1. 新的重置已执行
	if d.LatestReset != nil && d.LatestReset.ID != p.lastLatestResetID {
		if p.eventEnabled("reset_executed") {
			p.notifyResetExecuted(ctx, d.LatestReset, d.ScheduledReset)
		}
	}

	// 2. 预告出现需连续 scheduledStablePolls 次确认；消失不推送，仅更新基线
	p.detectScheduled(ctx, d.ScheduledReset)

	// 3. watch 变化
	if !p.eventEnabled("watch") {
		return
	}
	w := d.ActiveWatch
	switch {
	case w != nil && !p.watchActive:
		// 新 watch 出现
		p.notifyWatchNew(ctx, w)
		p.lastWatchNotifyAt = time.Now()
	case w != nil && p.watchActive:
		if w.Level != p.lastWatchLevel {
			// 等级变化（elevated → strong 升级 / strong → elevated 降级）
			p.notifyWatchLevelChange(ctx, w, p.lastWatchLevel)
			p.lastWatchNotifyAt = time.Now()
		} else if sig := watchSignature(w); sig != p.lastWatchSignature {
			// 概率/窗口/观测时间变化。冷却兜底：上游字段高频抖动时不重复刷屏。
			if now := time.Now(); now.Sub(p.lastWatchNotifyAt) >= watchUpdateCooldown {
				p.notifyWatchUpdate(ctx, w)
				p.lastWatchNotifyAt = now
			} else {
				p.logger.Debug("watch 更新在冷却期内，跳过推送", "signature", sig)
			}
		}
	case w == nil && p.watchActive:
		// watch 过期
		p.notifyWatchExpired(ctx)
	}
}

// detectScheduled scheduled 事件的防抖检测与推送。
// 预告出现/变更需连续 scheduledStablePolls 次轮询观察到才推送；
// 预告消失不再推送（已被「✅ 已重置」卡或看板自然清理覆盖），仅静默更新基线。
func (p *Poller) detectScheduled(ctx context.Context, cur *Scheduled) {
	switch {
	case cur != nil && cur.ID != p.lastScheduledID:
		// 出现或变更：进入待确认观察
		if p.pendingScheduledID != cur.ID {
			p.pendingScheduledID = cur.ID
			p.pendingScheduledStreak = 1
		} else {
			p.pendingScheduledStreak++
		}
		if p.pendingScheduledStreak >= scheduledStablePolls && p.eventEnabled("scheduled") {
			p.notifyScheduled(ctx, cur)
			p.lastScheduledID = cur.ID
			p.pendingScheduledID = ""
			p.pendingScheduledStreak = 0
		}
	case cur == nil && p.lastScheduledID != "":
		// 消失：静默更新基线
		p.lastScheduledID = ""
		p.pendingScheduledID = ""
		p.pendingScheduledStreak = 0
	default:
		// 状态稳定，清空观察计数
		p.pendingScheduledID = ""
		p.pendingScheduledStreak = 0
	}
}

// watchUpdateCooldown 同一 watch 的「更新」类推送最小间隔（防上游字段抖动刷屏）。
const watchUpdateCooldown = 30 * time.Minute

// watchSignature watch 内容签名（用于变化检测）。
// 注意：ResetChancePercent 是指针，必须解引用后再格式化——
// 直接 fmt.Sprint 指针会打印内存地址，每次解析都不同，导致每次轮询都误判为「有变化」。
func watchSignature(w *Watch) string {
	chance := "nil"
	if w.ResetChancePercent != nil {
		chance = strconv.Itoa(*w.ResetChancePercent)
	}
	return fmt.Sprintf("%s|%s|%s|%s", w.Level, chance, w.ForecastWindow, w.ObservedAt.Format(time.RFC3339))
}

// ---- 卡片渲染 ----

const creditNote = "Data from codex-resets.com"

func resetTypeLabel(t string) string {
	switch t {
	case "banked":
		return "🏦 Banked Reset（额度结转）"
	default:
		return "✅ 常规重置"
	}
}

func fmtTimeZH(t time.Time) string {
	return t.In(time.FixedZone("CST", 8*3600)).Format("01-02 15:04") + " 北京时间"
}

func sourceLink(s Source) string {
	if s.URL != "" {
		label := "来源"
		if s.Author != "" {
			label = "来源 @" + s.Author
		}
		return fmt.Sprintf("[%s](%s)", label, s.URL)
	}
	return "来源: " + s.Type
}

// sendInitialStatus 启动时的当前状态卡片。
func (p *Poller) sendInitialStatus(ctx context.Context, status *Status) {
	d := status.Data
	card := feishu.NewCard("🛰️ Codex Resets 监控已启动", "blue")

	md := ""
	if d.LatestReset != nil {
		md += fmt.Sprintf("**最近一次重置**：%s（%s）\n", resetTypeLabel(d.LatestReset.ResetType), fmtTimeZH(d.LatestReset.AnnouncedAt))
	} else {
		md += "**最近一次重置**：暂无记录\n"
	}
	if d.Stats.DaysSinceLast != nil {
		md += fmt.Sprintf("**距上次重置**：%.1f 天\n", *d.Stats.DaysSinceLast)
	}
	if d.Stats.AvgIntervalDays != nil {
		md += fmt.Sprintf("**平均重置间隔**：%.1f 天\n", *d.Stats.AvgIntervalDays)
	}
	card.Markdown(md)

	if d.ActiveWatch != nil {
		p.appendWatchSection(card, d.ActiveWatch)
	}
	if d.ScheduledReset != nil {
		p.appendScheduledSection(card, d.ScheduledReset)
	}

	card.Note(creditNote)
	p.send(ctx, card)
}

// notifyResetExecuted 重置已执行。
func (p *Poller) notifyResetExecuted(ctx context.Context, r *Reset, sched *Scheduled) {
	if p.recentlyNotified("reset:" + r.ID) {
		p.logger.Debug("重置事件在去重窗口内，跳过推送", "id", r.ID)
		return
	}
	card := feishu.NewCard("✅ Codex 额度已重置", "green").WithPreview()
	sub := resetTypeLabel(r.ResetType)
	card.DeliveryKey = "reset:" + PostID(r.Source.URL, r.ID)
	card.Subtitle(sub)

	card.Markdown(fmt.Sprintf("**公告时间**：%s\n%s\n%s",
		fmtTimeZH(r.AnnouncedAt),
		r.Text,
		sourceLink(r.Source),
	))
	card.Note(creditNote)
	if err := p.send(ctx, card); err == nil {
		p.markNotified("reset:"+r.ID, time.Now())
	}
}

// notifyScheduled 新预告。同一预告 ID 在去重窗口内只推一次
// （撤回后重新出现、重启后恢复基线等场景不重复推送）。
func (p *Poller) notifyScheduled(ctx context.Context, s *Scheduled) {
	if p.recentlyNotified("sched:" + s.ID) {
		p.logger.Debug("预告在去重窗口内，跳过推送", "id", s.ID)
		return
	}
	card := feishu.NewCard("📢 Codex 重置预告", "orange")
	card.DeliveryKey = "sched:" + PostID(s.Source.URL, s.ID)
	card.Subtitle(resetTypeLabel(s.ResetType))

	md := fmt.Sprintf("**预告时间**：%s\n", fmtTimeZH(s.AnnouncedAt))
	if !s.ScheduledFor.IsZero() {
		md += fmt.Sprintf("**预计执行**：%s\n", fmtTimeZH(s.ScheduledFor))
	}
	md += s.Text + "\n" + sourceLink(s.Source)
	card.Markdown(md)
	card.Note(creditNote)
	if err := p.send(ctx, card); err == nil {
		p.markNotified("sched:"+s.ID, time.Now())
	}
}

// notifyWatchNew 新 watch。
func (p *Poller) notifyWatchNew(ctx context.Context, w *Watch) {
	card := feishu.NewCard("👀 重置观察开始", watchTemplate(w.Level))
	p.appendWatchSection(card, w)
	card.Note(creditNote + " · Watch 为 AI 预测，非官方承诺")
	p.send(ctx, card)
}

// notifyWatchLevelChange watch 等级变化。
func (p *Poller) notifyWatchLevelChange(ctx context.Context, w *Watch, fromLevel string) {
	card := feishu.NewCard(watchTitle(w.Level), watchTemplate(w.Level))
	card.Subtitle(fmt.Sprintf("观察等级变化：%s → %s", watchLevelLabel(fromLevel), watchLevelLabel(w.Level)))
	p.appendWatchSection(card, w)
	card.Note(creditNote + " · Watch 为 AI 预测，非官方承诺")
	p.send(ctx, card)
}

// notifyWatchUpdate watch 概率/窗口更新。
func (p *Poller) notifyWatchUpdate(ctx context.Context, w *Watch) {
	card := feishu.NewCard("🔄 重置观察更新", watchTemplate(w.Level))
	p.appendWatchSection(card, w)
	card.Note(creditNote + " · Watch 为 AI 预测，非官方承诺")
	p.send(ctx, card)
}

// notifyWatchExpired watch 过期。
func (p *Poller) notifyWatchExpired(ctx context.Context) {
	card := feishu.NewCard("⌛ 重置观察已结束", "grey")
	card.Markdown("此前的重置观察窗口已过期，暂无活跃观察。")
	card.Note(creditNote)
	p.send(ctx, card)
}

// appendWatchSection 向卡片追加 watch 详情。
func (p *Poller) appendWatchSection(card *feishu.Card, w *Watch) {
	card.HR()
	md := fmt.Sprintf("**观察等级**：%s\n", watchLevelLabel(w.Level))
	if w.ResetChancePercent != nil {
		md += fmt.Sprintf("**重置概率**：%d%%\n", *w.ResetChancePercent)
	}
	md += fmt.Sprintf("**预报窗口**：%s\n", w.ForecastWindow)
	md += fmt.Sprintf("**观察时间**：%s\n", fmtTimeZH(w.ObservedAt))
	md += fmt.Sprintf("**窗口截止**：%s\n", fmtTimeZH(w.ExpiresAt))
	md += w.Text + "\n" + sourceLink(w.Source)
	card.Markdown(md)
}

// appendScheduledSection 向卡片追加 scheduled 详情。
func (p *Poller) appendScheduledSection(card *feishu.Card, s *Scheduled) {
	card.HR()
	card.Markdown(fmt.Sprintf("**待执行预告**：%s\n**预计执行**：%s\n%s",
		s.Text,
		fmtTimeZH(s.ScheduledFor),
		sourceLink(s.Source),
	))
}

func watchLevelLabel(level string) string {
	switch level {
	case "strong":
		return "🔴 强（Strong）"
	case "elevated":
		return "🟡 中（Elevated）"
	default:
		return level
	}
}

func watchTitle(level string) string {
	switch level {
	case "strong":
		return "🔴 重置概率升高：Strong"
	case "elevated":
		return "🟡 重置概率升高：Elevated"
	default:
		return "👀 重置观察更新"
	}
}

func watchTemplate(level string) string {
	switch level {
	case "strong":
		return "red"
	case "elevated":
		return "yellow"
	default:
		return "blue"
	}
}

func (p *Poller) send(ctx context.Context, card *feishu.Card) error {
	if err := p.notifier.SendCard(ctx, card); err != nil {
		p.logger.Error("推送卡片失败", "err", err)
		return err
	}
	return nil
}
