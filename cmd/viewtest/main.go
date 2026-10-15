//go:build viewtest

// 一次性测试：向已绑定的监控会话发送各视图卡片（真实数据，校验 table/chart/按钮渲染）。
// 运行：go run -tags viewtest ./cmd/viewtest
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"tibocheck/internal/bot"
	"tibocheck/internal/config"
	"tibocheck/internal/feishu"
	"tibocheck/internal/store"
	"tibocheck/internal/sub2api"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))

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

	// 真实 tracker：后台跑一轮，拿到带探测数据的快照
	s2a := sub2api.NewClient(cfg.Sub2API.BaseURL, cfg.Sub2API.AdminToken)
	tracker := sub2api.NewTracker(s2a, sub2api.TrackerConfig{
		Interval:        cfg.Sub2API.Interval,
		ProbeInterval:   cfg.Sub2API.Probe.Interval,
		StaleAfter:      cfg.Sub2API.Probe.Stale,
		ProbeMinGap:     cfg.Sub2API.Probe.MinGap,
		OnTokenBad:      func() { println("!! token 失效") },
	}, logger)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = tracker.Run(ctx, func(snap *sub2api.Snapshot) {}) }()

	var snap *sub2api.Snapshot
	for i := 0; i < 60; i++ {
		if snap = tracker.Latest(); snap != nil {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if snap == nil {
		panic("60s 内未拿到快照，检查 sub2api 配置")
	}
	println("快照就绪:", len(snap.Accounts), "个账号")

	b := bot.New(client, tracker, st, logger, "viewtest")
	// 真实推送设置（与主进程一致）
	on := func(p *bool) bool { return p == nil || *p }
	b.SetSettings(bot.PushSettings{
		Digest: on(cfg.Engine.DigestEnabled),
		Rules: map[string]bool{
			"good_time":      on(cfg.Engine.Rules.GoodTime),
			"burn_fast":      on(cfg.Engine.Rules.BurnFast),
			"weekly_warn":    on(cfg.Engine.Rules.WeeklyWarn),
			"weekly_urgent":  on(cfg.Engine.Rules.WeeklyUrgent),
			"window_burn":    on(cfg.Engine.Rules.WindowBurn),
			"credits_expire": on(cfg.Engine.Rules.CreditsExpire),
			"anomaly":        on(cfg.Engine.Rules.Anomaly),
		},
		Windows: map[string]bool{
			"5h":      on(cfg.Engine.Windows.FiveHour),
			"weekly":  on(cfg.Engine.Windows.Weekly),
			"monthly": on(cfg.Engine.Windows.Monthly),
		},
		Resets: map[string]bool{
			"reset_executed": on(cfg.Resets.Events.ResetExecuted),
			"scheduled":      on(cfg.Resets.Events.Scheduled),
			"watch":          on(cfg.Resets.Events.Watch),
		},
	})
	if err := client.SendCard(context.Background(), b.MenuCard()); err != nil {
		panic(err)
	}
	println("menu card sent")
	if err := client.SendCard(context.Background(), b.SettingsView()); err != nil {
		panic(err)
	}
	println("settings view sent")
	if err := client.SendCard(context.Background(), b.AccountsView()); err != nil {
		panic(err)
	}
	println("accounts view sent")
	if err := client.SendCard(context.Background(), b.ResetsView()); err != nil {
		panic(err)
	}
	println("resets view sent")
}
