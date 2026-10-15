package engine

import (
	"context"
	"fmt"
	"time"

	"tibocheck/internal/feishu"
	"tibocheck/internal/sub2api"
)

// Digest 每日摘要生成器。
type Digest struct {
	engine   *Engine
	notifier Notifier
	store    Store
	at       time.Time // 每天发送时间
}

// kvStore 抽象 store 的 KV 能力（便于测试）。
type kvStore interface {
	GetKV(key string) (string, bool, error)
	SetKV(key, value string) error
}

// NewDigest 创建每日摘要。
func NewDigest(engine *Engine, notifier Notifier, store Store, at time.Time) *Digest {
	return &Digest{engine: engine, notifier: notifier, store: store, at: at}
}

// Run 阻塞运行，每天在指定时间发送摘要。
func (d *Digest) Run(ctx context.Context, snapshotFn func() *sub2api.Snapshot) error {
	for {
		next := nextRunAt(time.Now(), d.at)
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
			snap := snapshotFn()
			if snap == nil {
				continue // 还没有快照，跳过本轮
			}
			d.sendDigest(ctx, snap)
		}
	}
}

// SendNow 立即发送一次摘要（-digest-now 测试入口，绕过当日去重）。
func (d *Digest) SendNow(ctx context.Context, snap *sub2api.Snapshot) {
	var chartSpec map[string]any
	if d.store != nil {
		chartSpec = buildTrendChart(d.store, snap)
	}
	card := BuildDigestCard(snap, chartSpec)
	if err := d.notifier.SendCard(ctx, card); err != nil {
		d.engine.logger.Error("发送摘要失败", "err", err) //nolint:staticcheck // engine 可为 nil 时不会走到这
		return
	}
	_ = d.store.SetKV("last_digest_date", time.Now().In(cstZone()).Format("2006-01-02"))
}

// sendDigest 发送摘要（同一天只发一次，跨天重置）。
func (d *Digest) sendDigest(ctx context.Context, snap *sub2api.Snapshot) {
	today := time.Now().In(cstZone()).Format("2006-01-02")
	if d.store != nil {
		if last, ok, _ := d.store.GetKV("last_digest_date"); ok && last == today {
			return
		}
	}

	// 趋势图：周预算 48h 采样（各账号一条线）
	var chartSpec map[string]any
	if d.store != nil {
		chartSpec = buildTrendChart(d.store, snap)
	}

	card := BuildDigestCard(snap, chartSpec)
	if err := d.notifier.SendCard(ctx, card); err != nil {
		return
	}
	if d.store != nil {
		_ = d.store.SetKV("last_digest_date", today)
	}
}

// buildTrendChart 构建周预算用量趋势折线图（VChart 多系列）。
// 只纳入有周窗口的账号；采样不足的账号自动跳过。
func buildTrendChart(st Store, snap *sub2api.Snapshot) map[string]any {
	values := make([]map[string]any, 0, 64)
	for _, acc := range snap.Accounts {
		if acc.Window(sub2api.WindowWeekly) == nil {
			continue
		}
		pts, err := st.UsageSeries(acc.ID, string(sub2api.WindowWeekly), 48*time.Hour, 48)
		if err != nil || len(pts) < 3 {
			continue
		}
		for _, p := range pts {
			values = append(values, map[string]any{
				"time":  p.At.In(cstZone()).Format("01-02 15:04"),
				"value": p.Pct,
				"serie": acc.Name,
			})
		}
	}
	if len(values) < 3 {
		return nil // 数据还太少，不出图
	}
	return map[string]any{
		"type":    "line",
		"title":   map[string]any{"text": "周预算消耗趋势（近 48h）"},
		"data":    map[string]any{"values": values},
		"xField":  "time",
		"yField":  "value",
		"seriesField": "serie",
		"legends": map[string]any{"visible": true, "orient": "right"},
	}
}

func nextRunAt(now time.Time, at time.Time) time.Time {
	cst := time.FixedZone("CST", 8*3600)
	nowCST := now.In(cst)
	next := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), at.Hour(), at.Minute(), 0, 0, cst)
	if !next.After(nowCST) {
		next = next.Add(24 * time.Hour)
	}
	return next
}

// BuildDigestCard 构建全账号摘要卡片（2.0 升级版：表格 + 趋势图 + 标题标签）。
// chartSpec 非 nil 时在表格下方追加趋势图。
func BuildDigestCard(snap *sub2api.Snapshot, chartSpec map[string]any) *feishu.Card {
	card := feishu.NewCard("📋 每日订阅摘要", "blue")
	now := time.Now()

	activeCount, issueCount := 0, 0
	for _, acc := range snap.Accounts {
		if acc.Status == "active" {
			activeCount++
		} else {
			issueCount++
		}
	}
	if issueCount > 0 {
		card.TextTag(fmt.Sprintf("%d 异常", issueCount), "red")
	} else {
		card.TextTag("全部正常", "green")
	}
	card.TextTag(fmt.Sprintf("%d 账号", len(snap.Accounts)), "neutral")
	_ = activeCount

	// ---- 账号表格 ----
	columns := []feishu.TableColumn{
		{Name: "name", DisplayName: "账号", DataType: "text"},
		{Name: "platform", DisplayName: "平台", DataType: "text"},
		{Name: "status", DisplayName: "状态", DataType: "options"},
		{Name: "w5h", DisplayName: "5h 窗口", DataType: "lark_md"},
		{Name: "weekly", DisplayName: "周预算", DataType: "lark_md"},
		{Name: "reset", DisplayName: "下次重置", DataType: "text"},
	}
	rows := make([]map[string]any, 0, len(snap.Accounts))
	for _, acc := range snap.Accounts {
		row := map[string]any{
			"name":     acc.Name,
			"platform": acc.Platform,
		}
		if acc.Status == "active" && !acc.RateLimited {
			row["status"] = feishu.OptionTag("正常", "green")
		} else if acc.Status != "active" {
			row["status"] = feishu.OptionTag(acc.Status, "red")
		} else {
			row["status"] = feishu.OptionTag("限流", "orange")
		}

		if w5 := acc.Window(sub2api.Window5h); w5 != nil {
			row["w5h"] = fmt.Sprintf("%s %.0f%%", feishu.ProgressBar(w5.UsedPercent), w5.UsedPercent)
		} else {
			row["w5h"] = "—"
		}
		if wk := acc.Window(sub2api.WindowWeekly); wk != nil {
			row["weekly"] = fmt.Sprintf("%s %.0f%%", feishu.ProgressBar(wk.UsedPercent), wk.UsedPercent)
		} else {
			row["weekly"] = "—"
		}

		// 下次重置：取所有窗口中最早的重置时间
		var nextReset *time.Time
		for _, w := range acc.Windows {
			if w.ResetsAt.IsZero() {
				continue
			}
			t := w.ResetsAt
			if nextReset == nil || t.Before(*nextReset) {
				nextReset = &t
			}
		}
		if nextReset != nil {
			d := nextReset.Sub(now)
			switch {
			case d <= 0:
				row["reset"] = "已到期"
			case d < time.Hour:
				row["reset"] = fmt.Sprintf("%d 分钟后", int(d.Minutes()))
			case d < 24*time.Hour:
				row["reset"] = fmt.Sprintf("%.1f 小时后", d.Hours())
			default:
				row["reset"] = fmt.Sprintf("%.1f 天后", d.Hours()/24)
			}
		} else {
			row["reset"] = "—"
		}
		rows = append(rows, row)
	}
	card.Table(columns, rows, 10)

	// ---- 趋势图（有足够历史数据时） ----
	if chartSpec != nil {
		card.Chart(chartSpec, "16:9")
	}

	// ---- codex 专属补充：banked credits 预告 ----
	var creditsMd string
	for _, acc := range snap.Accounts {
		if rc := acc.ResetCredits; rc != nil && rc.AvailableCount > 0 {
			exp := ""
			if rc.NearestExpiry != nil {
				days := rc.NearestExpiry.Sub(now).Hours() / 24
				exp = fmt.Sprintf("（最近 %s 过期，%.1f 天）", fmtTime(rc.NearestExpiry), days)
			}
			creditsMd += fmt.Sprintf("- **%s**：banked credits ×%d%s\n", acc.Name, rc.AvailableCount, exp)
		}
	}
	if creditsMd != "" {
		card.HR()
		card.Markdown("**🏦 Banked Reset Credits**\n" + creditsMd)
	}

	card.Note(fmt.Sprintf("TiboCheck · 每日 %s 自动发送 · 快照时间 %s",
		snap.At.In(cstZone()).Format("15:04"),
		snap.At.In(cstZone()).Format("01-02 15:04")))
	return card
}

func cstZone() *time.Location { return time.FixedZone("CST", 8*3600) }
