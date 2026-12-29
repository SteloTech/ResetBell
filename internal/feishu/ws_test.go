package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestMessageCommand(t *testing.T) {
	for _, tc := range []struct {
		name, chatType, sender, text, mentionID, want string
	}{
		{"private", "p2p", "user", "  订阅  ", "", "订阅"},
		{"prefix", "group", "user", "@_user_1 订阅", "bot", "订阅"},
		{"suffix", "group", "user", "重置 @_user_1", "bot", "重置"},
		{"no spaces", "group", "user", "@_user_1历史", "bot", "历史"},
		{"only mention", "group", "user", "@_user_1", "bot", "菜单"},
		{"other recipient", "group", "user", "@_user_1 订阅", "other", ""},
		{"unmentioned", "group", "user", "订阅", "", ""},
		{"typed token", "group", "user", "@_user_1 订阅", "", ""},
		{"different key", "group", "user", "@_user_10 订阅", "bot", ""},
		{"bot sender", "group", "bot", "@_user_1 订阅", "bot", ""},
		{"unknown chat type", "other", "user", "@_user_1 订阅", "bot", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			str := func(s string) *string { return &s }
			content, err := json.Marshal(map[string]string{"text": tc.text, "actor": "spoof"})
			if err != nil {
				t.Fatal(err)
			}
			e := &larkim.P2MessageReceiveV1Data{
				Sender:  &larkim.EventSender{SenderType: &tc.sender, SenderId: &larkim.UserId{OpenId: str("actor")}},
				Message: &larkim.EventMessage{ChatType: &tc.chatType, ChatId: str("chat"), MessageType: str("text"), Content: str(string(content))},
			}
			if tc.mentionID != "" {
				e.Message.Mentions = []*larkim.MentionEvent{{Key: str("@_user_1"), Id: &larkim.UserId{OpenId: &tc.mentionID}}}
			}
			text, actor, err := messageCommand(context.Background(), e, func(context.Context) (string, error) {
				if tc.chatType != "group" || tc.sender != "user" || tc.mentionID == "" {
					t.Fatal("unexpected lookup")
				}
				return "bot", nil
			})
			if err != nil || text != tc.want || (text != "" && actor != "actor") {
				t.Fatalf("got %q, actor %q, err %v", text, actor, err)
			}
			if tc.name == "prefix" {
				idErr := errors.New("missing bot identity")
				if text, _, err := messageCommand(context.Background(), e, func(context.Context) (string, error) { return "", idErr }); text != "" || !errors.Is(err, idErr) {
					t.Fatal("identity error did not block command")
				}
			}
		})
	}
}
