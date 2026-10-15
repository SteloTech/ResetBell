package feishu

import (
	"context"
	"log/slog"
	"strings"

	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// BindListener WebSocket 长连接消息监听：用于绑定 chat_id（及未来的指令交互）。
type BindListener struct {
	appID     string
	appSecret string
	logger    *slog.Logger
}

// NewBindListener 创建监听器。
func NewBindListener(appID, appSecret string, logger *slog.Logger) *BindListener {
	return &BindListener{appID: appID, appSecret: appSecret, logger: logger}
}

// Start 启动长连接并监听消息事件，阻塞直到 ctx 取消。
// onMessage：每收到一条消息回调（chatID, chatType, text）；返回 error 决定是否中断。
func (l *BindListener) Start(ctx context.Context, onMessage func(chatID, chatType, text string) error) error {
	handler := dispatcher.NewEventDispatcher("", "").
		OnP2MessageReceiveV1(func(_ context.Context, event *larkim.P2MessageReceiveV1) error {
			if event.Event == nil || event.Event.Message == nil {
				return nil
			}
			msg := event.Event.Message
			chatID, chatType := deref(msg.ChatId), deref(msg.ChatType)
			text := extractText(msg.Content, deref(msg.MessageType))
			l.logger.Debug("收到飞书消息", "chat_id", chatID, "chat_type", chatType, "text", text)
			return onMessage(chatID, chatType, text)
		})

	cli := larkws.NewClient(l.appID, l.appSecret,
		larkws.WithEventHandler(handler),
		larkws.WithAutoReconnect(true),
		larkws.WithOnDisconnected(func() {
			l.logger.Warn("飞书长连接断开，将自动重连")
		}),
	)
	return cli.Start(ctx)
}

// extractText 从消息 content（JSON 字符串）中提取文本。
func extractText(content *string, msgType string) string {
	if content == nil {
		return ""
	}
	if msgType != "text" {
		return ""
	}
	// content: {"text":"..."}（可能带 @机器人 前缀）
	s := *content
	if i := strings.Index(s, "\"text\":\""); i >= 0 {
		rest := s[i+len("\"text\":\""):]
		if j := strings.Index(rest, "\""); j >= 0 {
			return strings.TrimSpace(rest[:j])
		}
	}
	return ""
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
