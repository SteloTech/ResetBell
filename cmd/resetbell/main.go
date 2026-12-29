package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"

	"syscall"
	"time"

	"github.com/SteloTech/ResetBell/internal/bot"
	"github.com/SteloTech/ResetBell/internal/config"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
	"github.com/SteloTech/ResetBell/internal/store"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "config.yaml", "配置文件路径")
	rebind := flag.Bool("rebind", false, "清除已绑定的监控群，重新进入绑定模式")
	showVersion := flag.Bool("version", false, "打印版本")
	flag.Parse()

	if *showVersion {
		fmt.Println("resetbell", version)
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

	slog.Info("ResetBell 启动", "version", version, "config", *configPath)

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

	if chatID != "" {
		feishuClient.SetChatID(chatID)
		slog.Info("监控群已就绪", "chat_id", chatID, "source", chatIDSource)
	}

	botInstance := bot.New(feishuClient, st)
	botInstance.MigrateClocks(chatID)
	botInstance.Window = 30 * time.Second
	// 长连接监听（消息指令 + 卡片按钮回调）。
	// 只有单聊可触发初次绑定，群聊始终走独立指令流程。
	if !cfg.Feishu.DryRun {
		listener := feishu.NewBindListener(cfg.Feishu.AppID, cfg.Feishu.AppSecret, logger)
		go func() {
			err := listener.Start(ctx,
				feishuClient.BotOpenID,
				func(chat string) error { return botInstance.Welcome(ctx, chat) },
				func(user, key, id string) error {
					card := botInstance.NativeMenu(key, user)
					if card == nil {
						return nil
					}
					if id != "" {
						card.DeliveryKey = "menu:" + id
					}
					return feishuClient.ReplyMenu(ctx, card, user)
				},
				func(chatID, chatType, text, msgID, actor string) error {
					if chatType == "p2p" && feishuClient.ChatID() == "" {
						// 绑定流程
						if feishuClient.BindChatIDOnce(chatID) {
							if err := st.SetKV("bound_chat_id", chatID); err != nil {
								slog.Warn("保存绑定失败", "err", err)
							}
							slog.Info("🎉 监控会话绑定成功", "chat_id", chatID, "chat_type", chatType)
							// 绑定成功直接发菜单卡片
							if err := feishuClient.SendCard(context.Background(), botInstance.MenuCard()); err != nil {
								slog.Warn("发送菜单卡片失败", "err", err)
							}
						}
						return nil
					}
					return botInstance.HandleMessage(ctx, chatID, chatType, text, msgID, actor)
				},
				func(value map[string]any, messageID, chatID, zone, actor string) (string, *feishu.Card) {

					if chatID != "" && chatID == feishuClient.ChatID() {
						botInstance.RememberPreviewZone(zone)
					}
					return botInstance.Navigate(chatID, messageID, value, zone, actor)
				},
			)
			if err != nil {
				slog.Error("飞书长连接异常退出（请检查应用是否开启长连接模式并订阅 im.message.receive_v1 事件与卡片回调）", "err", err)
			}
		}()
	}

	// 各模块 goroutine
	errCh := make(chan error, 4)

	// M1: resets 轮询
	if cfg.Resets.Enabled {
		botInstance.DisabledProducts = map[string]bool{"antigravity": !config.ToggleOn(cfg.Resets.Antigravity), "claude": !config.ToggleOn(cfg.Resets.Claude)}
		botInstance.Scheduled = config.ToggleOn(cfg.Resets.Events.Scheduled)
		botInstance.Executed = cfg.Resets.Events.ResetExecuted != nil && *cfg.Resets.Events.ResetExecuted
		if !cfg.Feishu.DryRun {
			go botInstance.RunExtras(ctx)
			go feishuClient.SyncIcons(ctx, st)
			go botInstance.RunClocks(ctx, feishuClient)
		}
		go botInstance.MonitorUpcoming(ctx, config.ToggleOn(cfg.Resets.Antigravity))
		botInstance.Monitor(ctx, "codex", true)
		botInstance.Monitor(ctx, "claude", config.ToggleOn(cfg.Resets.Claude))
		botInstance.Monitor(ctx, "antigravity", config.ToggleOn(cfg.Resets.Antigravity))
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
		poller := resets.NewPoller(resetsClient, botInstance, cfg.Resets.PollInterval, firstRunNotify, logger)

		poller.OnCheck = botInstance.CodexHealth
		poller.OnStatus(func(s *resets.Status) { botInstance.SaveResetsStatus(s); botInstance.RecordCodex(ctx, s) })
		// 从持久化状态恢复 diff 基线：重启后不会把已通知过的事件再推一遍
		if raw, ok, _ := st.GetKV("resets_status"); ok && raw != "" {
			var saved resets.Status
			if err := json.Unmarshal([]byte(raw), &saved); err == nil {
				poller.RestoreBaseline(&saved)
				slog.Debug("已从持久化状态恢复 resets 基线")
			} else {
				slog.Warn("恢复 resets 基线失败（忽略）", "err", err)
			}
		}
		// 事件级推送开关
		resetsDisabled := map[string]bool{}
		for name, on := range map[string]*bool{
			"reset_executed": cfg.Resets.Events.ResetExecuted,
			"scheduled":      cfg.Resets.Events.Scheduled,
			"watch":          cfg.Resets.Events.Watch,
		} {
			if !config.ToggleOn(on) {
				resetsDisabled[name] = true
			}
		}
		if len(resetsDisabled) > 0 {
			names := make([]string, 0, len(resetsDisabled))
			for k := range resetsDisabled {
				names = append(names, k)
			}
			slog.Info("部分重置事件推送已关闭", "events", names)
		}
		resetsDisabled["reset_executed"] = !botInstance.Executed
		poller.SetEnabledEvents(resetsDisabled)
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
	slog.Info("ResetBell 已退出")
}
