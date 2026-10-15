package sub2api

import (
	"math"
	"testing"
	"time"
)

// wk 构造一个周窗口。
func wk(util, cost float64) *Window {
	return &Window{Kind: WindowWeekly, UsedPercent: util, Cost: cost, Duration: 7 * 24 * time.Hour}
}

func accWith(id int64, platform string, windows ...*Window) *Account {
	return &Account{ID: id, Platform: platform, Windows: windows}
}

// TestEstimateRemainingSingleSample 单样本池：唯一有成本的账号定中位费率，
// 其余账号（含 util=0）按中位费率 × 剩余百分比兜底。
// 数据取自真实快照：账号 441 cost=$1.4690232 util=16% → 费率 $0.0918/%。
func TestEstimateRemainingSingleSample(t *testing.T) {
	accounts := []*Account{
		accWith(441, "openai", wk(16, 1.4690232)),
		accWith(439, "openai", wk(28, 0)),
		accWith(414, "openai", wk(0, 0)),
	}
	pools := BuildRatePools(accounts, WindowWeekly)
	pool := pools.For("openai")
	if pool == nil || !pool.valid {
		t.Fatal("openai 费率池应有效")
	}
	wantMedian := 1.4690232 / 16
	if math.Abs(pool.median-wantMedian) > 1e-9 {
		t.Fatalf("中位费率 = %v, want %v", pool.median, wantMedian)
	}

	// 有成本账号：cost × remPct/util = 1.4690232 × 84/16
	got := pool.EstimateRemaining(accounts[0].Window(WindowWeekly))
	want := 1.4690232 * 84 / 16
	if got == nil || math.Abs(*got-want) > 1e-6 {
		t.Fatalf("441 预估剩余 = %v, want %v", got, want)
	}

	// 无成本账号：中位费率 × 72
	got = pool.EstimateRemaining(accounts[1].Window(WindowWeekly))
	want = wantMedian * 72
	if got == nil || math.Abs(*got-want) > 1e-6 {
		t.Fatalf("439 预估剩余 = %v, want %v", got, want)
	}

	// util=0 账号：中位费率 × 100（视为整窗未用）
	got = pool.EstimateRemaining(accounts[2].Window(WindowWeekly))
	want = wantMedian * 100
	if got == nil || math.Abs(*got-want) > 1e-6 {
		t.Fatalf("414 预估剩余 = %v, want %v", got, want)
	}
}

// TestEstimateRemainingNoCost 全池无成本样本 → 无法估算（nil）。
func TestEstimateRemainingNoCost(t *testing.T) {
	accounts := []*Account{
		accWith(1, "openai", wk(28, 0)),
		accWith(2, "openai", wk(50, 0)),
	}
	pools := BuildRatePools(accounts, WindowWeekly)
	if got := pools.For("openai").EstimateRemaining(accounts[0].Window(WindowWeekly)); got != nil {
		t.Fatalf("无成本样本应返回 nil, got %v", *got)
	}
}

// TestEstimateRemainingFull 满载账号剩余为 0。
func TestEstimateRemainingFull(t *testing.T) {
	accounts := []*Account{
		accWith(1, "openai", wk(100, 5)),
		accWith(2, "openai", wk(50, 2)),
	}
	pools := BuildRatePools(accounts, WindowWeekly)
	got := pools.For("openai").EstimateRemaining(accounts[0].Window(WindowWeekly))
	if got == nil || *got != 0 {
		t.Fatalf("满载剩余应为 0, got %v", got)
	}
}

// TestEstimateRemainingOutlier3x 费率超过中位 3 倍视为快位错位，改中位兜底。
// 两个样本：rate 0.1 与 rate 2；下中位数 0.1 → 2 > 0.3 触发剔除。
func TestEstimateRemainingOutlier3x(t *testing.T) {
	accounts := []*Account{
		accWith(1, "openai", wk(10, 1)),  // rate 0.1
		accWith(2, "openai", wk(5, 10)),  // rate 2（错位）
	}
	pools := BuildRatePools(accounts, WindowWeekly)
	pool := pools.For("openai")
	if math.Abs(pool.median-0.1) > 1e-9 {
		t.Fatalf("下中位数 = %v, want 0.1", pool.median)
	}
	// 正常账号：自身费率外推 1 × 90/10 = 9
	if got := pool.EstimateRemaining(accounts[0].Window(WindowWeekly)); got == nil || math.Abs(*got-9) > 1e-6 {
		t.Fatalf("正常账号预估 = %v, want 9", got)
	}
	// 错位账号：中位费率 × 95 = 9.5
	if got := pool.EstimateRemaining(accounts[1].Window(WindowWeekly)); got == nil || math.Abs(*got-9.5) > 1e-6 {
		t.Fatalf("错位账号预估 = %v, want 9.5", got)
	}
}

// TestLowerMedian 三个样本取中间值（排序后第 2 个）。
func TestLowerMedian(t *testing.T) {
	accounts := []*Account{
		accWith(1, "openai", wk(10, 1)),  // rate 0.1
		accWith(2, "openai", wk(50, 10)), // rate 0.2
		accWith(3, "openai", wk(20, 100)), // rate 5（离群）
	}
	pool := BuildRatePools(accounts, WindowWeekly).For("openai")
	if math.Abs(pool.median-0.2) > 1e-9 {
		t.Fatalf("中位费率 = %v, want 0.2", pool.median)
	}
}

// TestRatePoolsPerPlatform 费率池按平台隔离（grok 与 openai 不混算）。
func TestRatePoolsPerPlatform(t *testing.T) {
	accounts := []*Account{
		accWith(1, "openai", wk(10, 1)),
		accWith(2, "grok", wk(50, 10)), // rate 0.2，若与 openai 混算会成离群
	}
	pools := BuildRatePools(accounts, WindowWeekly)
	if math.Abs(pools.For("openai").median-0.1) > 1e-9 {
		t.Fatalf("openai 中位 = %v, want 0.1", pools.For("openai").median)
	}
	if math.Abs(pools.For("grok").median-0.2) > 1e-9 {
		t.Fatalf("grok 中位 = %v, want 0.2", pools.For("grok").median)
	}
	// grok 账号用自己的费率外推：10 × 50/50 = 10
	got := pools.For("grok").EstimateRemaining(accounts[1].Window(WindowWeekly))
	if got == nil || math.Abs(*got-10) > 1e-6 {
		t.Fatalf("grok 预估 = %v, want 10", got)
	}
}

// TestPoolEstimatedRemaining 平台合计。
func TestPoolEstimatedRemaining(t *testing.T) {
	accounts := []*Account{
		accWith(1, "openai", wk(16, 1.4690232)),
		accWith(2, "openai", wk(0, 0)),
		accWith(3, "kimi", wk(33, 0)), // kimi 无成本样本 → 不出现
	}
	totals := BuildRatePools(accounts, WindowWeekly).PoolEstimatedRemaining(accounts, WindowWeekly)
	if _, ok := totals["kimi"]; ok {
		t.Fatal("kimi 无有效费率，不应出现合计")
	}
	want := 1.4690232*84/16 + (1.4690232/16)*100
	if math.Abs(totals["openai"]-want) > 1e-6 {
		t.Fatalf("openai 合计 = %v, want %v", totals["openai"], want)
	}
}

// TestMergeBatchUsage 批量用量合并：成本/token 落窗 + grok 显式额度挂周窗。
func TestMergeBatchUsage(t *testing.T) {
	limit, remaining := 21.0, 21.0
	acc := &Account{ID: 435, Platform: "grok"}
	acc.MergeBatchUsage(&BatchUsage{
		UpdatedAt: time.Now(),
		SevenDay: &UsageWindowRaw{
			Utilization: 3,
			ResetsAt:    time.Now().Add(72 * time.Hour),
			WindowStats: struct {
				Requests     int     `json:"requests"`
				Tokens       int     `json:"tokens"`
				Cost         float64 `json:"cost"`
				StandardCost float64 `json:"standard_cost"`
				UserCost     float64 `json:"user_cost"`
			}{Tokens: 1234, Cost: 0.5},
		},
		GrokRequestQuota: &GrokQuota{Limit: &limit, Remaining: &remaining},
	})

	wk := acc.Window(WindowWeekly)
	if wk == nil {
		t.Fatal("周窗口应已创建")
	}
	if wk.UsedPercent != 3 || wk.Cost != 0.5 || wk.Tokens != 1234 {
		t.Fatalf("合并结果异常: %+v", wk)
	}
	if wk.Quota == nil || wk.Quota.Limit != 21 || wk.Quota.Remaining != 21 || wk.Quota.Unit != "次" {
		t.Fatalf("grok 请求配额异常: %+v", wk.Quota)
	}
}

// TestMergeBatchUsageEmptySnapshot 全空快照不覆盖已有窗口数据。
func TestMergeBatchUsageEmptySnapshot(t *testing.T) {
	acc := accWith(1, "openai", wk(28, 1.5))
	before := *acc.Windows[0]
	acc.MergeBatchUsage(&BatchUsage{
		SevenDay: &UsageWindowRaw{Utilization: 0},
	})
	after := *acc.Windows[0]
	if before != after {
		t.Fatalf("空快照改动了窗口: %+v -> %+v", before, after)
	}
}

// TestMergeBatchUsageNil nil 安全。
func TestMergeBatchUsageNil(t *testing.T) {
	acc := accWith(1, "openai", wk(28, 0))
	acc.MergeBatchUsage(nil) // 不应 panic
	if acc.Window(WindowWeekly).UsedPercent != 28 {
		t.Fatal("nil 合并不应改动窗口")
	}
}
