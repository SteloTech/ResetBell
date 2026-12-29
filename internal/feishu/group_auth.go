package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// The bot's open ID belongs to this app. Group roles, on the other hand,
// can be revoked at any time and must not be cached across requests.
type botIdentityCache struct {
	mu     sync.Mutex
	openID string
}

type groupRoles struct {
	Mode        string   `json:"chat_mode"`
	Owner       string   `json:"owner_id"`
	OwnerType   string   `json:"owner_id_type"`
	Managers    []string `json:"user_manager_id_list"`
	BotManagers []string `json:"bot_manager_id_list"`
	AtAll       string   `json:"at_all_permission"`
}

type identityResponse struct {
	Code *int       `json:"code"`
	Data groupRoles `json:"data"`
	Bot  struct {
		OpenID string `json:"open_id"`
	} `json:"bot"`
}

func (c *Client) identityGET(ctx context.Context, path string) (identityResponse, error) {
	for attempt := 0; ; attempt++ {
		token, err := c.getToken(ctx)
		if err != nil {
			return identityResponse{}, fmt.Errorf("飞书身份认证失败: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, feishuOpenBase+path, nil)
		if err != nil {
			return identityResponse{}, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := c.http.Do(req)
		if err != nil {
			return identityResponse{}, err
		}
		var out identityResponse
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out)
		resp.Body.Close()
		if err == nil && out.Code != nil && isTokenInvalid(*out.Code) && attempt == 0 {
			c.invalidateToken()
			continue
		}
		if err != nil || out.Code == nil {
			return identityResponse{}, fmt.Errorf("飞书身份响应无效 (HTTP %d)", resp.StatusCode)
		}
		if resp.StatusCode != http.StatusOK || *out.Code != 0 {
			return identityResponse{}, fmt.Errorf("飞书身份查询失败 (HTTP %d, code=%d)", resp.StatusCode, *out.Code)
		}
		return out, nil
	}
}

func (c *Client) BotOpenID(ctx context.Context) (string, error) {
	cache := &c.botIdentity
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.openID != "" {
		return cache.openID, nil
	}
	out, err := c.identityGET(ctx, "/bot/v3/info")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(out.Bot.OpenID, "ou_") || len(out.Bot.OpenID) <= 3 {
		return "", fmt.Errorf("无效的机器人 open_id")
	}
	cache.openID = out.Bot.OpenID
	return cache.openID, nil
}

func (c *Client) groupRoles(ctx context.Context, chat string) (groupRoles, error) {
	if !strings.HasPrefix(chat, "oc_") || len(chat) <= 3 {
		return groupRoles{}, fmt.Errorf("无效的群 ID")
	}
	out, err := c.identityGET(ctx, "/im/v1/chats/"+url.PathEscape(chat)+"?user_id_type=open_id")
	if err != nil {
		return groupRoles{}, err
	}
	if out.Data.Mode != "group" && out.Data.Mode != "topic" {
		return groupRoles{}, fmt.Errorf("无法确认群类型")
	}
	return out.Data, nil
}

func (c *Client) GroupAdmin(ctx context.Context, chat, actor string) (bool, error) {
	if !strings.HasPrefix(actor, "ou_") || len(actor) <= 3 {
		return false, fmt.Errorf("无效的操作者 open_id")
	}
	g, err := c.groupRoles(ctx, chat)
	if err != nil {
		return false, err
	}
	if g.OwnerType != "" && g.OwnerType != "open_id" {
		return false, fmt.Errorf("群角色 ID 类型不匹配")
	}
	return g.Owner == actor || slices.Contains(g.Managers, actor), nil
}

// CanMentionAll checks the sending bot's own permission, not the human
// administrator's. Feishu returns bot manager identities as app IDs.
func (c *Client) CanMentionAll(ctx context.Context, chat string) (bool, error) {
	g, err := c.groupRoles(ctx, chat)
	if err != nil {
		return false, err
	}
	return g.AtAll == "all_members" || (g.AtAll == "only_owner" && c.appID != "" && slices.Contains(g.BotManagers, c.appID)), nil
}
