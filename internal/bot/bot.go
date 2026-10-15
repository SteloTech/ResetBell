// Package bot 交互中枢：菜单卡片、视图路由、文本指令。
package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"tibocheck/internal/engine"
	"tibocheck/internal/feishu"
	"tibocheck/internal/resets"
	"tibocheck/internal/store"
	"tibocheck/internal/sub2api"
)

// Bot 交互机器人：处理文本指令与卡片按钮回调。
type Bot struct {
	client   *feishu.Client
	tracker  *sub2api.Tracker
	st       engine.Store
	logger   *slog.Logger
	version  string
	settings PushSettings
}

// PushSettings 推送设置快照（设置视图展示 + 后续交互改调用）。
type PushSettings struct {
	Digest  bool              // 每日摘要
	Rules   map[string]bool   // 引擎规则 → 是否推送
	Windows map[string]bool   // 窗口类型 → 比例提醒是否推送
	Resets  map[string]bool   // resets 事件 → 是否推送
}

// New 创建机器人。
func New(client *feishu.Client, tracker *sub2api.Tracker, st engine.Store, logger *slog.Logger, version string) *Bot {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Bot{
		client:   client,
		tracker:  tracker,
		st:       st,
		logger:   logger,
		version:  version,
		settings: defaultPushSettings(),
	}
}

// defaultPushSettings 默认全部开启（未配置 config 时的兜底展示）。
func defaultPushSettings() PushSettings {
	return PushSettings{
		Digest: true,
		Rules: map[string]bool{
			"good_time": true, "burn_fast": true, "weekly_warn": true,
			"weekly_urgent": true, "window_burn": true, "credits_expire": true, "anomaly": true,
		},
		Windows: map[string]bool{"5h": true, "weekly": true, "monthly": true},
		Resets:  map[string]bool{"reset_executed": true, "scheduled": true, "watch": true},
	}
}

// SetSettings 更新推送设置快照。
func (b *Bot) SetSettings(s PushSettings) {
	b.settings = s
}

// ---- 持久化的 resets 状态 ----

const resetsStatusKey = "resets_status"

// SaveResetsStatus 持久化最新 resets 状态（poller 回调）。
func (b *Bot) SaveResetsStatus(status *resets.Status) {
	if b.st == nil {
		return
	}
	raw, err := json.Marshal(status)
	if err != nil {
		return
	}
	_ = b.st.SetKV(resetsStatusKey, string(raw))
}

func (b *Bot) loadResetsStatus() *resets.Status {
	if b.st == nil {
		return nil
	}
	raw, ok, err := b.st.GetKV(resetsStatusKey)
	if err != nil || !ok || raw == "" {
		return nil
	}
	var s resets.Status
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil
	}
	return &s
}

// ---- 文本指令 ----

// HandleMessage 处理收到的文本消息。
func (b *Bot) HandleMessage(ctx context.Context, chatID, chatType, text string) error {
	switch strings.TrimSpace(text) {
	case "菜单", "menu", "/menu", "帮助", "help":
		return b.client.SendCard(ctx, b.MenuCard())
	case "订阅", "状态", "status", "/status":
		return b.client.SendCard(ctx, b.AccountsView())
	case "重置", "resets", "/resets":
		return b.client.SendCard(ctx, b.ResetsView())
	case "设置", "推送", "settings", "/settings":
		return b.client.SendCard(ctx, b.SettingsView())
	}
	return nil
}

// ---- 卡片按钮回调 ----

// HandleCardAction 处理按钮回调：返回原地更新的卡片。
func (b *Bot) HandleCardAction(value map[string]any, messageID string) (string, *feishu.Card) {
	action, _ := value["action"].(string)
	switch action {
	case "menu":
		return "返回菜单", b.MenuCard()
	case "view_accounts":
		return "订阅总览", b.AccountsView()
	case "view_resets":
		return "Codex 重置状态", b.ResetsView()
	case "view_settings":
		return "推送设置", b.SettingsView()
	case "refresh_resets":
		return "已刷新", b.ResetsView()
	}
	b.logger.Debug("未知卡片回调动作", "action", action)
	return "", nil
}

// ---- 卡片构建 ----

// MenuCard 主菜单卡片。
func (b *Bot) MenuCard() *feishu.Card {
	card := feishu.NewCard("🤖 TiboCheck 控制台", "blue")
	card.Subtitle("AI 订阅与 Codex 重置监控")
	card.Markdown("点击按钮查看对应信息：")
	card.ButtonRow([]feishu.ButtonSpec{
		{Text: "📋 订阅总览", Type: "primary_filled", Size: "small", Action: "view_accounts"},
		{Text: "🛰️ Codex 重置", Type: "primary", Size: "small", Action: "view_resets"},
		{Text: "⚙️ 推送设置", Type: "default", Size: "small", Action: "view_settings"},
	})
	card.Note("发送「菜单」随时唤起 · " + b.version)
	return card
}

// 规则展示名（设置视图用）。
var ruleLabels = []struct {
	key   string
	label string
}{
	{"good_time", "🟢 该用了（窗口快重置且用量落后）"},
	{"burn_fast", "🟠 烧太快（用量超前时间进度）"},
	{"weekly_warn", "🟡 用量告警（≥80%）"},
	{"weekly_urgent", "🔴 用量告急（≥95%）"},
	{"window_burn", "📊 单 5h 窗口吃掉过多 7d 预算"},
	{"credits_expire", "🏦 banked credits 临期"},
	{"anomaly", "⚠️ 账号异常 / 限流 / 凭据过期"},
}

// windowLabels 窗口类型展示名。
var windowLabels = []struct {
	key   string
	label string
}{
	{"5h", "5 小时窗口"},
	{"weekly", "7 天周预算"},
	{"monthly", "月度计费周期"},
}

// resetsEventLabels resets 事件展示名。
var resetsEventLabels = []struct {
	key   string
	label string
}{
	{"reset_executed", "✅ 新重置已执行"},
	{"scheduled", "⏳ 预告发布 / 撤回"},
	{"watch", "👀 活跃观察（出现/升级/解除）"},
}

// SettingsView 推送设置视图：当前各类通知的开关状态。
func (b *Bot) SettingsView() *feishu.Card {
	card := feishu.NewCard("⚙️ 推送设置", "grey")
	card.Subtitle("当前各类通知的开关状态")

	onOff := func(on bool) string {
		if on {
			return "✅"
		}
		return "⭕"
	}

	md := "**每日摘要**\n"
	md += onOff(b.settings.Digest) + " 每日订阅摘要卡片\n"

	md += "\n**用量提醒规则**\n"
	for _, r := range ruleLabels {
		on := true
		if b.settings.Rules != nil {
			if v, ok := b.settings.Rules[r.key]; ok {
				on = v
			}
		}
		md += onOff(on) + " " + r.label + "\n"
	}

	md += "\n**窗口粒度**（比例类提醒只对开启的窗口生效）\n"
	for _, w := range windowLabels {
		on := true
		if b.settings.Windows != nil {
			if v, ok := b.settings.Windows[w.key]; ok {
				on = v
			}
		}
		md += onOff(on) + " " + w.label + "\n"
	}

	md += "\n**Codex 重置事件**\n"
	for _, e := range resetsEventLabels {
		on := true
		if b.settings.Resets != nil {
			if v, ok := b.settings.Resets[e.key]; ok {
				on = v
			}
		}
		md += onOff(on) + " " + e.label + "\n"
	}

	card.Markdown(md)
	card.ButtonRow([]feishu.ButtonSpec{
		{Text: "↩️ 返回菜单", Type: "default", Size: "small", Action: "menu"},
	})
	card.Note("修改 config.yaml 中 engine/resets 段落后重启生效 · TiboCheck " + b.version)
	return card
}

// AccountsView 订阅总览视图（表格 + 进度条 + 趋势 + 返回按钮）。
func (b *Bot) AccountsView() *feishu.Card {
	var snap *sub2api.Snapshot
	if b.tracker != nil {
		snap = b.tracker.Latest()
	}
	var chartSpec map[string]any
	if b.st != nil && snap != nil {
		chartSpec = engine.BuildTrendChart(b.st, snap)
	}
	if snap == nil {
		card := feishu.NewCard("📋 订阅总览", "grey")
		card.Markdown("暂无数据：Sub2API 快照还未就绪（检查 admin token 是否有效）。")
		card.Button("↩️ 返回菜单", "default", "menu", nil)
		return card
	}
	card := engine.BuildDigestCard(snap, chartSpec)
	// 标题改为视图语义，追加返回按钮
	card.Header.Title = feishu.CardText{Tag: "plain_text", Content: "📋 订阅总览"}
	card.Button("↩️ 返回菜单", "default", "menu", nil)
	return card
}

// ResetsView Codex 重置状态视图（表格 + 周期进度条 + 分钟/小时粒度相对时间）。
func (b *Bot) ResetsView() *feishu.Card {
	status := b.loadResetsStatus()
	card := feishu.NewCard("🛰️ Codex 重置状态", "blue")
	card.Subtitle("Data from codex-resets.com")

	if status == nil {
		card.Markdown("⏳ 暂无数据：resets 轮询还未完成首次拉取，稍后点「刷新」重试。")
		card.ButtonRow([]feishu.ButtonSpec{
			{Text: "🔄 刷新", Type: "primary", Action: "refresh_resets"},
			{Text: "↩️ 返回菜单", Type: "default", Action: "menu"},
		})
		return card
	}

	now := time.Now()
	d := status.Data

	// ---- 核心指标表 ----
	columns := []feishu.TableColumn{
		{Name: "item", DisplayName: "指标", DataType: "text", Width: "92px"},
		{Name: "value", DisplayName: "当前", DataType: "lark_md"},
	}
	rows := make([]map[string]any, 0, 4)

	lastResetAt := d.Stats.LastResetAt
	if lastResetAt == nil && d.LatestReset != nil {
		t := d.LatestReset.AnnouncedAt
		lastResetAt = &t
	}

	if d.LatestReset != nil {
		rows = append(rows, map[string]any{
			"item": "最近重置",
			"value": fmt.Sprintf("%s **%s**",
				resetTypeLabel(d.LatestReset.ResetType),
				fmtTimeCST(d.LatestReset.AnnouncedAt)),
		})
	} else if lastResetAt != nil {
		rows = append(rows, map[string]any{"item": "最近重置", "value": fmtTimeCST(*lastResetAt)})
	}

	if lastResetAt != nil {
		since := now.Sub(*lastResetAt)
		if since < 0 {
			since = 0
		}
		rows = append(rows, map[string]any{
			"item":  "距上次",
			"value": fmt.Sprintf("**%s**前", fmtRelDuration(since)),
		})
	}

	// 平均间隔 + 下次预计
	var avg time.Duration
	if d.Stats.AvgIntervalDays != nil {
		avg = time.Duration(*d.Stats.AvgIntervalDays * 24 * float64(time.Hour))
		cell := fmt.Sprintf("**%s**", fmtRelDuration(avg))
		if d.Stats.Total > 0 {
			cell += fmt.Sprintf(" <font color='grey'>· %d 次样本</font>", d.Stats.Total)
		}
		rows = append(rows, map[string]any{"item": "平均间隔", "value": cell})
	}
	if len(rows) > 0 {
		card.Table(columns, rows, 10)
	}

	// ---- 倒计时：距下次预计重置 ----
	if avg > 0 && lastResetAt != nil {
		next := lastResetAt.Add(avg)
		remain := next.Sub(now)
		card.HR()
		card.MarkdownAligned(
			fmt.Sprintf("<font color='grey'>⏳ 距下次预计重置 · 预计 %s</font>", fmtTimeCST(next)),
			"center", "footnote")
		switch {
		case remain <= 0:
			card.MarkdownAligned(
				fmt.Sprintf("<font color='red'>**已超期 %s**</font>", fmtRelDuration(-remain)),
				"center", "heading-1")
			card.MarkdownAligned("<font color='grey'>随时可能重置，留意额度恢复</font>", "center", "footnote")
		default:
			color := ""
			if remain < 24*time.Hour {
				color = "orange"
			}
			open, close := "", ""
			if color != "" {
				open, close = fmt.Sprintf("<font color='%s'>", color), "</font>"
			}
			card.MarkdownAligned(
				fmt.Sprintf("%s**%s**%s", open, fmtRelDuration(remain), close),
				"center", "heading-1")
			if ratio := float64(now.Sub(*lastResetAt)) / float64(avg); ratio >= 0 {
				card.MarkdownAligned(
					fmt.Sprintf("<font color='grey'>本周期已过 %.0f%%</font>", ratio*100),
					"center", "footnote")
			}
		}
	}

	// ---- 活跃观察 ----
	if w := d.ActiveWatch; w != nil {
		card.HR()
		md := fmt.Sprintf("**👀 活跃观察 · %s**", watchLevelLabel(w.Level))
		if w.ResetChancePercent != nil {
			md += fmt.Sprintf("　<font color='%s'>**%d%%** 概率</font>", watchChanceColor(*w.ResetChancePercent), *w.ResetChancePercent)
		}
		md += "\n"
		if remain := w.ExpiresAt.Sub(now); remain > 0 {
			md += fmt.Sprintf("预报窗口：%s\n截止：%s（还剩 %s）",
				w.ForecastWindow, fmtTimeCST(w.ExpiresAt), fmtRelDuration(remain))
		} else {
			md += fmt.Sprintf("预报窗口：%s\n截止：%s（已过期）", w.ForecastWindow, fmtTimeCST(w.ExpiresAt))
		}
		card.Markdown(md)
	}

	// ---- 待执行预告 ----
	if s := d.ScheduledReset; s != nil {
		card.HR()
		md := fmt.Sprintf("**⏳ 待执行预告 · %s**\n", resetTypeLabel(s.ResetType))
		if !s.ScheduledFor.IsZero() {
			if remain := s.ScheduledFor.Sub(now); remain > 0 {
				md += fmt.Sprintf("预计 **%s** 执行（还有 %s）\n",
					fmtTimeCST(s.ScheduledFor), fmtRelDuration(remain))
			} else {
				md += fmt.Sprintf("预计 **%s** 执行（时间已到）\n", fmtTimeCST(s.ScheduledFor))
			}
		}
		md += fmt.Sprintf("<font color='grey'>%s</font>", s.Text)
		card.Markdown(md)
	}

	// ---- 底部按钮：四个入口并排一行 ----
	row := []feishu.ButtonSpec{
		{Text: "📅 重置日历", Type: "default", Size: "small", URL: "https://codex-resets.com"},
	}
	if d.LatestReset != nil && d.LatestReset.Source.URL != "" {
		row = append(row, feishu.ButtonSpec{
			Text: "🐦 推文原址", Type: "default", Size: "small", URL: d.LatestReset.Source.URL,
		})
	}
	row = append(row,
		feishu.ButtonSpec{Text: "🔄 刷新", Type: "primary", Size: "small", Action: "refresh_resets"},
		feishu.ButtonSpec{Text: "↩️ 返回菜单", Type: "default", Size: "small", Action: "menu"},
	)
	card.ButtonRow(row)
	card.Note("Data from codex-resets.com · Watch 为 AI 预测，非官方承诺")
	return card
}

// fmtRelDuration 人类可读时长（委托 feishu.FmtRelDuration）。
func fmtRelDuration(d time.Duration) string { return feishu.FmtRelDuration(d) }

func watchChanceColor(pct int) string {
	switch {
	case pct >= 70:
		return "red"
	case pct >= 40:
		return "orange"
	default:
		return "grey"
	}
}

func fmtTimeCST(t time.Time) string {
	return t.In(time.FixedZone("CST", 8*3600)).Format("01-02 15:04")
}

func resetTypeLabel(t string) string {
	if t == "banked" {
		return "🏦 Banked"
	}
	return "✅ 常规"
}

func watchLevelLabel(level string) string {
	switch level {
	case "strong":
		return "🔴 Strong"
	case "elevated":
		return "🟡 Elevated"
	}
	return level
}

// 供 store.UsagePoint 引用检查（避免未使用告警）
var _ = store.UsagePoint{}
