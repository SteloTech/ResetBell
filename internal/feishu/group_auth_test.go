package feishu

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type identityTransport func(*http.Request) (*http.Response, error)

func (f identityTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func identityClient(t *testing.T, path string, responses ...string) (*Client, *atomic.Int32) {
	t.Helper()
	c := NewClient("cli_bot", "", "", false, slog.Default())
	c.accessToken = "unit"
	c.tokenExpire = time.Now().Add(time.Hour)
	var calls atomic.Int32
	c.http.Transport = identityTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.RequestURI() != path || r.Header.Get("Authorization") != "Bearer unit" {
			return nil, fmt.Errorf("unexpected request %s", r.URL)
		}
		i := int(calls.Add(1)) - 1
		if i >= len(responses) {
			return nil, fmt.Errorf("unexpected extra request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(responses[i]))}, nil
	})
	return c, &calls
}

func TestGroupAdminRoles(t *testing.T) {
	const path = "/open-apis/im/v1/chats/oc_chat?user_id_type=open_id"
	const roles = `{"code":0,"data":{"chat_mode":"group","owner_id":"ou_owner","owner_id_type":"open_id","user_manager_id_list":["ou_admin"],"bot_manager_id_list":["cli_bot"]}}`
	const revoked = `{"code":0,"data":{"chat_mode":"group","owner_id":"ou_owner"}}`
	c, calls := identityClient(t, path, roles, roles, revoked, roles)
	for _, tc := range []struct {
		actor string
		want  bool
	}{{"ou_owner", true}, {"ou_admin", true}, {"ou_admin", false}, {"ou_guest", false}} {
		ok, err := c.GroupAdmin(context.Background(), "oc_chat", tc.actor)
		if err != nil || ok != tc.want {
			t.Fatalf("%s got %t, %v", tc.actor, ok, err)
		}
	}
	for _, actor := range []string{"", "cli_bot", "ou_"} {
		if ok, err := c.GroupAdmin(context.Background(), "oc_chat", actor); ok || err == nil {
			t.Fatal("invalid actor accepted")
		}
	}
	if calls.Load() != 4 {
		t.Fatal("role lookup cached or invalid actor sent")
	}
}

func TestGroupAuthorizationFailsClosed(t *testing.T) {
	for _, body := range []string{
		`{"code":99991672,"data":{"chat_mode":"group","owner_id":"ou_owner","at_all_permission":"all_members"}}`,
		`{"code":0,"data":{"chat_mode":"p2p","owner_id":"ou_owner","at_all_permission":"all_members"}}`,
		`{"data":{"chat_mode":"group","owner_id":"ou_owner","at_all_permission":"all_members"}}`,
		`{"code":0,"data":{}}`, `bad`,
	} {
		c, _ := identityClient(t, "/open-apis/im/v1/chats/oc_chat?user_id_type=open_id", body, body)
		if ok, err := c.GroupAdmin(context.Background(), "oc_chat", "ou_owner"); ok || err == nil {
			t.Fatal(body)
		}
		if ok, err := c.CanMentionAll(context.Background(), "oc_chat"); ok || err == nil {
			t.Fatal(body)
		}
	}
}

func TestMentionAllRequiresBotRole(t *testing.T) {
	c, _ := identityClient(t, "/open-apis/im/v1/chats/oc_chat?user_id_type=open_id",
		`{"code":0,"data":{"chat_mode":"group","at_all_permission":"all_members"}}`,
		`{"code":0,"data":{"chat_mode":"group","at_all_permission":"only_owner","bot_manager_id_list":["cli_other"]}}`,
		`{"code":0,"data":{"chat_mode":"topic","at_all_permission":"only_owner","bot_manager_id_list":["cli_bot"]}}`,
		`{"code":0,"data":{"chat_mode":"group"}}`)
	for _, want := range []bool{true, false, true, false} {
		if ok, err := c.CanMentionAll(context.Background(), "oc_chat"); ok != want || err != nil {
			t.Fatalf("want %t got %t, %v", want, ok, err)
		}
	}
}

func TestBotOpenIDCache(t *testing.T) {
	c, calls := identityClient(t, "/open-apis/bot/v3/info", `{"code":0,"bot":{}}`, `{"code":0,"bot":{"open_id":"ou_bot"}}`)
	if id, err := c.BotOpenID(context.Background()); id != "" || err == nil {
		t.Fatal("missing bot ID accepted")
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if id, err := c.BotOpenID(context.Background()); id != "ou_bot" || err != nil {
				t.Errorf("got %q, %v", id, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatalf("calls: %d", calls.Load())
	}
}
