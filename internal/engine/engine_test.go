package engine

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"tibocheck/internal/feishu"
	"tibocheck/internal/store"
	"tibocheck/internal/sub2api"
)

type mockStore struct {
	fired   map[string]time.Time
	kv      map[string]string
	usage   []usageSample
}

type usageSample struct {
	accountID int64
	kind      string
	pct       float64
}

func newMockStore() *mockStore {
	return &mockStore{fired: map[string]time.Time{}, kv: map[string]string{}}
}

func (m *mockStore) ReminderFiredWithin(dedupKey string, dur time.Duration) (bool, error) {
	t, ok := m.fired[dedupKey]
	if !ok {
		return false, nil
	}
	return time.Since(t) < dur, nil
}

func (m *mockStore) RecordReminder(dedupKey string, accountID int64, rule string) error {
	m.fired[dedupKey] = time.Now()
	return nil
}

func (m *mockStore) CleanupReminderLog() error { return nil }

func (m *mockStore) RecordUsage(accountID int64, windowKind string, usedPercent float64) error {
	m.usage = append(m.usage, usageSample{accountID, windowKind, usedPercent})
	return nil
}

func (m *mockStore) UsageTrend(accountID int64, windowKind string, lookback time.Duration) (float64, bool, error) {
	return 0, false, nil
}

func (m *mockStore) UsageSeries(accountID int64, windowKind string, lookback time.Duration, maxPoints int) ([]store.UsagePoint, error) {
	return nil, nil
}

func (m *mockStore) CleanupUsageHistory() error { return nil }

func (m *mockStore) GetKV(key string) (string, bool, error) {
	v, ok := m.kv[key]
	return v, ok, nil
}

func (m *mockStore) SetKV(key, value string) error {
	m.kv[key] = value
	return nil
}

func testLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func f64ptr(v float64) *float64 { return &v }

// makeAccount 构造测试账号。
func makeAccount(id int64, name, platform string, windows ...*sub2api.Window) *sub2api.Account {
	return &sub2api.Account{
		ID: id, Name: name, Platform: platform, Status: "active", Schedulable: true,
		Windows:     windows,
		SnapshotAt:  time.Now(),
	}
}

func win(kind sub2api.WindowKind, used float64, resetsIn time.Duration, dur time.Duration) *sub2api.Window {
	return &sub2api.Window{Kind: kind, UsedPercent: used, ResetsAt: time.Now().Add(resetsIn), Duration: dur}
}

func newTestEngine(st *mockStore) *Engine {
	rules := DefaultRules()
	return New(rules, st, &mockNotifier{}, nil, testLogger())
}

func TestGoodTime(t *testing.T) {
	st := newMockStore()
	e := newTestEngine(st)

	// 5h 窗口还剩 1h 重置，时间进度 80%，用量 20% → 落后 60pt → 该用了
	acc := makeAccount(1, "A", "kimi", win(sub2api.Window5h, 20, time.Hour, 5*time.Hour))
	snap := &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}}
	alerts := e.Evaluate(context.Background(), snap)
	found := false
	for _, a := range alerts {
		if a.Rule == "good_time" {
			found = true
		}
	}
	if !found {
		t.Fatalf("should fire good_time, got rules: %v", rulesOf(alerts))
	}

	// 发送并记录冷却
	e.Dispatch(context.Background(), alerts)

	// 冷却：同一窗口 2h 内不再提醒
	alerts2 := e.Evaluate(context.Background(), snap)
	for _, a := range alerts2 {
		if a.Rule == "good_time" {
			t.Fatal("good_time should be cooled down")
		}
	}
}

func TestNoGoodTimeWhenUsageHigh(t *testing.T) {
	e := newTestEngine(newMockStore())
	// 用量 60%，时间进度 80% → 只落后 20pt < 30pt 阈值 → 不提醒
	acc := makeAccount(1, "A", "kimi", win(sub2api.Window5h, 60, time.Hour, 5*time.Hour))
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	for _, a := range alerts {
		if a.Rule == "good_time" {
			t.Fatal("should not fire good_time")
		}
	}
}

func TestWeeklyUrgent(t *testing.T) {
	e := newTestEngine(newMockStore())
	acc := makeAccount(1, "A", "openai",
		win(sub2api.WindowWeekly, 96, 3*24*time.Hour, 7*24*time.Hour),
	)
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	if !hasRule(alerts, "weekly_urgent") {
		t.Fatalf("should fire weekly_urgent, got %v", rulesOf(alerts))
	}
}

func TestWeeklyWarn(t *testing.T) {
	e := newTestEngine(newMockStore())
	acc := makeAccount(1, "A", "openai",
		win(sub2api.WindowWeekly, 85, 3*24*time.Hour, 7*24*time.Hour),
	)
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	if !hasRule(alerts, "weekly_warn") {
		t.Fatalf("should fire weekly_warn, got %v", rulesOf(alerts))
	}
	if hasRule(alerts, "weekly_urgent") {
		t.Fatal("should not fire urgent at 85%")
	}
}

func TestBurnFast(t *testing.T) {
	e := newTestEngine(newMockStore())
	// 时间进度 20%，用量 60% → 超前 40pt → 烧太快
	acc := makeAccount(1, "A", "kimi",
		win(sub2api.Window5h, 60, 4*time.Hour, 5*time.Hour),
	)
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	if !hasRule(alerts, "burn_fast") {
		t.Fatalf("should fire burn_fast, got %v", rulesOf(alerts))
	}
}

func TestCodexWindowBurn(t *testing.T) {
	e := newTestEngine(newMockStore())
	// 5h 用了 80%，比值 400% → 吃掉周预算 20% > 15% 阈值
	acc := makeAccount(1, "A", "openai",
		win(sub2api.Window5h, 80, 2*time.Hour, 5*time.Hour),
		win(sub2api.WindowWeekly, 40, 5*24*time.Hour, 7*24*time.Hour),
	)
	acc.PrimaryOverSecondary = f64ptr(400)
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	if !hasRule(alerts, "window_burn") {
		t.Fatalf("should fire window_burn, got %v", rulesOf(alerts))
	}
}

func TestCreditsExpire(t *testing.T) {
	e := newTestEngine(newMockStore())
	expiry := time.Now().Add(48 * time.Hour)
	acc := makeAccount(1, "A", "openai",
		win(sub2api.Window5h, 10, 2*time.Hour, 5*time.Hour),
		win(sub2api.WindowWeekly, 20, 5*24*time.Hour, 7*24*time.Hour),
	)
	acc.ResetCredits = &sub2api.ResetCredit{AvailableCount: 2, NearestExpiry: &expiry}
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	if !hasRule(alerts, "credits_expire") {
		t.Fatalf("should fire credits_expire, got %v", rulesOf(alerts))
	}

	// 过期时间还远（>3天）不提醒
	far := time.Now().Add(10 * 24 * time.Hour)
	acc2 := makeAccount(2, "B", "openai")
	acc2.ResetCredits = &sub2api.ResetCredit{AvailableCount: 1, NearestExpiry: &far}
	alerts2 := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc2}})
	if hasRule(alerts2, "credits_expire") {
		t.Fatal("should not fire credits_expire for far expiry")
	}
}

func TestAnomalyStatus(t *testing.T) {
	e := newTestEngine(newMockStore())
	acc := makeAccount(1, "A", "openai")
	acc.Status = "error"
	acc.ErrorMessage = "token refresh failed"
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	if !hasRule(alerts, "anomaly_status") {
		t.Fatalf("should fire anomaly_status, got %v", rulesOf(alerts))
	}
}

func TestStaleSnapshotSkipsRatioRules(t *testing.T) {
	e := newTestEngine(newMockStore())
	acc := makeAccount(1, "A", "kimi",
		win(sub2api.Window5h, 96, time.Hour, 5*time.Hour), // 本应触发 urgent
	)
	acc.SnapshotAt = time.Now().Add(-2 * time.Hour) // 陈旧
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	if hasRule(alerts, "weekly_urgent") || hasRule(alerts, "good_time") || hasRule(alerts, "burn_fast") {
		t.Fatalf("stale snapshot should skip ratio rules, got %v", rulesOf(alerts))
	}
}

func TestAlertCardRendering(t *testing.T) {
	e := newTestEngine(newMockStore())
	acc := makeAccount(1, "A", "openai",
		win(sub2api.Window5h, 20, time.Hour, 5*time.Hour),
	)
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	for _, a := range alerts {
		j, err := a.Card.JSON()
		if err != nil {
			t.Fatalf("card json: %v", err)
		}
		if len(j) == 0 || j[:12] != `{"schema":"2` {
			t.Errorf("card not schema 2.0: %s", j[:min(30, len(j))])
		}
	}
}

func TestDispatchMergesSameRule(t *testing.T) {
	st := newMockStore()
	notifier := &mockNotifier{}
	e := New(DefaultRules(), st, notifier, nil, testLogger())

	// 两个账号同时触发 good_time → 应聚合成一张卡
	acc1 := makeAccount(1, "A", "kimi", win(sub2api.Window5h, 20, time.Hour, 5*time.Hour))
	acc2 := makeAccount(2, "B", "kimi", win(sub2api.Window5h, 10, 90*time.Minute, 5*time.Hour))
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc1, acc2}})
	goodTimes := 0
	for _, a := range alerts {
		if a.Rule == "good_time" {
			goodTimes++
		}
	}
	if goodTimes != 2 {
		t.Fatalf("want 2 good_time alerts, got %d", goodTimes)
	}

	e.Dispatch(context.Background(), alerts)
	if len(notifier.cards) != 1 {
		t.Fatalf("2 same-rule alerts should merge into 1 card, got %d", len(notifier.cards))
	}

	// 冷却均已记录
	alerts2 := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc1, acc2}})
	for _, a := range alerts2 {
		if a.Rule == "good_time" {
			t.Fatal("good_time should be cooled down after dispatch")
		}
	}
}

func TestIdleAccountNoGoodTime(t *testing.T) {
	e := newTestEngine(newMockStore())
	// 闲置账号：0% 使用，窗口将重置 → 不提醒
	acc := makeAccount(1, "A", "openai", win(sub2api.Window5h, 0, time.Hour, 5*time.Hour))
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	if hasRule(alerts, "good_time") {
		t.Fatal("idle account (0% used) should not trigger good_time")
	}
}

func TestDigestCard(t *testing.T) {
	acc := makeAccount(1, "A", "openai",
		win(sub2api.Window5h, 30, time.Hour, 5*time.Hour),
		win(sub2api.WindowWeekly, 60, 3*24*time.Hour, 7*24*time.Hour),
	)
	card := BuildDigestCard(&sub2api.Snapshot{Accounts: []*sub2api.Account{acc}, At: time.Now()}, nil)
	j, err := card.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if j[:12] != `{"schema":"2` {
		t.Error("digest card not 2.0")
	}
	// 表格与标题标签
	if !contains(j, `"tag":"table"`) || !contains(j, `"text_tag"`) {
		t.Errorf("digest card missing table/text_tag: %s", j[:200])
	}
}

// TestDigestRemainingColumn 预估剩余列：有成本样本→美元估算，无→剩余百分比，
// grok 显式配额→真实剩余；表格下方出平台合计行。
func TestDigestRemainingColumn(t *testing.T) {
	// openai 池：441 有成本（费率 1.4690232/16），439 无成本走中位兜底
	accA := makeAccount(441, "441", "openai", win(sub2api.WindowWeekly, 16, 6*24*time.Hour, 7*24*time.Hour))
	accA.Windows[0].Cost = 1.4690232
	accB := makeAccount(439, "439", "openai", win(sub2api.WindowWeekly, 28, 6*24*time.Hour, 7*24*time.Hour))
	// kimi 无成本样本 → 退化为「剩 67%」
	accC := makeAccount(438, "Kimi", "kimi", win(sub2api.WindowWeekly, 33, 3*24*time.Hour, 7*24*time.Hour))
	// grok 显式配额 → 21/21 次
	accD := makeAccount(435, "Grok", "grok", win(sub2api.WindowWeekly, 3, 4*24*time.Hour, 7*24*time.Hour))
	accD.Windows[0].Quota = &sub2api.Quota{Limit: 21, Remaining: 21, Unit: "次"}

	snap := &sub2api.Snapshot{Accounts: []*sub2api.Account{accA, accB, accC, accD}, At: time.Now()}
	card := BuildDigestCard(snap, nil)
	j, err := card.JSON()
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"28% (~$6.61)", // 439：中位费率 × 72
		"16% (~$7.71)", // 441：1.4690232 × 84/16
		"3% (21/21 次)", // grok：显式配额
	} {
		if !contains(j, want) {
			t.Errorf("卡片缺少 %q", want)
		}
	}
	// kimi 无成本样本：纯百分比不带括号
	if !contains(j, "33%") || contains(j, "33% (~") {
		t.Error("kimi 无有效费率，不应出现金额估算")
	}
	// 不应再有独立列（列头 display_name 形式）
	if contains(j, `"display_name":"预估剩余"`) {
		t.Error("预估剩余应为括号内联，不再是独立列")
	}
	// 合计行与周预算进度条图都已移除
	if contains(j, "预估剩余合计") || contains(j, "linearProgress") {
		t.Error("合计行/进度条图应已移除")
	}
}

// TestWeeklyCellFallback 无周窗口/无费率池时的降级。
func TestWeeklyCellFallback(t *testing.T) {
	if got := weeklyCell(nil, nil); got != "—" {
		t.Errorf("nil 窗口应显示 —, got %q", got)
	}
	w := &sub2api.Window{Kind: sub2api.WindowWeekly, UsedPercent: 95}
	got := weeklyCell(w, nil)
	if !contains(got, "95%") || contains(got, "~") {
		t.Errorf("无费率池应只显示百分比, got %q", got)
	}
}

func TestDigestCardWithChart(t *testing.T) {
	acc := makeAccount(1, "A", "openai", win(sub2api.WindowWeekly, 60, 3*24*time.Hour, 7*24*time.Hour))
	spec := map[string]any{
		"type": "line",
		"data": map[string]any{"values": []map[string]any{{"time": "t1", "value": 10, "serie": "A"}}},
	}
	card := BuildDigestCard(&sub2api.Snapshot{Accounts: []*sub2api.Account{acc}, At: time.Now()}, spec)
	j, err := card.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if !contains(j, `"tag":"chart"`) || !contains(j, `"chart_spec"`) {
		t.Errorf("digest card missing chart: %s", j[:300])
	}
}

func TestDigestDedup(t *testing.T) {
	st := newMockStore()
	acc := makeAccount(1, "A", "kimi")
	snap := &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}, At: time.Now()}

	d := NewDigest(nil, &mockNotifier{}, st, time.Now())
	d.sendDigest(context.Background(), snap)
	d.sendDigest(context.Background(), snap) // 同一天第二次应跳过

	if st.kv["last_digest_date"] == "" {
		t.Fatal("digest date should be recorded")
	}
}

func TestNextRunAt(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	at := time.Date(0, 1, 1, 9, 0, 0, 0, time.UTC)

	// 今天 08:00 → 今天 09:00
	now := time.Date(2026, 10, 15, 8, 0, 0, 0, cst)
	next := nextRunAt(now, at)
	if next.Hour() != 9 || next.Day() != 15 {
		t.Errorf("next = %v, want today 09:00", next)
	}

	// 今天 10:00 → 明天 09:00
	now = time.Date(2026, 10, 15, 10, 0, 0, 0, cst)
	next = nextRunAt(now, at)
	if next.Hour() != 9 || next.Day() != 16 {
		t.Errorf("next = %v, want tomorrow 09:00", next)
	}
}

// ---- 工具 ----

type mockNotifier struct{ cards []*feishu.Card }

func (m *mockNotifier) SendCard(_ context.Context, card *feishu.Card) error {
	m.cards = append(m.cards, card)
	return nil
}

func hasRule(alerts []Alert, rule string) bool {
	for _, a := range alerts {
		if a.Rule == rule {
			return true
		}
	}
	return false
}

func rulesOf(alerts []Alert) []string {
	var out []string
	for _, a := range alerts {
		out = append(out, a.Rule)
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// TestRuleToggleDisabled 规则开关：关闭 good_time 后不再触发。
func TestRuleToggleDisabled(t *testing.T) {
	st := newMockStore()
	e := newTestEngine(st)
	e.rules.DisabledRules = map[string]bool{"good_time": true}

	acc := makeAccount(1, "A", "kimi", win(sub2api.Window5h, 20, time.Hour, 5*time.Hour))
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	for _, a := range alerts {
		if a.Rule == "good_time" {
			t.Fatal("good_time 被关闭后不应触发")
		}
	}
}

// TestWindowToggleDisabled 窗口开关：关闭 5h 后，5h 窗口的比例提醒不再触发，
// 但 weekly 窗口的同类提醒不受影响。
func TestWindowToggleDisabled(t *testing.T) {
	st := newMockStore()
	e := newTestEngine(st)
	e.rules.DisabledWindows = map[sub2api.WindowKind]bool{sub2api.Window5h: true}

	// 5h 窗口：用量 96%（会触发 weekly_urgent 口径的告急）+ 该用了条件
	acc := makeAccount(1, "A", "kimi",
		win(sub2api.Window5h, 96, time.Hour, 5*time.Hour),
		win(sub2api.WindowWeekly, 20, 6*24*time.Hour, 7*24*time.Hour),
	)
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	for _, a := range alerts {
		if a.Rule == "good_time" || a.Rule == "weekly_urgent" || a.Rule == "weekly_warn" {
			t.Fatalf("5h 窗口关闭后不应触发 %s", a.Rule)
		}
	}

	// weekly 窗口的告警不受影响
	e2 := newTestEngine(newMockStore())
	e2.rules.DisabledWindows = map[sub2api.WindowKind]bool{sub2api.Window5h: true}
	acc2 := makeAccount(1, "A", "kimi", win(sub2api.WindowWeekly, 85, 6*24*time.Hour, 7*24*time.Hour))
	alerts2 := e2.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc2}})
	found := false
	for _, a := range alerts2 {
		if a.Rule == "weekly_warn" {
			found = true
		}
	}
	if !found {
		t.Fatalf("weekly 窗口应正常触发 weekly_warn, got %v", rulesOf(alerts2))
	}
}

// TestAnomalyToggleDisabled anomaly 总开关：关闭后账号异常不推送。
func TestAnomalyToggleDisabled(t *testing.T) {
	st := newMockStore()
	e := newTestEngine(st)
	e.rules.DisabledRules = map[string]bool{"anomaly": true}

	acc := makeAccount(1, "A", "kimi")
	acc.Status = "error"
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	for _, a := range alerts {
		if a.Rule == "anomaly_status" {
			t.Fatal("anomaly 关闭后不应触发异常提醒")
		}
	}
}

// TestWindowBurnToggleDisabled window_burn 开关（codex 专属规则）。
func TestWindowBurnToggleDisabled(t *testing.T) {
	st := newMockStore()
	e := newTestEngine(st)
	e.rules.DisabledRules = map[string]bool{"window_burn": true}

	ratio := 400.0
	acc := makeAccount(1, "A", "openai",
		win(sub2api.Window5h, 60, time.Hour, 5*time.Hour),
		win(sub2api.WindowWeekly, 20, 6*24*time.Hour, 7*24*time.Hour),
	)
	acc.PrimaryOverSecondary = &ratio
	alerts := e.Evaluate(context.Background(), &sub2api.Snapshot{Accounts: []*sub2api.Account{acc}})
	for _, a := range alerts {
		if a.Rule == "window_burn" {
			t.Fatal("window_burn 关闭后不应触发")
		}
	}
}
