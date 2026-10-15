package sub2api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client Sub2API admin API 客户端。
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// NewClient 创建客户端。token 为 admin Bearer JWT。
func NewClient(baseURL, token string) *Client {
	return &Client{
		baseURL: baseURL,
		token:   token,
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

// ErrUnauthorized token 失效（401 或业务码指示），调用方应告警提醒用户换 token。
var ErrUnauthorized = fmt.Errorf("sub2api: unauthorized (admin token 失效或过期)")

// ListAccounts 拉取全部账号（自动翻页）。
func (c *Client) ListAccounts(ctx context.Context) ([]RawAccount, error) {
	var all []RawAccount
	page := 1
	for {
		q := url.Values{}
		q.Set("page", fmt.Sprint(page))
		q.Set("page_size", "50")
		q.Set("lite", "1")
		q.Set("include_scheduler_score", "0")
		q.Set("sort_by", "name")
		q.Set("sort_order", "asc")
		q.Set("timezone", "Asia/Shanghai")

		var resp AccountsResponse
		if err := c.getJSON(ctx, "/api/v1/admin/accounts?"+q.Encode(), &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Data.Items...)
		if len(resp.Data.Items) < 50 {
			break
		}
		page++
		if page > 50 { // 防御性上限
			break
		}
	}
	return all, nil
}

// ProbeCNQuota CN 供应商账号额度探测（kimi 等）。
// 非 CN 供应商账号会返回 *APIError（reason=CN_QUOTA_INVALID_PLATFORM）。
func (c *Client) ProbeCNQuota(ctx context.Context, accountID int64) (*QuotaResponse, error) {
	var resp QuotaResponse
	path := fmt.Sprintf("/api/v1/admin/cn-providers/accounts/%d/quota?timezone=Asia%%2FShanghai", accountID)
	if err := c.getJSON(ctx, path, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ProbeUsage 通用主动用量探测（openai/codex 等）。
func (c *Client) ProbeUsage(ctx context.Context, accountID int64) (*UsageResponse, error) {
	var resp UsageResponse
	path := fmt.Sprintf("/api/v1/admin/accounts/%d/usage?source=active&force=true&timezone=Asia%%2FShanghai", accountID)
	if err := c.getJSON(ctx, path, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// getJSON 发起 GET 并解码 JSON。
func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	c.setHeaders(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", path, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read body %s: %w", path, err)
	}

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%s: forbidden (403)", path)
	case resp.StatusCode >= 400:
		return fmt.Errorf("%s: http %d: %s", path, resp.StatusCode, truncate(string(body), 300))
	}

	if err := decodeEnvelope(body); err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

func (c *Client) setHeaders(req *http.Request) {
	// 新版 admin API key（admin- 前缀）走 x-api-key 头；旧版 JWT 仍走 Bearer。
	if strings.HasPrefix(c.token, "admin-") {
		req.Header.Set("x-api-key", c.token)
	} else {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("X-Admin-UI-Request", "1")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "TiboCheck/0.2 (subscription monitor)")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
