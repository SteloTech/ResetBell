package sub2api

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// WindowKind 归一化的窗口类型。
type WindowKind string

const (
	Window5h      WindowKind = "5h"
	WindowWeekly  WindowKind = "weekly"  // 7d
	WindowMonthly WindowKind = "monthly" // 计费周期
)

// Window 归一化的用量窗口。
type Window struct {
	Kind        WindowKind `json:"kind"`
	UsedPercent float64    `json:"used_percent"`
	ResetsAt    time.Time  `json:"resets_at"`
	// 派生：窗口时长（用于计算时间进度）
	Duration time.Duration `json:"duration"`
	// 窗口实测成本（USD）与 token 数（Sub2API 本地统计，未统计时为 0）
	Cost   float64 `json:"cost,omitempty"`
	Tokens int64   `json:"tokens,omitempty"`
	// 显式额度配额（grok：请求/token 限额；codex/kimi 无此数据）
	Quota *Quota `json:"quota,omitempty"`
}

// Quota 显式额度配额（如 grok 的请求数/token 限额）。
type Quota struct {
	Limit     float64 `json:"limit"`
	Remaining float64 `json:"remaining"`
	Unit      string  `json:"unit"` // 次 | tok
}

// RemainingPercent 剩余百分比（100 - used，clamp 到 0-100）。
func (w *Window) RemainingPercent() float64 {
	r := 100 - w.UsedPercent
	if r < 0 {
		return 0
	}
	if r > 100 {
		return 100
	}
	return r
}

// TimeProgress 窗口时间进度（0-100）。无法计算时返回 -1。
func (w *Window) TimeProgress(now time.Time) float64 {
	if w.Duration <= 0 || w.ResetsAt.IsZero() {
		return -1
	}
	end := w.ResetsAt
	start := end.Add(-w.Duration)
	if !now.After(start) {
		return 0
	}
	p := now.Sub(start).Seconds() / w.Duration.Seconds() * 100
	if p > 100 {
		p = 100
	}
	return p
}

// TimeRemaining 距离重置的剩余时长。
func (w *Window) TimeRemaining(now time.Time) time.Duration {
	if w.ResetsAt.IsZero() {
		return 0
	}
	d := w.ResetsAt.Sub(now)
	if d < 0 {
		return 0
	}
	return d
}

// ResetCredit banked reset 余额（codex 专属）。
type ResetCredit struct {
	AvailableCount int        `json:"available_count"`
	NearestExpiry  *time.Time `json:"nearest_expiry,omitempty"`
}

// Account 归一化后的账号。
type Account struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	Status     string `json:"status"`
	Schedulable bool  `json:"schedulable"`
	ErrorMessage string `json:"error_message,omitempty"`

	RateLimited    bool        `json:"rate_limited"`
	RateLimitReset *time.Time  `json:"rate_limit_reset,omitempty"`
	ExpiresAt      *time.Time  `json:"expires_at,omitempty"` // token 过期
	LastUsedAt     *time.Time  `json:"last_used_at,omitempty"`

	Windows []*Window `json:"windows,omitempty"`

	// codex 衍生：本 5h 窗口占 7d 预算的比例分母（如 400 表示 7d=4×5h）
	PrimaryOverSecondary *float64 `json:"primary_over_secondary,omitempty"`
	// codex 衍生：banked reset credits
	ResetCredits *ResetCredit `json:"reset_credits,omitempty"`

	// 快照时间（数据新鲜度）
	SnapshotAt time.Time `json:"snapshot_at"`
}

// Window 按 kind 查找窗口。
func (a *Account) Window(kind WindowKind) *Window {
	for _, w := range a.Windows {
		if w.Kind == kind {
			return w
		}
	}
	return nil
}

// IsCNProvider 是否 CN 供应商（走 cn-providers 探测端点）。
func (a *Account) IsCNProvider() bool {
	switch a.Platform {
	case "kimi", "glm", "qwen", "deepseek", "zhipu", "moonshot", "minimax", "doubao":
		return true
	}
	return false
}

// NormalizeAccount 把 RawAccount 的平台快照归一化为通用窗口模型。
// 未识别的平台返回的 Account 只有基础字段（无窗口）。
func NormalizeAccount(raw *RawAccount) *Account {
	acc := &Account{
		ID:          raw.ID,
		Name:        raw.Name,
		Platform:    raw.Platform,
		Status:      raw.Status,
		Schedulable: raw.Schedulable,
		ErrorMessage: raw.ErrorMessage,
		RateLimitReset: raw.RateLimitResetAt,
		ExpiresAt:   raw.ExpiresAt,
		LastUsedAt:  raw.LastUsedAt,
	}
	acc.RateLimited = raw.RateLimitedAt != nil || (raw.RateLimitResetAt != nil && raw.RateLimitResetAt.After(time.Now()))

	switch raw.Platform {
	case "openai":
		normalizeCodex(acc, raw.Extra)
	case "kimi":
		normalizeKimi(acc, raw.Extra)
	case "grok":
		normalizeGrok(acc, raw.Extra)
	default:
		// claude/gemini 等：暂无快照字段映射，跳过窗口归一化
	}
	return acc
}

// ---- openai / codex ----

func normalizeCodex(acc *Account, extra map[string]any) {
	updatedAt := parseExtraTime(extra, "codex_usage_updated_at")
	acc.SnapshotAt = updatedAt

	// 7d 主窗口（primary 与 7d 字段互为别名）
	p7v, p7ok := resolveExtraNumber(extra, "codex_primary_used_percent", "codex_7d_used_percent")
	r7 := resolveExtraTime(extra, "codex_primary_reset_at", "codex_7d_reset_at")
	if r7.IsZero() {
		// 兜底：reset_after_seconds + updated_at
		if secs, ok := resolveExtraNumber(extra, "codex_primary_reset_after_seconds", "codex_7d_reset_after_seconds"); ok && !updatedAt.IsZero() {
			r7 = updatedAt.Add(time.Duration(secs) * time.Second)
		}
	}
	dur7 := resolveWindowMinutes(extra, []string{"codex_primary_window_minutes", "codex_7d_window_minutes"}, 7*24*60)
	if p7ok {
		acc.Windows = append(acc.Windows, &Window{
			Kind: WindowWeekly, UsedPercent: p7v, ResetsAt: r7, Duration: dur7,
		})
	}

	// 5h 副窗口（secondary 与 5h 字段互为别名）
	p5v, p5ok := resolveExtraNumber(extra, "codex_secondary_used_percent", "codex_5h_used_percent")
	r5 := resolveExtraTime(extra, "codex_secondary_reset_at", "codex_5h_reset_at")
	if r5.IsZero() {
		if secs, ok := resolveExtraNumber(extra, "codex_secondary_reset_after_seconds", "codex_5h_reset_after_seconds"); ok && !updatedAt.IsZero() {
			r5 = updatedAt.Add(time.Duration(secs) * time.Second)
		}
	}
	dur5 := resolveWindowMinutes(extra, []string{"codex_secondary_window_minutes", "codex_5h_window_minutes"}, 5*60)
	if p5ok {
		acc.Windows = append(acc.Windows, &Window{
			Kind: Window5h, UsedPercent: p5v, ResetsAt: r5, Duration: dur5,
		})
	}

	// 7d / 5h 比值
	if v, ok := resolveExtraNumber(extra, "codex_primary_over_secondary_percent"); ok && v > 0 {
		acc.PrimaryOverSecondary = &v
	}

	// banked reset credits
	if snap, ok := extra["codex_reset_credit_snapshot"].(map[string]any); ok {
		rc := &ResetCredit{}
		if n, ok := toFloat(snap["available_count"]); ok {
			rc.AvailableCount = int(n)
		}
		if credits, ok := snap["credits"].([]any); ok {
			var nearest *time.Time
			for _, c := range credits {
				cm, ok := c.(map[string]any)
				if !ok {
					continue
				}
				if exp := parseAnyTime(cm["expires_at"]); !exp.IsZero() {
					if nearest == nil || exp.Before(*nearest) {
						t := exp
						nearest = &t
					}
				}
			}
			rc.NearestExpiry = nearest
		}
		if rc.AvailableCount > 0 {
			acc.ResetCredits = rc
		}
	}
}

// SecondaryShareOfPrimary 本 5h 窗口已消耗的量占 7d 预算的百分比。
// 例：5h 用了 50%，7d/5h 比值 400（即 400%）→ 本窗口吃掉周预算 12.5%。
// 无法计算时返回 -1。
func (a *Account) SecondaryShareOfPrimary() float64 {
	w5 := a.Window(Window5h)
	w7 := a.Window(WindowWeekly)
	if w5 == nil || w7 == nil || a.PrimaryOverSecondary == nil || *a.PrimaryOverSecondary <= 0 {
		return -1
	}
	// PrimaryOverSecondary 以百分数存储（400 = 4 倍），换算成倍数再除
	return w5.UsedPercent / (*a.PrimaryOverSecondary / 100)
}

// ---- kimi ----

func normalizeKimi(acc *Account, extra map[string]any) {
	acc.SnapshotAt = parseExtraTime(extra, "kimi_usage_updated_at")

	if v, ok := resolveExtraNumber(extra, "kimi_5h_used_percent"); ok {
		r := parseExtraTime(extra, "kimi_5h_reset_at")
		acc.Windows = append(acc.Windows, &Window{
			Kind: Window5h, UsedPercent: v, ResetsAt: r, Duration: 5 * time.Hour,
		})
	}
	if v, ok := resolveExtraNumber(extra, "kimi_weekly_used_percent"); ok {
		r := parseExtraTime(extra, "kimi_weekly_reset_at")
		acc.Windows = append(acc.Windows, &Window{
			Kind: WindowWeekly, UsedPercent: v, ResetsAt: r, Duration: 7 * 24 * time.Hour,
		})
	}
}

// ---- grok ----

func normalizeGrok(acc *Account, extra map[string]any) {
	// 周期用量（billing snapshot）
	if snap, ok := extra["grok_billing_snapshot"].(map[string]any); ok {
		used := parseAnyFloat(snap["usage_percent"])
		var periodType string
		if s, ok := snap["period_type"].(string); ok {
			periodType = s
		}
		var start, end time.Time
		if t := parseAnyTime(snap["period_start"]); !t.IsZero() {
			start = t
		}
		if t := parseAnyTime(snap["period_end"]); !t.IsZero() {
			end = t
		}
		if fetched := parseAnyTime(snap["fetched_at"]); !fetched.IsZero() {
			acc.SnapshotAt = fetched
		}
		if used >= 0 {
			var dur time.Duration
			if !start.IsZero() && !end.IsZero() && end.After(start) {
				dur = end.Sub(start)
			} else if periodType == "weekly" {
				dur = 7 * 24 * time.Hour
			}
			acc.Windows = append(acc.Windows, &Window{
				Kind: WindowWeekly, UsedPercent: used, ResetsAt: end, Duration: dur,
			})
		}
	}

	// 限流头快照（requests/tokens 剩余）→ 作为 5h 短窗口的近似参考
	if snap, ok := extra["grok_usage_snapshot"].(map[string]any); ok {
		if reqs, ok := snap["requests"].(map[string]any); ok {
			limit := parseAnyFloat(reqs["limit"])
			remaining := parseAnyFloat(reqs["remaining"])
			if limit > 0 {
				used := (limit - remaining) / limit * 100
				if used < 0 {
					used = 0
				}
				var at time.Time
				if t := parseAnyTime(snap["updated_at"]); !t.IsZero() {
					at = t
				}
				if acc.SnapshotAt.IsZero() {
					acc.SnapshotAt = at
				}
				acc.Windows = append(acc.Windows, &Window{
					// grok 的 CLI 限流窗口较短，近似按 5h 短窗口归类
					Kind: Window5h, UsedPercent: used, Duration: 5 * time.Hour,
					// 头部没有重置时间：近似取观测时间 + 5h
					ResetsAt: at.Add(5 * time.Hour),
				})
			}
		}
	}
}

// MergeBatchUsage 合并批量用量结果（被动快照）：填充/更新窗口用量、成本与显式额度。
// 应在主动探测之前调用——探测会用更新鲜的 util/reset 覆盖本数据。
func (a *Account) MergeBatchUsage(u *BatchUsage) {
	if u == nil {
		return
	}
	if !u.UpdatedAt.IsZero() {
		a.SnapshotAt = u.UpdatedAt
	}
	a.mergeWindow(u.SevenDay, WindowWeekly, 7*24*time.Hour)
	a.mergeWindow(u.FiveHour, Window5h, 5*time.Hour)

	// grok 显式额度挂到周窗口（请求配额优先，缺失时用 token 配额）
	if wk := a.Window(WindowWeekly); wk != nil && wk.Quota == nil {
		if q := grokQuota(u.GrokRequestQuota, "次"); q != nil {
			wk.Quota = q
		} else if q := grokQuota(u.GrokTokenQuota, "tok"); q != nil {
			wk.Quota = q
		}
	}
}

// mergeWindow 把原始窗口数据合并进账号（不存在则创建）。
func (a *Account) mergeWindow(raw *UsageWindowRaw, kind WindowKind, dur time.Duration) {
	if raw == nil {
		return
	}
	// 全空快照（未使用且无统计）不覆盖已有数据
	if raw.Utilization == 0 && raw.ResetsAt.IsZero() && raw.WindowStats.Cost == 0 && raw.WindowStats.Tokens == 0 {
		return
	}
	w := a.Window(kind)
	if w == nil {
		w = &Window{Kind: kind, Duration: dur}
		a.Windows = append(a.Windows, w)
	}
	w.UsedPercent = raw.Utilization
	if !raw.ResetsAt.IsZero() {
		w.ResetsAt = raw.ResetsAt
	}
	w.Cost = raw.WindowStats.Cost
	w.Tokens = int64(raw.WindowStats.Tokens)
}

// grokQuota 转换 grok 显式额度（无效返回 nil）。
func grokQuota(q *GrokQuota, unit string) *Quota {
	if q == nil || q.Limit == nil || q.Remaining == nil || *q.Limit <= 0 {
		return nil
	}
	return &Quota{Limit: *q.Limit, Remaining: *q.Remaining, Unit: unit}
}

// MergeQuotaTiers 把 CN quota 探测结果合并进账号窗口（探测值优先）。
func (a *Account) MergeQuotaTiers(tiers []QuotaTier, fetchedAt time.Time) {
	if !fetchedAt.IsZero() {
		a.SnapshotAt = fetchedAt
	}
	for _, tier := range tiers {
		kind := Window5h
		switch strings.ToLower(tier.Window) {
		case "weekly", "7d":
			kind = WindowWeekly
		case "monthly":
			kind = WindowMonthly
		}
		// 替换或追加
		replaced := false
		for _, w := range a.Windows {
			if w.Kind == kind {
				w.UsedPercent = tier.UsedPercent
				if !tier.ResetAt.IsZero() {
					w.ResetsAt = tier.ResetAt
				}
				replaced = true
				break
			}
		}
		if !replaced {
			dur := 5 * time.Hour
			if kind == WindowWeekly {
				dur = 7 * 24 * time.Hour
			} else if kind == WindowMonthly {
				dur = 30 * 24 * time.Hour
			}
			a.Windows = append(a.Windows, &Window{
				Kind: kind, UsedPercent: tier.UsedPercent, ResetsAt: tier.ResetAt, Duration: dur,
			})
		}
	}
}

// ---- extra 解析工具 ----

func resolveExtraNumber(extra map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		if v, ok := extra[k]; ok {
			if f, ok := toFloat(v); ok {
				return f, true
			}
		}
	}
	return 0, false
}

func resolveExtraTime(extra map[string]any, keys ...string) time.Time {
	for _, k := range keys {
		if v, ok := extra[k]; ok {
			if t := parseAnyTime(v); !t.IsZero() {
				return t
			}
		}
	}
	return time.Time{}
}

func resolveWindowMinutes(extra map[string]any, keys []string, fallback int) time.Duration {
	for _, k := range keys {
		if v, ok := extra[k]; ok {
			if f, ok := toFloat(v); ok && f > 0 {
				return time.Duration(f) * time.Minute
			}
		}
	}
	return time.Duration(fallback) * time.Minute
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

func parseAnyTime(v any) time.Time {
	s, ok := v.(string)
	if !ok || s == "" {
		return time.Time{}
	}
	// unix 秒
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(n, 0)
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999+00:00", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func parseExtraTime(extra map[string]any, key string) time.Time {
	if v, ok := extra[key]; ok {
		return parseAnyTime(v)
	}
	return time.Time{}
}

func parseAnyFloat(v any) float64 {
	f, _ := toFloat(v)
	return f
}
