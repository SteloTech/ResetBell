package feishu

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	app "github.com/larksuite/oapi-sdk-go/v3/service/application/v6"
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
// onMessage：收到消息事件（chatID, chatType, text, msgID）。
// onCardAction：收到卡片按钮回调（action value, messageID）；返回 (toast, newCard)：
// newCard 非空则原地更新被点击的卡片。
func (l *BindListener) Start(
	ctx context.Context,
	onWelcome func(string) error,
	onMenu func(string, string, string) error,
	onMessage func(chatID, chatType, text, msgID string) error,
	onCardAction func(value map[string]any, messageID, chatID, zone string) (string, *Card),
) error {
	handler := dispatcher.NewEventDispatcher("", "").
		OnP1P2PChatCreatedV1(func(_ context.Context, e *larkim.P1P2PChatCreatedV1) error {
			if e.Event == nil || e.Event.Operator == nil || e.Event.User == nil || e.Event.Operator.OpenId == "" || e.Event.Operator.OpenId != e.Event.User.OpenId {
				return nil
			}
			return onWelcome(e.Event.ChatID)
		}).
		OnP2BotMenuV6(func(_ context.Context, e *app.P2BotMenuV6) error {
			if e.Event == nil || e.Event.Operator == nil || e.Event.Operator.OperatorId == nil || e.EventV2Base == nil || e.EventV2Base.Header == nil {
				return nil
			}
			key := deref(e.Event.EventKey)
			l.logger.Info("单聊菜单点击", "key", key)
			return onMenu(deref(e.Event.Operator.OperatorId.OpenId), key, e.EventV2Base.Header.EventID)
		}).
		OnP2MessageReceiveV1(func(_ context.Context, event *larkim.P2MessageReceiveV1) error {
			if event.Event == nil || event.Event.Message == nil {
				return nil
			}
			msg := event.Event.Message
			chatID, chatType := deref(msg.ChatId), deref(msg.ChatType)
			text := extractText(msg.Content, deref(msg.MessageType))
			l.logger.Debug("收到飞书消息", "chat_id", chatID, "chat_type", chatType)
			return onMessage(chatID, chatType, text, deref(msg.MessageId))
		}).
		OnP2CardActionTrigger(func(_ context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			if event.Event == nil || event.Event.Action == nil {
				return nil, nil
			}
			action := event.Event.Action
			value := action.Value
			if action.Tag == "date_picker" && (action.Name == "reset_day" || value["action"] == "reset_day") {
				value = map[string]any{"action": "reset_day", "date": action.Option, "zone": action.Timezone}
			}
			if action.Tag == "select_static" {
				name := action.Name
				if name == "" {
					name, _ = value["action"].(string)
				}
				selected := action.Option
				switch name {
				case "history_menu":
					selected = "history_" + selected
				case "analysis_menu", "more_menu", "view_menu", "platform_menu", "lead_menu", "quiet_menu":
				default:
					return nil, nil
				}
				value = map[string]any{"action": selected, "zone": action.Timezone, "date": value["date"]}
			}
			msgID, chatID := "", ""
			if event.Event.Context != nil {
				msgID = event.Event.Context.OpenMessageID
				chatID = event.Event.Context.OpenChatID
			}
			l.logger.Debug("收到卡片回调", "value", value, "message_id", msgID)

			toast, newCard := onCardAction(value, msgID, chatID, action.Timezone)
			if newCard == nil && toast != "" {
				return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "warning", Content: toast}}, nil
			}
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
	var msg struct{ Text string }
	if json.Unmarshal([]byte(*content), &msg) != nil {
		return ""
	}
	text := strings.TrimSpace(msg.Text)
	if strings.HasPrefix(text, "@_user_") {
		_, text, _ = strings.Cut(text, " ")
	}
	return strings.TrimSpace(text)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
