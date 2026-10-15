//go:build digesttest

// 一次性测试：向已绑定的监控会话发送升级版摘要卡片（真实 API 校验 table/chart 渲染）。
// 运行：go run -tags digesttest ./cmd/digesttest
package main

import (
	"context"
	"log/slog"
	"time"

	"tibocheck/internal/config"
	"tibocheck/internal/engine"
	"tibocheck/internal/feishu"
	"tibocheck/internal/store"
	"tibocheck/internal/sub2api"
)

func main() {
	logger := slog.New(slog.NewTextHandler(nil, nil))
	_ = logger

	cfg, err := config.Load("config.yaml")
	if err != nil {
		panic(err)
	}

	client := feishu.NewClient(cfg.Feishu.AppID, cfg.Feishu.AppSecret, "", false, logger)

	st, err := store.Open(cfg.Store.Path)
	if err != nil {
		panic(err)
	}
	defer st.Close()
	if v, ok, _ := st.GetKV("bound_chat_id"); ok {
		client.SetChatID(v)
	}

	// 用真实账号数据构造快照（token 过期，这里手工模拟归一化结果）
	now := time.Now()
	snap := &sub2api.Snapshot{At: now}
	for _, a := range []struct {
		id     int64
		name   string
		plat   string
		w5     float64
		wk     float64
		wkIn   time.Duration
		status string
		credits int
	}{
		{1, "Myself", "openai", 0, 0, 7 * 24 * time.Hour, "active", 2},
		{2, "Pro #3", "openai", 35, 62, 5 * 24 * time.Hour, "active", 0},
		{3, "Pro #10", "openai", 10, 81, 3 * 24 * time.Hour, "active", 0},
		{4, "NuoMi", "openai", 0, 40, 6 * 24 * time.Hour, "error", 0},
		{5, "Kimi Myself", "kimi", 0, 33, 4 * 24 * time.Hour, "active", 0},
		{6, "#1", "grok", 24, 3, 5 * 24 * time.Hour, "active", 0},
	} {
		acc := &sub2api.Account{
			ID: a.id, Name: a.name, Platform: a.plat, Status: a.status, Schedulable: true,
			SnapshotAt: now,
		}
		acc.Windows = []*sub2api.Window{
			{Kind: sub2api.Window5h, UsedPercent: a.w5, ResetsAt: now.Add(2 * time.Hour), Duration: 5 * time.Hour},
			{Kind: sub2api.WindowWeekly, UsedPercent: a.wk, ResetsAt: now.Add(a.wkIn), Duration: 7 * 24 * time.Hour},
		}
		if a.plat == "openai" {
			v := 400.0
			acc.PrimaryOverSecondary = &v
		}
		if a.credits > 0 {
			exp := now.Add(48 * time.Hour)
			acc.ResetCredits = &sub2api.ResetCredit{AvailableCount: a.credits, NearestExpiry: &exp}
		}
		snap.Accounts = append(snap.Accounts, acc)

		// 顺便写入一点历史采样，验证趋势图
		for i := 0; i < 12; i++ {
			at := now.Add(time.Duration(-i) * 3 * time.Hour)
			_ = st.RecordUsageAt(a.id, string(sub2api.WindowWeekly), a.wk-float64(i)*1.5, at)
		}
	}

	// 趋势图
	chartSpec := buildChart(st, snap)
	card := engine.BuildDigestCard(snap, chartSpec)
	if err := client.SendCard(context.Background(), card); err != nil {
		panic(err)
	}
	println("digest card sent")
}

// buildChart 复制 engine.buildTrendChart 的逻辑（小工具不引私有函数）。
func buildChart(st *store.Store, snap *sub2api.Snapshot) map[string]any {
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
				"time":  p.At.In(time.FixedZone("CST", 8*3600)).Format("01-02 15:04"),
				"value": p.Pct,
				"serie": acc.Name,
			})
		}
	}
	if len(values) < 3 {
		return nil
	}
	return map[string]any{
		"type":       "line",
		"title":      map[string]any{"text": "周预算消耗趋势（近 48h）"},
		"data":       map[string]any{"values": values},
		"xField":     "time",
		"yField":     "value",
		"seriesField": "serie",
		"legends":    map[string]any{"visible": true, "orient": "right"},
	}
}
