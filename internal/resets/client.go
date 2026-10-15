// Package resets 封装 codex-resets.com 公开 API 的轮询与变化检测。
// API 文档: https://codex-resets.com/api/docs
// 使用要求：展示数据时需署名 codex-resets.com。
package resets

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Client codex-resets API 客户端（带 ETag 条件请求）。
type Client struct {
	baseURL string
	http    *http.Client
	etag    string
}

// NewClient 创建客户端。
func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: baseURL,
		http:    &http.Client{Timeout: 15 * time.Second},
	}
}

// Status GET /api/v1/status 的响应。
type Status struct {
	Data struct {
		LatestReset    *Reset    `json:"latest_reset"`
		ScheduledReset *Scheduled `json:"scheduled_reset"`
		ActiveWatch    *Watch    `json:"active_watch"`
		Stats          Stats     `json:"stats"`
	} `json:"data"`
	Meta struct {
		APIVersion  string    `json:"api_version"`
		GeneratedAt time.Time `json:"generated_at"`
	} `json:"meta"`
}

// Reset 已执行的重置。
type Reset struct {
	ID          string    `json:"id"`
	ResetType   string    `json:"reset_type"` // regular | banked
	AnnouncedAt time.Time `json:"announced_at"`
	Text        string    `json:"text"`
	Source      Source    `json:"source"`
}

// Scheduled 已预告未执行的重置。
type Scheduled struct {
	ID           string    `json:"id"`
	Status       string    `json:"status"` // scheduled
	ResetType    string    `json:"reset_type"`
	AnnouncedAt  time.Time `json:"announced_at"`
	ScheduledFor time.Time `json:"scheduled_for"`
	Text         string    `json:"text"`
	Source       Source    `json:"source"`
}

// Watch 活跃的重置观察（AI 预测，非官方承诺）。
type Watch struct {
	Level              string    `json:"level"` // elevated | strong
	ResetChancePercent *int      `json:"reset_chance_percent"`
	ForecastWindow     string    `json:"forecast_window"`
	ObservedAt         time.Time `json:"observed_at"`
	ExpiresAt          time.Time `json:"expires_at"`
	Text               string    `json:"text"`
	Source             Source    `json:"source"`
}

// Stats 聚合统计。
type Stats struct {
	Total           int        `json:"total"`
	LastResetAt     *time.Time `json:"last_reset_at"`
	DaysSinceLast   *float64   `json:"days_since_last"`
	AvgIntervalDays *float64   `json:"avg_interval_days"`
}

// Source 数据来源。
type Source struct {
	Type   string `json:"type"` // x_post | observed
	Author string `json:"author,omitempty"`
	URL    string `json:"url,omitempty"`
}

// ErrNotModified 资源未变化（304）。
var ErrNotModified = fmt.Errorf("status not modified")

// ErrRateLimited 触发限流，调用方应等待 RetryAfter。
type ErrRateLimited struct {
	RetryAfter time.Duration
}

func (e *ErrRateLimited) Error() string {
	return fmt.Sprintf("rate limited, retry after %s", e.RetryAfter)
}

// GetStatus 拉取当前重置状态。使用 ETag 条件请求，未变化时返回 ErrNotModified。
func (c *Client) GetStatus(ctx context.Context) (*Status, error) {
	url := c.baseURL + "/api/v1/status"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "TiboCheck/0.1 (reset monitor)")
	if c.etag != "" {
		req.Header.Set("If-None-Match", c.etag)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get status: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotModified:
		return nil, ErrNotModified
	case resp.StatusCode == http.StatusTooManyRequests:
		retryAfter := time.Duration(0)
		if v := resp.Header.Get("Retry-After"); v != "" {
			var secs int
			if _, err := fmt.Sscanf(v, "%d", &secs); err == nil {
				retryAfter = time.Duration(secs) * time.Second
			}
		}
		return nil, &ErrRateLimited{RetryAfter: retryAfter}
	case resp.StatusCode == http.StatusServiceUnavailable:
		return nil, fmt.Errorf("get status: 503 data temporarily unavailable")
	case resp.StatusCode != http.StatusOK:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("get status: http %d: %s", resp.StatusCode, string(body))
	}

	if etag := resp.Header.Get("ETag"); etag != "" {
		c.etag = etag
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var status Status
	if err := json.Unmarshal(body, &status); err != nil {
		return nil, fmt.Errorf("decode status: %w", err)
	}
	return &status, nil
}
