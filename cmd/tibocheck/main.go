// TiboCheck — AI 订阅与 Codex 重置监控飞书机器人。
//
// M1: codex-resets.com 轮询推送（ETag 条件请求，30s 间隔）。
// M2: Sub2API 账号追踪（规划中）。
// M3: 智能提醒引擎（规划中）。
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
	"tibocheck/internal/feishu"
	"tibocheck/internal/resets"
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

	// 飞书客户端
	feishuClient := feishu.NewClient(cfg.Feishu.AppID, cfg.Feishu.AppSecret, cfg.Feishu.ChatID, cfg.Feishu.DryRun, logger)

	// 各模块 goroutine
	errCh := make(chan error, 4)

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
