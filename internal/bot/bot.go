// Package bot 交互中枢：菜单卡片、视图路由、文本指令。
package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
)

type Bot struct {
	guard               menuGuard
	prefsMu             sync.Mutex
	clockMu             sync.Mutex
	retire              chan struct{}
	Window              time.Duration
	pending             map[string]notice
	mu                  sync.Mutex
	Scheduled, Executed bool
	DisabledProducts    map[string]bool
	client              resets.Notifier
	st                  resets.KV
}

func New(client resets.Notifier, st resets.KV) *Bot {
	return &Bot{retire: make(chan struct{}, 1), client: client, st: st, Scheduled: true, Executed: true}
}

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
	var schedule *upcoming
	if status != nil && status.Data.ScheduledReset != nil {
		schedule = scheduledForecast(status.Data.ScheduledReset)
	}
	b.rememberSchedule("codex", schedule)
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
	if avg > 0 && lastResetAt != nil && d.ScheduledReset == nil {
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
func (b *Bot) MenuCard() *feishu.Card { return b.next("") }
func (b *Bot) HandleCardAction(value map[string]any, _ string) (string, *feishu.Card) {
	a, _ := value["action"].(string)
	switch a {
	case "reset_day", "calendar":
		day, _ := value["date"].(string)
		zone, _ := value["zone"].(string)
		return "", b.calendar(day, zone)
	case "settings", "news", "stats", "sources", "forecast", "accuracy", "history":
		return "已更新", b.ChatMenu("tibo_" + a)
	case "menu":
		return "下次重置", b.MenuCard()
	case "view_resets", "refresh_resets":
		return "Codex 下次重置", b.next("codex")
	case "codex", "claude", "antigravity":
		return names[a], b.next(a)
	case "history_codex", "history_claude", "history_antigravity":
		return "历史公告", b.recent(strings.TrimPrefix(a, "history_"))
	}
	return "", nil
}
func (b *Bot) HandleMessage(ctx context.Context, chatID, chatType, text, msgID string, actor ...string) error {
	client, ok := b.client.(chatClient)
	if !ok {
		return fmt.Errorf("missing chat reply client")
	}
	if chatID == "" || strings.TrimSpace(text) == "" || (chatType != "p2p" && chatType != "group") {
		return nil
	}
	a := command(text)
	if chatType == "p2p" {
		if err := b.st.SetKV("private:"+chatID, "1"); err != nil {
			return err
		}
		if a == "" {
			a = "home"
		}
	} else {
		if a == "" || (len(actor) == 0 && !b.owner(chatID)) {
			return nil
		}
		if err := b.st.SetKV("group:"+chatID, "1"); err != nil {
			return err
		}
	}
	key := ""
	if msgID != "" {
		key = "query:" + msgID
	}
	if a == "home" {
		return b.sendHome(ctx, client, chatID, key)
	}
	var c *feishu.Card
	if chatType == "group" {
		toast, card := b.groupView(chatID, map[string]any{"action": a}, "", actor)
		c = card
		if c == nil && toast != "" {
			c = feishu.NewCard(toast, "grey")
		}
	} else {
		_, c = b.view(chatID, map[string]any{"action": a}, "")
	}
	if c == nil {
		return nil
	}
	c.DeliveryKey = key
	return client.ReplyChat(ctx, c, chatID)
}
