package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	feishuOpenBase = "https://open.feishu.cn/open-apis"

	msgTypeInteractive = "interactive"
)

// Client 飞书自建应用客户端。
// M1 直接走 REST：tenant_access_token 自动刷新 + im/v1 消息发送。
type Client struct {
	appID     string
	appSecret string
	dryRun    bool
	http      *http.Client
	logger    *slog.Logger

	mu          sync.Mutex
	accessToken string
	tokenExpire time.Time
	chatID      string // 受 mu 保护，支持运行中绑定
	bound       bool   // 是否已绑定
}

// NewClient 创建客户端。dryRun=true 时只打印卡片 JSON 不发送。
func NewClient(appID, appSecret, chatID string, dryRun bool, logger *slog.Logger) *Client {
	return &Client{
		appID:     appID,
		appSecret: appSecret,
		chatID:    chatID,
		dryRun:    dryRun,
		http:      &http.Client{Timeout: 15 * time.Second},
		logger:    logger,
	}
}

// SendCard 向监控群发送一张卡片。
func (c *Client) SendCard(ctx context.Context, card *Card) error {
	content, err := card.JSON()
	if err != nil {
		return err
	}

	if c.dryRun {
		c.logger.Info("dry_run: 卡片未发送", "card", content)
		return nil
	}

	chatID := c.ChatID()
	if chatID == "" {
		// 尚未绑定监控群，静默跳过（绑定前的事件不补发）
		c.logger.Debug("chat_id 未绑定，跳过发送", "title", card.Header.Title.Content)
		return nil
	}

	token, err := c.getToken(ctx)
	if err != nil {
		return fmt.Errorf("get tenant_access_token: %w", err)
	}

	payload := map[string]any{
		"receive_id": chatID,
		"msg_type":   msgTypeInteractive,
		"content":    content,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal message: %w", err)
	}

	url := feishuOpenBase + "/im/v1/messages?receive_id_type=chat_id"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("send message: http %d: %s", resp.StatusCode, string(respBody))
	}

	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if envelope.Code != 0 {
		// token 失效时清空缓存重试一次
		if isTokenInvalid(envelope.Code) {
			c.invalidateToken()
			token, err := c.getToken(ctx)
			if err != nil {
				return fmt.Errorf("refresh token: %w", err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			return c.retrySend(ctx, req)
		}
		return fmt.Errorf("send message: code=%d msg=%s", envelope.Code, envelope.Msg)
	}

	c.logger.Debug("卡片已发送")
	return nil
}

func (c *Client) retrySend(ctx context.Context, req *http.Request) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if envelope.Code != 0 {
		return fmt.Errorf("send message: code=%d msg=%s", envelope.Code, envelope.Msg)
	}
	return nil
}

func isTokenInvalid(code int) bool {
	// 99991663: token 无效; 99991661: token 过期
	return code == 99991663 || code == 99991661 || code == 99991664
}

// invalidateToken 清空缓存的 token，强制下次重新获取。
func (c *Client) invalidateToken() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accessToken = ""
	c.tokenExpire = time.Time{}
}

// ChatID 读取当前绑定的监控群。
func (c *Client) ChatID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.chatID
}

// SetChatID 设置监控群（配置文件或存储加载时调用）。
func (c *Client) SetChatID(chatID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.chatID = chatID
	c.bound = chatID != ""
}

// BindChatIDOnce 绑定监控群（幂等）：仅首次生效，返回是否本次绑定成功。
func (c *Client) BindChatIDOnce(chatID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bound || chatID == "" {
		return false
	}
	c.chatID = chatID
	c.bound = true
	return true
}

// getToken 获取（或复用缓存的）tenant_access_token。
func (c *Client) getToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 提前 2 分钟过期，避免边界失败
	if c.accessToken != "" && time.Now().Before(c.tokenExpire.Add(-2*time.Minute)) {
		return c.accessToken, nil
	}

	payload, err := json.Marshal(map[string]string{
		"app_id":     c.appID,
		"app_secret": c.appSecret,
	})
	if err != nil {
		return "", err
	}

	url := feishuOpenBase + "/auth/v3/tenant_access_token/internal"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("request token: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("request token: http %d: %s", resp.StatusCode, string(respBody))
	}

	var tokenResp struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"` // 秒
	}
	if err := json.Unmarshal(respBody, &tokenResp); err != nil {
		return "", fmt.Errorf("decode token response: %w", err)
	}
	if tokenResp.Code != 0 {
		return "", fmt.Errorf("request token: code=%d msg=%s", tokenResp.Code, tokenResp.Msg)
	}

	c.accessToken = tokenResp.TenantAccessToken
	c.tokenExpire = time.Now().Add(time.Duration(tokenResp.Expire) * time.Second)
	c.logger.Debug("tenant_access_token 已刷新", "expire_at", c.tokenExpire.Format(time.RFC3339))
	return c.accessToken, nil
}
