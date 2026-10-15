// TiboCheck — AI 订阅与 Codex 重置监控飞书机器人。
//
// M1: codex-resets.com 轮询推送（ETag 条件请求，30s 间隔）。
// M2: Sub2API 账号追踪（轮询 + 主动探测，归一化窗口模型）。
// M3: 智能提醒引擎（比例计算 + 冷却去重 + 每日摘要）。
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"tibocheck/internal/config"
	"tibocheck/internal/engine"
	"tibocheck/internal/feishu"
	"tibocheck/internal/resets"
	"tibocheck/internal/store"
	"tibocheck/internal/sub2api"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "config.yaml", "配置文件路径")
	showVersion := flag.Bool("version", false, "打印版本")
	flag.Parse()

	if *showVersion {
		fmt.Println("tibocheck", version)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("加载配置失败", "err", err, "path", *configPath)
		os.Exit(1)
	}

	// 日志级别
	var level slog.Level
	switch cfg.Log.Level {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)

	slog.Info("TiboCheck 启动", "version", version, "config", *configPath)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 存储
	var st *store.Store
	if cfg.Sub2API.Enabled || cfg.Engine.Enabled {
		st, err = store.Open(cfg.Store.Path)
		if err != nil {
			slog.Error("打开存储失败", "err", err, "path", cfg.Store.Path)
			os.Exit(1)
		}
		defer st.Close()
	}

	// 飞书客户端
	feishuClient := feishu.NewClient(cfg.Feishu.AppID, cfg.Feishu.AppSecret, cfg.Feishu.ChatID, cfg.Feishu.DryRun, logger)

	// 各模块 goroutine
	errCh := make(chan error, 4)

	// M3: 提醒引擎（需要先建，tracker 的回调要用）
	var eng *engine.Engine
	var tracker *sub2api.Tracker

	if cfg.Sub2API.Enabled {
		s2aClient := sub2api.NewClient(cfg.Sub2API.BaseURL, cfg.Sub2API.AdminToken)

		// token 失效告警卡片
		onTokenBad := func() {
			card := feishu.NewCard("🔑 Sub2API Token 失效", "red")
			card.Markdown("TiboCheck 的 Sub2API admin token 已过期（有效期 24h）。\n\n请更新 `config.yaml` 中的 `sub2api.admin_token` 并重启。")
			card.Note("TiboCheck · 配置告警")
			if err := feishuClient.SendCard(context.Background(), card); err != nil {
				slog.Error("发送 token 告警失败", "err", err)
			}
		}

		probeEnabled := cfg.Sub2API.Probe.Enabled
		trackerCfg := sub2api.TrackerConfig{
			Interval:   cfg.Sub2API.Interval,
			OnTokenBad: onTokenBad,
		}
		if probeEnabled {
			trackerCfg.ProbeInterval = cfg.Sub2API.Probe.Interval
			trackerCfg.StaleAfter = cfg.Sub2API.Probe.Stale
			trackerCfg.ProbeMinGap = cfg.Sub2API.Probe.MinGap
		} else {
			// 探测关闭：兜底间隔设为极大值，仅保留被动快照
			trackerCfg.ProbeInterval = 365 * 24 * time.Hour
			trackerCfg.StaleAfter = 365 * 24 * time.Hour
			trackerCfg.ProbeMinGap = 365 * 24 * time.Hour
		}
		tracker = sub2api.NewTracker(s2aClient, trackerCfg, logger)
	}

	if cfg.Engine.Enabled && tracker != nil {
		rules := engine.DefaultRules()
		if cfg.Engine.WeeklyWarn != nil {
			rules.WeeklyWarn = *cfg.Engine.WeeklyWarn
		}
		if cfg.Engine.WeeklyUrgent != nil {
			rules.WeeklyUrgent = *cfg.Engine.WeeklyUrgent
		}
		if cfg.Engine.LowUseGap != nil {
			rules.LowUseGap = *cfg.Engine.LowUseGap
		}
		if cfg.Engine.BurnFastGap != nil {
			rules.BurnFastGap = *cfg.Engine.BurnFastGap
		}
		eng = engine.New(rules, st, feishuClient, tracker, logger)
	}

	// M2: sub2api 追踪 → M3: 引擎评估
	if tracker != nil {
		go func() {
			err := tracker.Run(ctx, func(snap *sub2api.Snapshot) {
				if eng != nil {
					eng.RecordUsage(snap)
					alerts := eng.Evaluate(ctx, snap)
					eng.Dispatch(ctx, alerts)
				}
				slog.Debug("sub2api 快照已更新", "accounts", len(snap.Accounts))
			})
			if err != nil {
				errCh <- fmt.Errorf("sub2api tracker: %w", err)
			}
		}()
	} else {
		slog.Info("sub2api 追踪未启用")
	}

	// M3: 每日摘要
	if eng != nil {
		digestAt, _ := time.Parse("15:04", cfg.Engine.DailyDigestAt)
		digest := engine.NewDigest(eng, feishuClient, st, digestAt)
		go func() {
			if err := digest.Run(ctx, tracker.Latest); err != nil {
				errCh <- fmt.Errorf("digest: %w", err)
			}
		}()
	}

	// M1: resets 轮询
	if cfg.Resets.Enabled {
		resetsClient := resets.NewClient(cfg.Resets.BaseURL)
		poller := resets.NewPoller(resetsClient, feishuClient, cfg.Resets.PollInterval, cfg.Resets.FirstRunNotify, logger)
		go func() {
			if err := poller.Run(ctx); err != nil {
				errCh <- fmt.Errorf("resets poller: %w", err)
			}
		}()
	} else {
		slog.Info("resets 轮询未启用")
	}

	// 等待退出信号或模块致命错误
	select {
	case <-ctx.Done():
		slog.Info("收到退出信号，正在停止…")
	case err := <-errCh:
		slog.Error("模块异常退出", "err", err)
	}

	// 给在途请求一点时间
	time.Sleep(500 * time.Millisecond)
	slog.Info("TiboCheck 已退出")
}
