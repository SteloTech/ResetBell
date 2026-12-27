package resets

import (
	"strings"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
)

// mockNotifier 收集发送的卡片。
type mockNotifier struct {
	cards []*feishu.Card
}

func (m *mockNotifier) SendCard(_ context.Context, card *feishu.Card) error {
	m.cards = append(m.cards, card)
	return nil
}

func testLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func intPtr(v int) *int { return &v }

func baseStatus() *Status {
	s := &Status{}
	s.Data.LatestReset = &Reset{ID: "reset-1", ResetType: "regular"}
	s.Data.Stats.Total = 10
	return s
}

func withWatch(s *Status, level string, chance int) *Status {
	s.Data.ActiveWatch = &Watch{
		Level:              level,
		ResetChancePercent: intPtr(chance),
		ForecastWindow:     "next 48h",
		Text:               "watch text",
	}
	return s
}

func withScheduled(s *Status, id string) *Status {
	s.Data.ScheduledReset = &Scheduled{ID: id, ResetType: "regular", Text: "sched text"}
	return s
}

// runPolls 依次喂入多个状态，返回收集到的卡片。
func runPolls(t *testing.T, firstNotify bool, statuses ...*Status) *mockNotifier {
	t.Helper()
	p := NewPoller(nil, &mockNotifier{}, time.Second, firstNotify, testLogger())
	mn := p.notifier.(*mockNotifier)
	for _, s := range statuses {
		p.handle(context.Background(), s)
	}
	return mn
}

func TestFirstRunSendsInitialCard(t *testing.T) {
	mn := runPolls(t, true, baseStatus())
	if len(mn.cards) != 1 {
		t.Fatalf("first run should send exactly 1 card, got %d", len(mn.cards))
	}
	if mn.cards[0].Header == nil || mn.cards[0].Header.Title.Content != "🛰️ Codex Resets 监控已启动" {
		t.Fatalf("unexpected initial card title: %+v", mn.cards[0].Header)
	}
}

func TestFirstRunNoNotify(t *testing.T) {
	mn := runPolls(t, false, baseStatus())
	if len(mn.cards) != 0 {
		t.Fatalf("first_notify=false should send 0 cards, got %d", len(mn.cards))
	}
}

func TestNoChangeNoCard(t *testing.T) {
	mn := runPolls(t, false, baseStatus(), baseStatus(), baseStatus())
	if len(mn.cards) != 0 {
		t.Fatalf("unchanged status should not send cards, got %d", len(mn.cards))
	}
}

func TestNewResetExecuted(t *testing.T) {
	s1 := baseStatus()
	s2 := baseStatus()
	s2.Data.LatestReset = &Reset{ID: "reset-2", ResetType: "banked"}

	mn := runPolls(t, false, s1, s2)
	if len(mn.cards) != 1 {
		t.Fatalf("new reset should send 1 card, got %d", len(mn.cards))
	}
	if mn.cards[0].Header.Title.Content != "✅ Codex 额度已重置" {
		t.Fatalf("unexpected title: %s", mn.cards[0].Header.Title.Content)
	}
}

func TestNewScheduled(t *testing.T) {
	s1 := baseStatus()
	s2 := withScheduled(baseStatus(), "sched-1")

	mn := runPolls(t, false, s1, s2, s2) // 需连续 2 次观察到才推送（防抖）
	if len(mn.cards) != 1 {
		t.Fatalf("new scheduled should send 1 card, got %d", len(mn.cards))
	}
	if mn.cards[0].Header.Title.Content != "📢 Codex 重置预告" {
		t.Fatalf("unexpected title: %s", mn.cards[0].Header.Title.Content)
	}
}

// TestScheduledClearedNoPush 回归：预告消失不推送「已移除」卡，仅静默更新基线。
func TestScheduledClearedNoPush(t *testing.T) {
	s1 := withScheduled(baseStatus(), "sched-1")
	s2 := baseStatus()

	mn := runPolls(t, false, s1, s2, s2, s2)
	if len(mn.cards) != 0 {
		t.Fatalf("预告消失不应推送卡片, got %d 张", len(mn.cards))
	}

	// 基线已更新：同一个预告 ID 再次出现仍会正常推送（连续确认后）
	sched := withScheduled(baseStatus(), "sched-1")
	p := NewPoller(nil, &mockNotifier{}, time.Second, false, testLogger())
	for _, s := range []*Status{s2, sched, sched} {
		p.handle(context.Background(), s)
	}
	if len(p.notifier.(*mockNotifier).cards) != 1 {
		t.Fatalf("预告重新出现(连续确认)应推 1 张, got %d 张", len(p.notifier.(*mockNotifier).cards))
	}
}

// TestScheduledFlappingNoSpam 回归：上游 scheduled_reset 出现/消失抖动时，
// 「📢 预告」不应刷屏（出现需连续 2 次确认，抖动模式下永远凑不满）。
func TestScheduledFlappingNoSpam(t *testing.T) {
	sched := withScheduled(baseStatus(), "sched-1")
	clear := baseStatus()

	mn := runPolls(t, false, sched, clear, sched, clear, sched, clear, sched, clear, sched, clear)
	if len(mn.cards) != 0 {
		t.Fatalf("抖动期不应推送任何卡片, got %d 张", len(mn.cards))
	}

	// 抖动停止、预告稳定后，恢复正常推送
	p := NewPoller(nil, &mockNotifier{}, time.Second, false, testLogger())
	for _, s := range []*Status{clear, sched, sched} {
		p.handle(context.Background(), s)
	}
	if got := len(p.notifier.(*mockNotifier).cards); got != 1 {
		t.Fatalf("稳定后应推 1 张预告卡, got %d 张", got)
	}
}

// TestResetExecutedClearsScheduled 回归：预告被执行
// （latest_reset 变化 + scheduled_reset 消失）只推「已重置」一张卡。
func TestResetExecutedClearsScheduled(t *testing.T) {
	s1 := withScheduled(baseStatus(), "sched-1")
	s2 := baseStatus()
	s2.Data.LatestReset = &Reset{ID: "reset-2", ResetType: "regular"}

	mn := runPolls(t, false, s1, s2, s2)
	if len(mn.cards) != 1 {
		t.Fatalf("应只推 1 张重置卡, got %d 张", len(mn.cards))
	}
	if mn.cards[0].Header.Title.Content != "✅ Codex 额度已重置" {
		t.Fatalf("应是重置卡, got %q", mn.cards[0].Header.Title.Content)
	}
}

func TestWatchNew(t *testing.T) {
	s1 := baseStatus()
	s2 := withWatch(baseStatus(), "elevated", 40)

	mn := runPolls(t, false, s1, s2)
	if len(mn.cards) != 1 {
		t.Fatalf("new watch should send 1 card, got %d", len(mn.cards))
	}
	if got := mn.cards[0].Header.Template; got != "yellow" {
		t.Fatalf("elevated watch should use yellow template, got %s", got)
	}
}

func TestWatchLevelUpgrade(t *testing.T) {
	s1 := withWatch(baseStatus(), "elevated", 40)
	s2 := withWatch(baseStatus(), "strong", 75)

	mn := runPolls(t, false, s1, s2)
	if len(mn.cards) != 1 {
		t.Fatalf("level change should send 1 card, got %d", len(mn.cards))
	}
	if got := mn.cards[0].Header.Template; got != "red" {
		t.Fatalf("strong watch should use red template, got %s", got)
	}
}

func TestWatchChanceChange(t *testing.T) {
	s1 := withWatch(baseStatus(), "elevated", 40)
	s2 := withWatch(baseStatus(), "elevated", 55)

	mn := runPolls(t, false, s1, s2)
	if len(mn.cards) != 1 {
		t.Fatalf("chance change should send 1 card, got %d", len(mn.cards))
	}
	if mn.cards[0].Header.Title.Content != "🔄 重置观察更新" {
		t.Fatalf("unexpected title: %s", mn.cards[0].Header.Title.Content)
	}
}

func TestWatchExpired(t *testing.T) {
	s1 := withWatch(baseStatus(), "strong", 75)
	s2 := baseStatus()

	mn := runPolls(t, false, s1, s2)
	if len(mn.cards) != 1 {
		t.Fatalf("watch expiry should send 1 card, got %d", len(mn.cards))
	}
	if mn.cards[0].Header.Title.Content != "⌛ 重置观察已结束" {
		t.Fatalf("unexpected title: %s", mn.cards[0].Header.Title.Content)
	}
}

func TestCardJSONSchema(t *testing.T) {
	card := feishu.NewCard("test", "blue").Markdown("**bold** text").HR().Note("note")
	j, err := card.JSON()
	if err != nil {
		t.Fatal(err)
	}
	// 校验 schema 2.0 关键字段（note 已改为灰色 markdown，2.0 不支持 note 元素）
	if !contains(j, `"schema":"2.0"`) || !contains(j, `"tag":"markdown"`) || !contains(j, `"tag":"hr"`) || !contains(j, "note") {
		t.Fatalf("card json missing 2.0 fields: %s", j)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

// TestEventToggles 事件级开关：关闭 reset_executed 后不再推送重置卡片，
// 但 watch/scheduled 事件不受影响。
func TestEventToggles(t *testing.T) {
	base := baseStatus()
	next := &Status{}
	next.Data.LatestReset = &Reset{ID: "reset-2", ResetType: "regular"} // 新重置
	next.Data.ScheduledReset = &Scheduled{ID: "sched-1", ResetType: "regular", Text: "t"}

	p := NewPoller(nil, &mockNotifier{}, time.Second, false, testLogger())
	mn := p.notifier.(*mockNotifier)
	p.SetEnabledEvents(map[string]bool{"reset_executed": true})

	p.handle(context.Background(), base)
	p.handle(context.Background(), next) // 出现预告（待确认）
	p.handle(context.Background(), next) // 连续第 2 次确认 → 触发新预告

	// 只剩预告卡片（重置被关）
	if len(mn.cards) != 1 {
		t.Fatalf("关闭 reset_executed 后应只剩 1 张预告卡, got %d", len(mn.cards))
	}
	if !strings.Contains(mn.cards[0].Header.Title.Content, "预告") {
		t.Errorf("剩下的应是预告卡, got %q", mn.cards[0].Header.Title.Content)
	}
}

// TestEventTogglesWatch 关闭 watch 后 watch 事件不推送。
func TestEventTogglesWatch(t *testing.T) {
	base := baseStatus()
	p := NewPoller(nil, &mockNotifier{}, time.Second, false, testLogger())
	mn := p.notifier.(*mockNotifier)
	p.SetEnabledEvents(map[string]bool{"watch": true})

	p.handle(context.Background(), base)
	p.handle(context.Background(), withWatch(baseStatus(), "strong", 78))

	if len(mn.cards) != 0 {
		t.Fatalf("关闭 watch 后不应推送, got %d 张", len(mn.cards))
	}
}

// TestEventTogglesAllOn 未设置开关时全部推送（向后兼容）。
func TestEventTogglesAllOn(t *testing.T) {
	base := baseStatus()
	next := &Status{}
	next.Data.LatestReset = &Reset{ID: "reset-2", ResetType: "regular"}
	mn := runPolls(t, false, base, next)
	if len(mn.cards) != 1 {
		t.Fatalf("默认应推送新重置卡, got %d", len(mn.cards))
	}
}

// TestWatchNoDuplicateOnSameValues 回归：watch 内容不变时不应重复推送。
// 关键点——每次 JSON 解析都会新建 *int，若签名里直接格式化指针会打印地址，
// 导致每轮轮询都误判为「有变化」而重复刷屏。
func TestWatchNoDuplicateOnSameValues(t *testing.T) {
	p := NewPoller(nil, &mockNotifier{}, time.Second, false, testLogger())
	mn := p.notifier.(*mockNotifier)

	// 基线：无 watch
	p.handle(context.Background(), baseStatus())
	if len(mn.cards) != 0 {
		t.Fatalf("基线不应推送, got %d", len(mn.cards))
	}

	// 第一次出现 watch → 推「新观察」1 张
	p.handle(context.Background(), withWatch(baseStatus(), "elevated", 40))
	if len(mn.cards) != 1 {
		t.Fatalf("新 watch 应推 1 张, got %d", len(mn.cards))
	}

	// 后续 5 轮：内容完全相同，但是新的 Status/指针实例（模拟每轮 JSON 解析）
	for i := 0; i < 5; i++ {
		p.handle(context.Background(), withWatch(baseStatus(), "elevated", 40))
	}
	if len(mn.cards) != 1 {
		t.Fatalf("内容未变化不应重复推送, got %d 张", len(mn.cards))
	}
}

// TestWatchUpdateAfterCooldown 冷却语义：
// 新观察卡片后的高频变化被拦住；冷却过后再变化 → 推送更新卡。
func TestWatchUpdateAfterCooldown(t *testing.T) {
	p := NewPoller(nil, &mockNotifier{}, time.Second, false, testLogger())
	mn := p.notifier.(*mockNotifier)

	p.handle(context.Background(), withWatch(baseStatus(), "elevated", 40)) // 新观察(1)
	p.handle(context.Background(), withWatch(baseStatus(), "elevated", 75)) // 冷却内 → 跳过
	if len(mn.cards) != 1 {
		t.Fatalf("冷却内变化不应推送, got %d", len(mn.cards))
	}

	// 冷却过后再变化 → 应推送
	p.lastWatchNotifyAt = time.Now().Add(-31 * time.Minute)
	p.handle(context.Background(), withWatch(baseStatus(), "elevated", 85))
	if len(mn.cards) != 2 {
		t.Fatalf("冷却后变化应推送, got %d", len(mn.cards))
	}
	if mn.cards[1].Header.Title.Content != "🔄 重置观察更新" {
		t.Fatalf("第二张应是更新卡, got %q", mn.cards[1].Header.Title.Content)
	}
}

// TestWatchUpdateCooldownBlocksBurst 冷却期内的高频变化不刷屏。
func TestWatchUpdateCooldownBlocksBurst(t *testing.T) {
	p := NewPoller(nil, &mockNotifier{}, time.Second, false, testLogger())
	mn := p.notifier.(*mockNotifier)

	p.handle(context.Background(), withWatch(baseStatus(), "elevated", 40)) // 新观察(1)
	// 紧接着连续抖动：同一 watch 未过冷却 → 只推改变等级前的第一张，其余跳过
	for _, c := range []int{50, 60, 70, 80, 90} {
		p.handle(context.Background(), withWatch(baseStatus(), "elevated", c))
	}
	if len(mn.cards) != 1 {
		t.Fatalf("冷却期内抖动不应刷屏, got %d 张", len(mn.cards))
	}
}

// TestScheduledAnnounceDedupSameID 回归：同一预告 ID 在去重窗口内只推一次——
// 撤回后重新出现（消音→基线已清空→再次确认出现）不应重复推送「📢 预告」。
func TestScheduledAnnounceDedupSameID(t *testing.T) {
	sched := withScheduled(baseStatus(), "sched-1")
	clear := baseStatus()

	p := NewPoller(nil, &mockNotifier{}, time.Second, false, testLogger())
	for _, s := range []*Status{sched, sched, clear, clear, sched, sched} {
		p.handle(context.Background(), s)
	}
	if got := len(p.notifier.(*mockNotifier).cards); got != 1 {
		t.Fatalf("同一预告 ID 24h 内应只推 1 张, got %d 张", got)
	}

	// 去重窗口过后重新出现（撤回→再发布）→ 恢复推送
	for k := range p.notifiedEvents {
		p.notifiedEvents[k] = time.Now().Add(-25 * time.Hour) // 模拟窗口过期
	}
	for _, s := range []*Status{clear, sched, sched} {
		p.handle(context.Background(), s)
	}
	if got := len(p.notifier.(*mockNotifier).cards); got != 2 {
		t.Fatalf("去重窗口过期后应再推 1 张, got %d 张", got)
	}
}

// TestRestoreBaselineNoRepushOnRestart 重启恢复基线：持久化状态里已有的事件
// （lastest_reset / scheduled）恢复后不再当作新事件重复推送。
func TestRestoreBaselineNoRepushOnRestart(t *testing.T) {
	saved := withScheduled(baseStatus(), "sched-1")

	//「重启后」的新 poller：先恢复基线，再轮询同样的状态 → 不应推送
	p := NewPoller(nil, &mockNotifier{}, time.Second, false, testLogger())
	p.RestoreBaseline(saved)
	p.handle(context.Background(), withScheduled(baseStatus(), "sched-1"))
	if len(p.notifier.(*mockNotifier).cards) != 0 {
		t.Fatalf("恢复基线后不应重复推送, got %d 张", len(p.notifier.(*mockNotifier).cards))
	}

	// 真正的新事件（新 ID）仍正常推送
	p.handle(context.Background(), withScheduled(baseStatus(), "sched-2"))
	p.handle(context.Background(), withScheduled(baseStatus(), "sched-2"))
	if len(p.notifier.(*mockNotifier).cards) != 1 {
		t.Fatalf("新预告应正常推送 1 张, got %d 张", len(p.notifier.(*mockNotifier).cards))
	}
}

// TestWatchSignatureDerefsPointer 签名必须解引用指针（防地址进入签名）。
func TestWatchSignatureDerefsPointer(t *testing.T) {
	a, b := 40, 40
	w1 := &Watch{Level: "elevated", ResetChancePercent: &a, ForecastWindow: "24h"}
	w2 := &Watch{Level: "elevated", ResetChancePercent: &b, ForecastWindow: "24h"}
	if watchSignature(w1) != watchSignature(w2) {
		t.Fatal("相同内容的不同指针实例签名必须相等")
	}
	if watchSignature(w1) == "" || watchSignature(&Watch{Level: "elevated"}) == "" {
		t.Fatal("签名不应为空")
	}
	// nil 概率与 0 概率应可区分
	zero := 0
	if watchSignature(&Watch{Level: "elevated"}) == watchSignature(&Watch{Level: "elevated", ResetChancePercent: &zero}) {
		t.Fatal("nil 与 0 概率签名应不同")
	}
}
