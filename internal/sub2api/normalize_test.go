package sub2api

import (
	"testing"
	"time"
)

func TestNormalizeCodex(t *testing.T) {
	raw := &RawAccount{
		ID: 1, Name: "Myself", Platform: "openai", Status: "active", Schedulable: true,
		Extra: map[string]any{
			"codex_primary_used_percent":          42.5,
			"codex_primary_reset_at":              "2026-10-22T14:22:20+08:00",
			"codex_primary_window_minutes":        float64(10080),
			"codex_secondary_used_percent":        30,
			"codex_secondary_reset_at":            "2026-10-15T19:00:00+08:00",
			"codex_secondary_window_minutes":      float64(300),
			"codex_primary_over_secondary_percent": 400,
			"codex_usage_updated_at":              "2026-10-15T14:34:05+08:00",
		},
	}
	acc := NormalizeAccount(raw)

	if len(acc.Windows) != 2 {
		t.Fatalf("want 2 windows, got %d", len(acc.Windows))
	}
	w7 := acc.Window(WindowWeekly)
	w5 := acc.Window(Window5h)
	if w7 == nil || w5 == nil {
		t.Fatalf("missing windows: %+v", acc.Windows)
	}
	if w7.UsedPercent != 42.5 {
		t.Errorf("7d used = %v, want 42.5", w7.UsedPercent)
	}
	if w5.UsedPercent != 30 {
		t.Errorf("5h used = %v, want 30", w5.UsedPercent)
	}
	if w7.Duration != 7*24*time.Hour {
		t.Errorf("7d duration = %v", w7.Duration)
	}

	// 5h 占 7d 比例：30 / 400% = 7.5%
	if got := acc.SecondaryShareOfPrimary(); got != 7.5 {
		t.Errorf("share = %v, want 7.5", got)
	}
}

func TestNormalizeCodexResetAfterSeconds(t *testing.T) {
	// 只有 reset_after_seconds + updated_at 的兜底路径
	raw := &RawAccount{
		ID: 2, Name: "x", Platform: "openai", Status: "active",
		Extra: map[string]any{
			"codex_primary_used_percent":           10,
			"codex_primary_reset_after_seconds":    float64(604095),
			"codex_primary_window_minutes":         float64(10080),
			"codex_secondary_used_percent":         0,
			"codex_secondary_reset_after_seconds":  float64(0),
			"codex_usage_updated_at":               "2026-10-15T06:34:05Z",
		},
	}
	acc := NormalizeAccount(raw)
	w7 := acc.Window(WindowWeekly)
	if w7 == nil {
		t.Fatal("missing 7d window")
	}
	// resets_at = updated_at + 604095s
	want := time.Date(2026, 10, 15, 6, 34, 5, 0, time.UTC).Add(604095 * time.Second)
	if !w7.ResetsAt.Equal(want) {
		t.Errorf("resets_at = %v, want %v", w7.ResetsAt, want)
	}
}

func TestNormalizeKimi(t *testing.T) {
	raw := &RawAccount{
		ID: 3, Name: "Kimi", Platform: "kimi", Status: "active",
		Extra: map[string]any{
			"kimi_5h_used_percent":    0,
			"kimi_5h_reset_at":        "2026-10-15T11:33:32Z",
			"kimi_weekly_used_percent": 33,
			"kimi_weekly_reset_at":     "2026-10-19T14:33:32Z",
			"kimi_usage_updated_at":   "2026-10-15T07:52:03Z",
		},
	}
	acc := NormalizeAccount(raw)
	if len(acc.Windows) != 2 {
		t.Fatalf("want 2 windows, got %d", len(acc.Windows))
	}
	wk := acc.Window(WindowWeekly)
	if wk == nil || wk.UsedPercent != 33 {
		t.Fatalf("kimi weekly window wrong: %+v", wk)
	}
	if !acc.IsCNProvider() {
		t.Error("kimi should be CN provider")
	}
}

func TestNormalizeGrok(t *testing.T) {
	raw := &RawAccount{
		ID: 4, Name: "grok", Platform: "grok", Status: "active",
		Extra: map[string]any{
			"grok_billing_snapshot": map[string]any{
				"period_type": "weekly",
				"period_start": "2026-10-13T10:56:20.164+00:00",
				"period_end":   "2026-10-20T10:56:20.164+00:00",
				"usage_percent": 3,
				"fetched_at":   "2026-10-15T06:29:07Z",
			},
			"grok_usage_snapshot": map[string]any{
				"requests": map[string]any{"limit": 21, "remaining": 16},
				"updated_at": "2026-10-15T03:19:52Z",
			},
		},
	}
	acc := NormalizeAccount(raw)
	wk := acc.Window(WindowWeekly)
	if wk == nil || wk.UsedPercent != 3 {
		t.Fatalf("grok weekly wrong: %+v", wk)
	}
	// 限流头：(21-16)/21 = 23.8%
	w5 := acc.Window(Window5h)
	if w5 == nil {
		t.Fatal("grok 5h window missing")
	}
	if got := w5.UsedPercent; got < 23 || got > 24 {
		t.Errorf("grok ratelimit used = %v, want ~23.8", got)
	}
	if acc.IsCNProvider() {
		t.Error("grok should not be CN provider")
	}
}

func TestMergeQuotaTiers(t *testing.T) {
	acc := &Account{ID: 3, Platform: "kimi"}
	acc.Windows = []*Window{
		{Kind: Window5h, UsedPercent: 50, ResetsAt: time.Now().Add(1 * time.Hour), Duration: 5 * time.Hour},
		{Kind: WindowWeekly, UsedPercent: 10, ResetsAt: time.Now().Add(48 * time.Hour), Duration: 7 * 24 * time.Hour},
	}
	acc.MergeQuotaTiers([]QuotaTier{
		{Window: "5h", UsedPercent: 12, ResetAt: time.Now().Add(2 * time.Hour)},
		{Window: "weekly", UsedPercent: 36, ResetAt: time.Now().Add(72 * time.Hour)},
	}, time.Now())

	w5 := acc.Window(Window5h)
	if w5.UsedPercent != 12 {
		t.Errorf("5h used = %v, want 12 (probe 应覆盖)", w5.UsedPercent)
	}
	wk := acc.Window(WindowWeekly)
	if wk.UsedPercent != 36 {
		t.Errorf("weekly used = %v, want 36", wk.UsedPercent)
	}
	if len(acc.Windows) != 2 {
		t.Errorf("windows = %d, want 2（应替换而非追加）", len(acc.Windows))
	}
}

func TestWindowTimeProgress(t *testing.T) {
	now := time.Now()
	// 10h 窗口已过 5h → 50%
	w := &Window{Kind: Window5h, Duration: 10 * time.Hour, ResetsAt: now.Add(5 * time.Hour)}
	if got := w.TimeProgress(now); got < 49.9 || got > 50.1 {
		t.Errorf("time progress = %v, want 50", got)
	}
	// 窗口已结束 → 100%
	w2 := &Window{Kind: Window5h, Duration: 5 * time.Hour, ResetsAt: now.Add(-1 * time.Hour)}
	if got := w2.TimeProgress(now); got != 100 {
		t.Errorf("ended window progress = %v, want 100", got)
	}
	// 无时长 → -1
	w3 := &Window{Kind: Window5h, ResetsAt: now}
	if got := w3.TimeProgress(now); got != -1 {
		t.Errorf("no-duration progress = %v, want -1", got)
	}
}

func TestUnknownPlatform(t *testing.T) {
	raw := &RawAccount{ID: 9, Name: "claude-x", Platform: "claude", Status: "active"}
	acc := NormalizeAccount(raw)
	if len(acc.Windows) != 0 {
		t.Errorf("unknown platform should have 0 windows, got %d", len(acc.Windows))
	}
}

func TestExtraParsing(t *testing.T) {
	// json.Number 路径（json.Unmarshal 到 map 时数字默认是 float64，但探测合并等场景可能出现字符串）
	extra := map[string]any{"v": "42.5"}
	if f, ok := toFloat(extra["v"]); !ok || f != 42.5 {
		t.Errorf("toFloat(string) = %v %v", f, ok)
	}
	if ts := parseAnyTime("1792045980"); ts.Unix() != 1792045980 {
		t.Errorf("parseAnyTime(unix) = %v", ts)
	}
	if ts := parseAnyTime("2026-10-15T06:29:07Z"); ts.IsZero() {
		t.Error("parseAnyTime(RFC3339) failed")
	}
}
