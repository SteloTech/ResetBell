package sub2api

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Snapshot 一轮追踪后的全量快照。
type Snapshot struct {
	Accounts []*Account
	At       time.Time
}

// Tracker Sub2API 账号追踪器：轮询 + 主动探测。
type Tracker struct {
	client   *Client
	interval time.Duration
	logger   *slog.Logger

	// 探测配置
	probeInterval time.Duration // 周期兜底
	staleAfter    time.Duration // 快照过期阈值
	probeMinGap   time.Duration // 单账号探测最小间隔

	mu       sync.Mutex
	last     []*Account        // 最近一次快照（含探测合并结果）
	lastAt   time.Time
	probeAt  map[int64]time.Time // 每账号最近探测时间
	tokenBad bool
	onTokenBad func()          // token 失效回调（发告警卡片）
}

// TrackerConfig 追踪器配置。
type TrackerConfig struct {
	Interval      time.Duration
	ProbeInterval time.Duration
	StaleAfter    time.Duration
	ProbeMinGap   time.Duration
	OnTokenBad    func()
}

// NewTracker 创建追踪器。
func NewTracker(client *Client, cfg TrackerConfig, logger *slog.Logger) *Tracker {
	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = 20 * time.Minute
	}
	if cfg.StaleAfter <= 0 {
		cfg.StaleAfter = 30 * time.Minute
	}
	if cfg.ProbeMinGap <= 0 {
		cfg.ProbeMinGap = 5 * time.Minute
	}
	return &Tracker{
		client:        client,
		interval:      cfg.Interval,
		logger:        logger,
		probeInterval: cfg.ProbeInterval,
		staleAfter:    cfg.StaleAfter,
		probeMinGap:   cfg.ProbeMinGap,
		probeAt:       map[int64]time.Time{},
		onTokenBad:    cfg.OnTokenBad,
	}
}

// Run 阻塞轮询直到 ctx 取消。每轮结果通过 onUpdate 回调交付。
func (t *Tracker) Run(ctx context.Context, onUpdate func(snap *Snapshot)) error {
	ticker := time.NewTicker(t.interval)
	defer ticker.Stop()

	t.logger.Info("sub2api 追踪已启动",
		"interval", t.interval.String(),
		"probe_interval", t.probeInterval.String())

	if snap := t.cycle(ctx); snap != nil {
		onUpdate(snap)
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if snap := t.cycle(ctx); snap != nil {
				onUpdate(snap)
			}
		}
	}
}

// cycle 执行一轮：拉取列表 → 判断哪些账号需要探测 → 探测合并 → 返回快照。
// 拉取失败返回 nil。
func (t *Tracker) cycle(ctx context.Context) *Snapshot {
	raws, err := t.client.ListAccounts(ctx)
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			t.handleTokenBad()
		} else {
			t.logger.Warn("拉取账号列表失败", "err", err)
		}
		return nil
	}

	now := time.Now()
	accounts := make([]*Account, 0, len(raws))
	ids := make([]int64, 0, len(raws))
	for i := range raws {
		accounts = append(accounts, NormalizeAccount(&raws[i]))
		ids = append(ids, raws[i].ID)
	}

	// 批量用量（一次请求）：被动快照 + 成本统计（预估剩余用）+ grok 显式额度。
	// 必须在主动探测之前合并——探测会用更新鲜的 util/reset 覆盖。
	if usage, err := t.client.BatchUsage(ctx, ids, false); err != nil {
		if errors.Is(err, ErrUnauthorized) {
			t.handleTokenBad()
		} else {
			t.logger.Debug("批量用量拉取失败", "err", err)
		}
	} else {
		for _, acc := range accounts {
			acc.MergeBatchUsage(usage[acc.ID])
		}
	}

	// 周期兜底探测：距上次探测超过 probeInterval 的账号
	// 陈旧补偿：快照时间超过 staleAfter 的账号
	for _, acc := range accounts {
		if !acc.Schedulable && acc.Status != "active" {
			continue // 非活跃账号不探测，省上游配额
		}
		lastProbe := t.probeAt[acc.ID]
		needProbe := false
		if now.Sub(lastProbe) >= t.probeInterval {
			needProbe = true
		} else if now.Sub(lastProbe) >= t.probeMinGap && t.isStale(acc, now) {
			needProbe = true
		}
		if needProbe {
			t.probeAccount(ctx, acc)
			t.probeAt[acc.ID] = now
		}
	}

	snap := &Snapshot{Accounts: accounts, At: now}

	t.mu.Lock()
	t.last = accounts
	t.lastAt = now
	t.mu.Unlock()

	return snap
}

// isStale 账号快照是否过期。
func (t *Tracker) isStale(acc *Account, now time.Time) bool {
	// 无任何窗口数据且无快照时间 → 视为陈旧（可能不支持被动快照）
	if acc.SnapshotAt.IsZero() {
		return len(acc.Windows) == 0
	}
	return now.Sub(acc.SnapshotAt) > t.staleAfter
}

// probeAccount 对单个账号执行主动探测（按平台路由），结果直接合并进账号。
func (t *Tracker) probeAccount(ctx context.Context, acc *Account) {
	if acc.IsCNProvider() {
		resp, err := t.client.ProbeCNQuota(ctx, acc.ID)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && apiErr.Reason == "CN_QUOTA_INVALID_PLATFORM" {
				// 平台标记与实际不符，回退通用探测
				t.probeGeneric(ctx, acc)
				return
			}
			t.logger.Debug("CN quota 探测失败", "account", acc.Name, "err", err)
			return
		}
		if resp.Data.Success {
			acc.MergeQuotaTiers(resp.Data.Tiers, time.Now())
			t.logger.Debug("CN quota 探测成功", "account", acc.Name, "tiers", len(resp.Data.Tiers))
		}
		return
	}
	t.probeGeneric(ctx, acc)
}

// probeGeneric 通用 usage 探测（openai/codex）。
func (t *Tracker) probeGeneric(ctx context.Context, acc *Account) {
	resp, err := t.client.ProbeUsage(ctx, acc.ID)
	if err != nil {
		t.logger.Debug("usage 探测失败", "account", acc.Name, "err", err)
		return
	}
	d := resp.Data
	if d.SevenDay.Utilization > 0 || !d.SevenDay.ResetsAt.IsZero() {
		acc.MergeQuotaTiers([]QuotaTier{
			{Window: "7d", UsedPercent: d.SevenDay.Utilization, ResetAt: d.SevenDay.ResetsAt},
		}, time.Now())
	}
	if d.FiveHour.Utilization > 0 || !d.FiveHour.ResetsAt.IsZero() {
		acc.MergeQuotaTiers([]QuotaTier{
			{Window: "5h", UsedPercent: d.FiveHour.Utilization, ResetAt: d.FiveHour.ResetsAt},
		}, time.Now())
	}
	t.logger.Debug("usage 探测成功", "account", acc.Name)
}

// ProbeNow 对指定账号立即探测（提醒前校验用），返回探测后的账号。
// token 失效或失败时返回原账号。
func (t *Tracker) ProbeNow(ctx context.Context, acc *Account) *Account {
	clone := cloneAccount(acc)
	t.probeAccount(ctx, clone)
	t.mu.Lock()
	t.probeAt[acc.ID] = time.Now()
	t.mu.Unlock()
	return clone
}

// handleTokenBad token 失效处理：只告警一次，直到恢复。
func (t *Tracker) handleTokenBad() {
	t.mu.Lock()
	wasBad := t.tokenBad
	t.tokenBad = true
	t.mu.Unlock()
	if wasBad {
		return
	}
	t.logger.Error("Sub2API admin token 已失效！请更新 config.yaml 中的 sub2api.admin_token")
	if t.onTokenBad != nil {
		t.onTokenBad()
	}
}

// Latest 最近一次快照（无则返回 nil）。
func (t *Tracker) Latest() *Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last == nil {
		return nil
	}
	return &Snapshot{Accounts: t.last, At: t.lastAt}
}

// cloneAccount 深拷贝账号（探测合并不影响共享快照）。
func cloneAccount(a *Account) *Account {
	c := *a
	c.Windows = make([]*Window, 0, len(a.Windows))
	for _, w := range a.Windows {
		wc := *w
		c.Windows = append(c.Windows, &wc)
	}
	return &c
}
