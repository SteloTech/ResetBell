package sub2api

import "sort"

// 预估剩余额度（USD）——口径完整 port 自 Sub2API 前端
// src/lib/platformQuota.ts 的 estimateRemaining()（第 251 行）：
//  1. 每个账号有自己的费率 rate = cost / util（每 1% 用量的美元成本）；
//  2. 取同平台同窗口的中位费率（下中位数），费率超过中位 3 倍的账号
//     视为快照错位（成本窗口叠了上一轮用量），改用中位费率 × 剩余百分比；
//  3. 无成本样本的账号（util=0 / cost=0 / 未探测）同样用中位费率兜底；
//  4. 满载（util≥100）账号剩余为 0；全池无有效费率时无法估算（返回 nil），
//     UI 只显示「剩 N%」。

// rateSample 单账号窗口的 (util%, cost) 样本。
type rateSample struct {
	util float64
	cost float64
}

// RatePool 单平台单窗口的费率池。
type RatePool struct {
	median  float64
	valid   bool
	samples []rateSample
}

// RatePools 按平台分组的费率池。
type RatePools struct {
	byPlatform map[string]*RatePool
}

// BuildRatePools 按平台 + 窗口类型构建费率池。
// 有效费率样本：0 < util < 100 且 cost > 0。
func BuildRatePools(accounts []*Account, kind WindowKind) *RatePools {
	pools := &RatePools{byPlatform: map[string]*RatePool{}}
	for _, acc := range accounts {
		if acc == nil {
			continue
		}
		w := acc.Window(kind)
		if w == nil {
			continue
		}
		pool := pools.byPlatform[acc.Platform]
		if pool == nil {
			pool = &RatePool{}
			pools.byPlatform[acc.Platform] = pool
		}
		pool.samples = append(pool.samples, rateSample{
			util: clampPct(w.UsedPercent),
			cost: w.Cost,
		})
	}
	for _, pool := range pools.byPlatform {
		rates := make([]float64, 0, len(pool.samples))
		for _, s := range pool.samples {
			if s.util > 0 && s.util < 100 && s.cost > 0 {
				rates = append(rates, s.cost/s.util)
			}
		}
		if len(rates) == 0 {
			continue
		}
		sort.Float64s(rates)
		// 下中位数：错位快照只会虚高费率（成本窗口 ≥ 官方窗口），
		// 取偏低一侧更稳健，且保证 2 个样本时离群值仍能触发 3× 剔除。
		pool.median = rates[(len(rates)-1)/2]
		pool.valid = true
	}
	return pools
}

// For 取指定平台的费率池（无样本返回 nil）。
func (p *RatePools) For(platform string) *RatePool {
	if p == nil {
		return nil
	}
	return p.byPlatform[platform]
}

// EstimateRemaining 预估单账号窗口剩余额度（USD）。无法估算返回 nil。
func (p *RatePool) EstimateRemaining(w *Window) *float64 {
	if p == nil || !p.valid || w == nil {
		return nil
	}
	util := clampPct(w.UsedPercent)
	if util >= 100 {
		zero := 0.0
		return &zero
	}
	remPct := 100 - util
	var est float64
	if w.Cost > 0 && util > 0 {
		rate := w.Cost / util
		if rate <= p.median*3 {
			// 自身费率正常：按实测成本线性外推
			est = w.Cost * remPct / util
		} else {
			// 快照错位：成本窗口叠了上一轮用量，改用中位费率
			est = p.median * remPct
		}
	} else {
		// 无成本样本：中位费率兜底
		est = p.median * remPct
	}
	return &est
}

// PoolEstimatedRemaining 全平台预估剩余合计（USD），按平台分组返回。
// 无有效费率的平台不出现在结果中。
func (p *RatePools) PoolEstimatedRemaining(accounts []*Account, kind WindowKind) map[string]float64 {
	out := map[string]float64{}
	if p == nil {
		return out
	}
	for _, acc := range accounts {
		if acc == nil {
			continue
		}
		w := acc.Window(kind)
		if w == nil {
			continue
		}
		est := p.For(acc.Platform).EstimateRemaining(w)
		if est == nil {
			continue
		}
		out[acc.Platform] += *est
	}
	return out
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
