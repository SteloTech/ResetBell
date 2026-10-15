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
	store    kvStore
	at       time.Time // 每天发送时间
}

// kvStore 抽象 store 的 KV 能力（便于测试）。
type kvStore interface {
	GetKV(key string) (string, bool, error)
	SetKV(key, value string) error
}

// NewDigest 创建每日摘要。
func NewDigest(engine *Engine, notifier Notifier, store kvStore, at time.Time) *Digest {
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

// sendDigest 发送摘要（同一天只发一次，跨天重置）。
func (d *Digest) sendDigest(ctx context.Context, snap *sub2api.Snapshot) {
	today := time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02")
	if d.store != nil {
		if last, ok, _ := d.store.GetKV("last_digest_date"); ok && last == today {
			return
		}
	}

	card := BuildDigestCard(snap)
	if err := d.notifier.SendCard(ctx, card); err != nil {
		return
	}
	if d.store != nil {
		_ = d.store.SetKV("last_digest_date", today)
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

// BuildDigestCard 构建全账号摘要卡片。
func BuildDigestCard(snap *sub2api.Snapshot) *feishu.Card {
	card := feishu.NewCard("📋 每日订阅摘要", "blue")
	now := time.Now()

	md := ""
	activeCount, issueCount := 0, 0

	for _, acc := range snap.Accounts {
		if acc.Status == "active" {
			activeCount++
		} else {
			issueCount++
		}

		// 账号头
		icon := "🟢"
		switch {
		case acc.Status != "active":
			icon = "🔴"
		case acc.RateLimited:
			icon = "🟠"
		}
		md += fmt.Sprintf("%s **%s**（%s）", icon, acc.Name, acc.Platform)
		if acc.Status != "active" {
			md += fmt.Sprintf(" · `%s`", acc.Status)
		}
		md += "\n"

		// 窗口行
		if len(acc.Windows) == 0 {
			md += "　— 暂无用量数据\n"
		}
		for _, w := range acc.Windows {
			remain := w.TimeRemaining(now).Round(time.Minute)
			md += fmt.Sprintf("　%s %s %.0f%% · %s 后重置\n",
				windowEmoji(w.UsedPercent), windowLabel(w.Kind), w.UsedPercent, remain)
		}

		// codex 衍生信息
		if share := acc.SecondaryShareOfPrimary(); share >= 0 {
			md += fmt.Sprintf("　💰 本 5h 已用周预算 **%.1f%%**\n", share)
		}
		if rc := acc.ResetCredits; rc != nil {
			exp := ""
			if rc.NearestExpiry != nil {
				exp = fmt.Sprintf("（最近 %s 过期）", fmtTime(rc.NearestExpiry))
			}
			md += fmt.Sprintf("　🏦 banked credits ×%d%s\n", rc.AvailableCount, exp)
		}
		md += "\n"
	}

	header := fmt.Sprintf("共 %d 个账号 · %d 正常 · %d 异常\n\n", len(snap.Accounts), activeCount, issueCount)
	card.Markdown(header + md)
	card.Note("TiboCheck · 每日 " + snap.At.In(time.FixedZone("CST", 8*3600)).Format("15:04") + " 自动发送")
	return card
}

func windowEmoji(pct float64) string {
	switch {
	case pct >= 95:
		return "🔴"
	case pct >= 80:
		return "🟠"
	case pct >= 50:
		return "🟡"
	default:
		return "🟢"
	}
}
