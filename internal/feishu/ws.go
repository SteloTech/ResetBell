package feishu

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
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
// onMessage 和 onCardAction 的 actor 均来自飞书事件，不从消息或卡片内容读取。
// onCardAction：收到卡片按钮回调（action value, messageID）；返回 (toast, newCard)：
// newCard 非空则原地更新被点击的卡片。
func (l *BindListener) Start(
	ctx context.Context,
	botOpenID func(context.Context) (string, error),
	onWelcome func(string) error,
	onMenu func(string, string, string) error,
	onMessage func(chatID, chatType, text, msgID, actor string) error,
	onCardAction func(value map[string]any, messageID, chatID, zone, actor string) (string, *Card),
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
		OnP2MessageReceiveV1(func(eventCtx context.Context, event *larkim.P2MessageReceiveV1) error {
			text, actor, err := messageCommand(eventCtx, event.Event, botOpenID)
			if err != nil || text == "" {
				return err
			}
			msg := event.Event.Message
			chatID, chatType := deref(msg.ChatId), deref(msg.ChatType)
			l.logger.Debug("收到飞书消息", "chat_id", chatID, "chat_type", chatType)
			return onMessage(chatID, chatType, text, deref(msg.MessageId), actor)
		}).
		OnP2CardActionTrigger(func(_ context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			if event.Event == nil || event.Event.Action == nil {
				return nil, nil
			}
			action := event.Event.Action
			value := map[string]any{"action": action.Value["action"], "date": action.Value["date"], "zone": action.Timezone}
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
			l.logger.Debug("收到卡片回调", "action", value["action"], "message_id", msgID)

			actor := ""
			if event.Event.Operator != nil {
				actor = event.Event.Operator.OpenID
			}
			toast, newCard := onCardAction(value, msgID, chatID, action.Timezone, actor)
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

var mentionToken = regexp.MustCompile(`@_user_[0-9]+`)

// Only Feishu event metadata identifies the actor and the mention target.
// Matching whole tokens prevents @_user_1 from matching @_user_10.
func messageCommand(ctx context.Context, e *larkim.P2MessageReceiveV1Data, botOpenID func(context.Context) (string, error)) (string, string, error) {
	if e == nil || e.Message == nil || e.Sender == nil || e.Sender.SenderId == nil || deref(e.Sender.SenderType) != "user" {
		return "", "", nil
	}
	actor := deref(e.Sender.SenderId.OpenId)
	m := e.Message
	if actor == "" || deref(m.ChatId) == "" || deref(m.MessageType) != "text" {
		return "", "", nil
	}
	var body struct{ Text string }
	if json.Unmarshal([]byte(deref(m.Content)), &body) != nil {
		return "", "", nil
	}
	text := strings.TrimSpace(body.Text)
	if deref(m.ChatType) == "p2p" {
		return text, actor, nil
	}
	if deref(m.ChatType) != "group" || len(m.Mentions) == 0 || !mentionToken.MatchString(text) {
		return "", "", nil
	}
	id, err := botOpenID(ctx)
	if err != nil || id == "" {
		return "", "", err
	}
	for _, mention := range m.Mentions {
		if mention == nil || mention.Id == nil || deref(mention.Id.OpenId) != id {
			continue
		}
		key := deref(mention.Key)
		stripped := mentionToken.ReplaceAllStringFunc(text, func(token string) string {
			if token == key {
				return " "
			}
			return token
		})
		if stripped != text {
			if text = strings.TrimSpace(stripped); text == "" {
				text = "菜单"
			}
			return text, actor, nil
		}
	}
	return "", "", nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
