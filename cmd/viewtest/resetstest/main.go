//go:build resetstest

// 一次性测试：向已绑定的监控会话发送新版 Codex 重置状态卡片（真实 API 校验渲染）。
// 运行：go run -tags resetstest ./cmd/viewtest/resetstest
package main

import (
	"context"
	"log/slog"

	"github.com/SteloTech/ResetBell/internal/bot"
	"github.com/SteloTech/ResetBell/internal/config"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/store"
)

func main() {
	logger := slog.New(slog.NewTextHandler(nil, nil))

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

	// bot 只需要 store（resets 状态从 KV 读取），tracker 传 nil
	b := bot.New(client, st)
	card := b.ResetsView()
	if err := client.SendCard(context.Background(), card); err != nil {
		panic(err)
	}
	println("resets card sent")
}
