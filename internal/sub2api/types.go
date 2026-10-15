// Package sub2api 封装 Sub2API admin API：账号列表轮询、主动探测、用量归一化。
package sub2api

import (
	"encoding/json"
	"fmt"
	"time"
)

// ---- /api/v1/admin/accounts 响应 ----

// AccountsResponse 账号列表响应。
type AccountsResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Items []RawAccount `json:"items"`
		Total int          `json:"total"`
	} `json:"data"`
}

// RawAccount admin accounts 接口返回的原始账号。
type RawAccount struct {
	ID                    int64           `json:"id"`
	Name                  string          `json:"name"`
	Notes                 *string         `json:"notes"`
	Platform              string          `json:"platform"` // openai | grok | kimi | claude | ...
	Type                  string          `json:"type"`    // oauth | apikey
	Status                string          `json:"status"`  // active | paused | error ...
	ErrorMessage          string          `json:"error_message"`
	LastUsedAt            *time.Time      `json:"last_used_at"`
	ExpiresAt             *time.Time      `json:"expires_at"` // 账号/token 过期时间
	Schedulable           bool            `json:"schedulable"`
	RateLimitedAt         *time.Time      `json:"rate_limited_at"`
	RateLimitResetAt      *time.Time      `json:"rate_limit_reset_at"`
	OverloadUntil         *time.Time      `json:"overload_until"`
	TempUnschedulableUntil *time.Time     `json:"temp_unschedulable_until"`
	CreatedAt             time.Time       `json:"created_at"`
	UpdatedAt             time.Time       `json:"updated_at"`
	CurrentConcurrency    int             `json:"current_concurrency"`
	Extra                 map[string]any  `json:"extra"`
}

// ---- /api/v1/admin/cn-providers/accounts/:id/quota 响应 ----

// QuotaResponse CN 供应商额度探测响应。
type QuotaResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Reason  string `json:"reason,omitempty"`
	Data    struct {
		Provider        string `json:"provider"`
		Source          string `json:"source"`
		Success         bool   `json:"success"`
		CredentialValid bool   `json:"credential_valid"`
		Tiers           []QuotaTier `json:"tiers"`
		StatusCode      int    `json:"status_code"`
	} `json:"data"`
}

// QuotaTier 单个窗口的额度。
type QuotaTier struct {
	Window      string    `json:"window"` // "5h" | "weekly" | ...
	UsedPercent float64   `json:"used_percent"`
	ResetAt     time.Time `json:"reset_at"`
}

// ---- /api/v1/admin/accounts/:id/usage?source=active 响应 ----

// UsageResponse 主动用量探测响应（openai/codex）。
type UsageResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		UpdatedAt time.Time      `json:"updated_at"`
		FiveHour  UsageWindowRaw `json:"five_hour"`
		SevenDay  UsageWindowRaw `json:"seven_day"`
	} `json:"data"`
}

// UsageWindowRaw usage 探测的单窗口数据。
type UsageWindowRaw struct {
	Utilization      float64   `json:"utilization"` // 0-100
	ResetsAt         time.Time `json:"resets_at"`
	RemainingSeconds int       `json:"remaining_seconds"`
	WindowStats      struct {
		Requests     int     `json:"requests"`
		Tokens       int     `json:"tokens"`
		Cost         float64 `json:"cost"`
		StandardCost float64 `json:"standard_cost"`
		UserCost     float64 `json:"user_cost"`
	} `json:"window_stats"`
}

// ---- /api/v1/admin/accounts/usage/batch 响应 ----

// BatchUsageResponse 批量用量响应（一次请求覆盖全账号）。
type BatchUsageResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Errors map[string]any  `json:"errors"`
		Usage  map[string]BatchUsage `json:"usage"`
	} `json:"data"`
}

// BatchUsage 单账号的批量用量（被动快照 + 成本统计 + grok 显式额度）。
type BatchUsage struct {
	Source             string          `json:"source"`
	UpdatedAt          time.Time       `json:"updated_at"`
	FiveHour           *UsageWindowRaw `json:"five_hour"`
	SevenDay           *UsageWindowRaw `json:"seven_day"`
	GrokRequestQuota   *GrokQuota      `json:"grok_request_quota"`
	GrokTokenQuota     *GrokQuota      `json:"grok_token_quota"`
	GrokFreeTokenLimit *float64        `json:"grok_free_token_limit"`
}

// GrokQuota grok 显式额度（limit/remaining 可能为 null）。
type GrokQuota struct {
	Limit     *float64 `json:"limit"`
	Remaining *float64 `json:"remaining"`
}

// APIError Sub2API 业务错误。
type APIError struct {
	Code    int
	Message string
	Reason  string
	Body    string
}

func (e *APIError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("sub2api api error: code=%d msg=%s reason=%s", e.Code, e.Message, e.Reason)
	}
	return fmt.Sprintf("sub2api api error: code=%d msg=%s", e.Code, e.Message)
}

// decodeEnvelope 解析统一响应外壳，业务错误返回 *APIError。
func decodeEnvelope(body []byte) error {
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil // 非业务错误格式，交给调用方按 HTTP 状态处理
	}
	if env.Code != 0 {
		return &APIError{Code: env.Code, Message: env.Message, Reason: env.Reason}
	}
	return nil
}
