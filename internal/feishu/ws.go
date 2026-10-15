package feishu

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"

	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// BindListener WebSocket 长连接监听：消息事件 + 卡片按钮回调。
type BindListener struct {
	appID     string
	appSecret string
	logger    *slog.Logger
}

// NewBindListener 创建监听器。
func NewBindListener(appID, appSecret string, logger *slog.Logger) *BindListener {
	return &BindListener{appID: appID, appSecret: appSecret, logger: logger}
}

// Start 启动长连接并监听，阻塞直到 ctx 取消。
// onMessage：收到消息事件（chatID, chatType, text）。
// onCardAction：收到卡片按钮回调（action value, messageID）；返回 (toast, newCard)：
// newCard 非空则原地更新被点击的卡片。
// withCardAction：是否注册卡片回调处理（后台未配置卡片回调时传 false，
// 避免影响事件流；通过 FEISHU_CARD_ACTION=1 环境变量开启）。
func (l *BindListener) Start(
	ctx context.Context,
	onMessage func(chatID, chatType, text string) error,
	onCardAction func(value map[string]any, messageID string) (string, *Card),
) error {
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
	if os.Getenv("FEISHU_CARD_ACTION") == "1" {
		handler = handler.OnP2CardActionTrigger(func(_ context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			if event.Event == nil || event.Event.Action == nil {
				return nil, nil
			}
			value := event.Event.Action.Value
			msgID := ""
			if event.Event.Context != nil {
				msgID = event.Event.Context.OpenMessageID
			}
			l.logger.Debug("收到卡片回调", "value", value, "message_id", msgID)

			toast, newCard := onCardAction(value, msgID)
			if newCard == nil {
				return nil, nil
			}
			// 原地更新被点击的卡片
			cardJSON, err := newCard.JSON()
			if err != nil {
				return nil, err
			}
			resp := &callback.CardActionTriggerResponse{
				Card: &callback.Card{
					Type: "raw",
					Data: rawCardJSON(cardJSON),
				},
			}
			if toast != "" {
				resp.Toast = &callback.Toast{Type: "success", Content: toast}
			}
			return resp, nil
		})
	}

	cli := larkws.NewClient(l.appID, l.appSecret,
		larkws.WithEventHandler(handler),
		larkws.WithAutoReconnect(true),
		larkws.WithOnDisconnected(func() {
			l.logger.Warn("飞书长连接断开，将自动重连")
		}),
	)
	return cli.Start(ctx)
}

// rawCardJSON 把卡片 JSON 字符串解析为对象（callback.Card.Data 需要）。
func rawCardJSON(s string) map[string]any {
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil
	}
	return m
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
