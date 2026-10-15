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

	"tibocheck/internal/bot"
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
	rebind := flag.Bool("rebind", false, "清除已绑定的监控群，重新进入绑定模式")
	digestNow := flag.Bool("digest-now", false, "立即发送一次每日摘要（测试用）")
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

	// 存储（始终开启：绑定状态也存这里）
	st, err := store.Open(cfg.Store.Path)
	if err != nil {
		slog.Error("打开存储失败", "err", err, "path", cfg.Store.Path)
		os.Exit(1)
	}
	defer st.Close()

	// 飞书客户端。chat_id 解析优先级：config 显式配置 > 存储的绑定 > 绑定模式
	feishuClient := feishu.NewClient(cfg.Feishu.AppID, cfg.Feishu.AppSecret, "", cfg.Feishu.DryRun, logger)
	if *rebind {
		if err := st.SetKV("bound_chat_id", ""); err != nil {
			slog.Warn("清除绑定记录失败", "err", err)
		}
		slog.Info("已清除绑定记录，进入绑定模式")
	}
	chatID := cfg.Feishu.ChatID
	chatIDSource := "config"
	if chatID == "" {
		if v, ok, _ := st.GetKV("bound_chat_id"); ok && v != "" {
			chatID = v
			chatIDSource = "store"
		}
	}
	// 交互机器人（指令 + 菜单）在 tracker 创建后初始化（见下方 botInstance）
	if chatID != "" {
		feishuClient.SetChatID(chatID)
		slog.Info("监控群已就绪", "chat_id", chatID, "source", chatIDSource)
	}

	// 交互机器人（指令 + 菜单）——在 tracker 创建后初始化
	var botInstance *bot.Bot

	// 长连接监听（消息指令 + 卡片按钮回调）。
	// 未绑定时首条消息触发绑定；已绑定时处理菜单指令。
	if !cfg.Feishu.DryRun {
		listener := feishu.NewBindListener(cfg.Feishu.AppID, cfg.Feishu.AppSecret, logger)
		go func() {
			err := listener.Start(ctx,
				func(chatID, chatType, text string) error {
					if feishuClient.ChatID() == "" {
						// 绑定流程
						if feishuClient.BindChatIDOnce(chatID) {
							if err := st.SetKV("bound_chat_id", chatID); err != nil {
								slog.Warn("保存绑定失败", "err", err)
							}
							slog.Info("🎉 监控会话绑定成功", "chat_id", chatID, "chat_type", chatType)
							// 绑定成功直接发菜单卡片
							if botInstance != nil {
								if err := feishuClient.SendCard(context.Background(), botInstance.MenuCard()); err != nil {
									slog.Warn("发送菜单卡片失败", "err", err)
								}
							}
						}
						return nil
					}
					// 指令处理
					if botInstance != nil {
						return botInstance.HandleMessage(context.Background(), chatID, chatType, text)
					}
					return nil
				},
				func(value map[string]any, messageID string) (string, *feishu.Card) {
					if botInstance == nil {
						return "", nil
					}
					return botInstance.HandleCardAction(value, messageID)
				},
			)
			if err != nil {
				slog.Error("飞书长连接异常退出（请检查应用是否开启长连接模式并订阅 im.message.receive_v1 事件与卡片回调）", "err", err)
			}
		}()
	}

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

	// 交互机器人就绪（tracker/engine 均已创建）
	botInstance = bot.New(feishuClient, tracker, st, logger, version)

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
	var digest *engine.Digest
	if eng != nil {
		digestAtParsed, _ := time.Parse("15:04", cfg.Engine.DailyDigestAt)
		digest = engine.NewDigest(eng, feishuClient, st, digestAtParsed)
	}

	if tracker != nil {
		// -digest-now：捕获首个快照发完摘要即退出
		firstSnap := make(chan *sub2api.Snapshot, 1)

		go func() {
			err := tracker.Run(ctx, func(snap *sub2api.Snapshot) {
				if eng != nil {
					eng.RecordUsage(snap)
					alerts := eng.Evaluate(ctx, snap)
					eng.Dispatch(ctx, alerts)
				}
				slog.Debug("sub2api 快照已更新", "accounts", len(snap.Accounts))
				select {
				case firstSnap <- snap:
				default:
				}
			})
			if err != nil {
				errCh <- fmt.Errorf("sub2api tracker: %w", err)
			}
		}()

		if *digestNow && digest != nil {
			go func() {
				select {
				case snap := <-firstSnap:
					digest.SendNow(ctx, snap)
				case <-time.After(60 * time.Second):
					slog.Error("等待快照超时（检查 Sub2API token）")
				}
				stop()
			}()
		}
	} else {
		slog.Info("sub2api 追踪未启用")
	}

	// M3: 每日摘要定时任务
	if digest != nil && tracker != nil {
		go func() {
			if err := digest.Run(ctx, tracker.Latest); err != nil {
				errCh <- fmt.Errorf("digest: %w", err)
			}
		}()
	}

	// M1: resets 轮询
	if cfg.Resets.Enabled {
		resetsClient := resets.NewClient(cfg.Resets.BaseURL)
		// 首启卡片去重：每天最多一张（避免反复重启时重复推送）
		firstRunNotify := cfg.Resets.FirstRunNotify
		if firstRunNotify {
			today := time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02")
			if last, ok, _ := st.GetKV("resets_startup_notify"); ok && last == today {
				firstRunNotify = false
				slog.Debug("resets 首启卡片今日已发过，跳过")
			} else {
				_ = st.SetKV("resets_startup_notify", today)
			}
		}
		poller := resets.NewPoller(resetsClient, feishuClient, cfg.Resets.PollInterval, firstRunNotify, logger)
		poller.OnStatus(botInstance.SaveResetsStatus)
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
