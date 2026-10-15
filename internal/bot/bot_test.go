package bot

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"tibocheck/internal/feishu"
	"tibocheck/internal/store"
)

// fakeStore 内存 KV，实现 engine.Store 接口。
type fakeStore struct {
	kv map[string]string
}

func newFakeStore() *fakeStore { return &fakeStore{kv: map[string]string{}} }

func (f *fakeStore) GetKV(key string) (string, bool, error) {
	v, ok := f.kv[key]
	return v, ok, nil
}

func (f *fakeStore) SetKV(key, value string) error {
	f.kv[key] = value
	return nil
}

func (f *fakeStore) ReminderFiredWithin(string, time.Duration) (bool, error) { return false, nil }
func (f *fakeStore) RecordReminder(string, int64, string) error             { return nil }
func (f *fakeStore) RecordUsage(int64, string, float64) error               { return nil }
func (f *fakeStore) UsageSeries(int64, string, time.Duration, int) ([]store.UsagePoint, error) {
	return nil, nil
}

func newTestBot(st *fakeStore) *Bot {
	// client 传 nil：测试只构建卡片不发送
	return New(nil, nil, st, nil, "test")
}

func TestFmtRelDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{30 * time.Second, "不到 1 分钟"},
		{5 * time.Minute, "5 分钟"},
		{90*time.Minute + 30*time.Second, "1 小时 30 分钟"},
		{4*time.Hour + 46*time.Minute, "4 小时 46 分钟"},
		{6*24*time.Hour + 9*time.Hour + 36*time.Minute, "6 天 9 小时"},
		{-5 * time.Minute, "不到 1 分钟"},
	}
	for _, c := range cases {
		if got := fmtRelDuration(c.d); got != c.want {
			t.Errorf("fmtRelDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestResetsViewNoData(t *testing.T) {
	b := newTestBot(newFakeStore())
	card := b.ResetsView()
	if card.Header.Title.Content != "🛰️ Codex 重置状态" {
		t.Errorf("标题不对: %q", card.Header.Title.Content)
	}
	if len(card.Body.Elements) == 0 {
		t.Fatal("空视图应至少有提示和按钮")
	}
}

func TestResetsViewFullData(t *testing.T) {
	st := newFakeStore()
	b := newTestBot(st)

	now := time.Now().UTC()
	status := map[string]any{
		"data": map[string]any{
			"latest_reset": map[string]any{
				"reset_type":   "regular",
				"announced_at": now.Add(-5 * time.Hour).Format(time.RFC3339),
				"source":       map[string]any{"author": "thsottiaux", "url": "https://x.com/thsottiaux/status/2110618732666257557"},
			},
			"stats": map[string]any{
				"total":              62,
				"days_since_last":    0.2,
				"avg_interval_days":  6.4,
				"last_reset_at":      now.Add(-5*time.Hour - 40*time.Minute).Format(time.RFC3339),
			},
			"active_watch": map[string]any{
				"level":                "strong",
				"reset_chance_percent": 78,
				"forecast_window":      "24-48h",
				"expires_at":           now.Add(2*time.Hour + 31*time.Minute).Format(time.RFC3339),
			},
			"scheduled_reset": map[string]any{
				"reset_type":    "banked",
				"scheduled_for": now.Add(32 * time.Hour).Format(time.RFC3339),
				"text":          "banked reset incoming",
			},
		},
	}
	raw, _ := json.Marshal(status)
	st.kv[resetsStatusKey] = string(raw)

	card := b.ResetsView()
	jsonStr, err := card.JSON()
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}

	// 关键内容断言
	for _, want := range []string{
		"最近重置", "距上次", "平均间隔", "62 次样本",
		"5 小时 40 分钟", "6 天 9 小时",
		"距下次预计重置", "本周期已过",
		"活跃观察", "78%", "2 小时 30 分钟",
		"待执行预告", "1 天 7 小时",
		"column_set", "刷新", "返回菜单",
		"https://codex-resets.com", "https://x.com/thsottiaux/status/2110618732666257557",
		`"text_align":"center"`, "heading-1",
	} {
		if !strings.Contains(jsonStr, want) {
			t.Errorf("卡片缺少 %q", want)
		}
	}
	// 不应再出现小数天，也不应再有进度条
	if strings.Contains(jsonStr, "0.2 天") || strings.Contains(jsonStr, "6.4 天") {
		t.Error("仍存在小数天格式")
	}
	if strings.Contains(jsonStr, "linearProgress") {
		t.Error("进度条已移除，不应再出现")
	}
	// 作者名不应出现
	if strings.Contains(jsonStr, "@thsottiaux") {
		t.Error("作者名应移除")
	}
	// 按钮齐全
	if !strings.Contains(jsonStr, "刷新") || !strings.Contains(jsonStr, "返回菜单") {
		t.Error("缺少按钮")
	}
}

func TestResetsViewOverdue(t *testing.T) {
	st := newFakeStore()
	b := newTestBot(st)

	now := time.Now().UTC()
	status := map[string]any{
		"data": map[string]any{
			"latest_reset": map[string]any{
				"reset_type":   "regular",
				"announced_at": now.Add(-10 * 24 * time.Hour).Format(time.RFC3339),
			},
			"stats": map[string]any{
				"total":             62,
				"avg_interval_days": 6.4,
				"last_reset_at":     now.Add(-10 * 24 * time.Hour).Format(time.RFC3339),
			},
		},
	}
	raw, _ := json.Marshal(status)
	st.kv[resetsStatusKey] = string(raw)

	card := b.ResetsView()
	jsonStr, err := card.JSON()
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if !strings.Contains(jsonStr, "已超期") {
		t.Error("超期状态未提示")
	}
	if !strings.Contains(jsonStr, "10 天 0 小时") {
		t.Errorf("距上次格式不对: %s", jsonStr)
	}
}

func TestMenuCardActions(t *testing.T) {
	b := newTestBot(newFakeStore())
	// 路由覆盖
	for _, action := range []string{"menu", "view_accounts", "view_resets", "refresh_resets"} {
		if _, card := b.HandleCardAction(map[string]any{"action": action}, "msg_1"); card == nil {
			t.Errorf("action %s 未返回卡片", action)
		}
	}
	// 未知动作返回 nil（不更新卡片）
	if _, card := b.HandleCardAction(map[string]any{"action": "nope"}, "msg_1"); card != nil {
		t.Error("未知动作应返回 nil 卡片")
	}
}

func TestSaveAndLoadResetsStatus(t *testing.T) {
	st := newFakeStore()
	b := newTestBot(st)
	if b.loadResetsStatus() != nil {
		t.Fatal("空 store 应返回 nil")
	}
	// 通过 JSON 往返验证
	st.kv[resetsStatusKey] = `{"data":{"stats":{"total":62,"avg_interval_days":6.4}}}`
	got := b.loadResetsStatus()
	if got == nil || got.Data.Stats.Total != 62 {
		t.Fatalf("加载失败: %+v", got)
	}
}

var _ = feishu.NewCard

// TestSettingsView 设置视图：正确渲染开/关状态，含三组分类。
func TestSettingsView(t *testing.T) {
	b := newTestBot(newFakeStore())
	// 未设置时全部默认开启
	card := b.SettingsView()
	j, err := card.JSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"每日摘要", "该用了", "烧太快", "7 天周预算", "新重置已执行", "活跃观察"} {
		if !strings.Contains(j, want) {
			t.Errorf("设置视图缺少 %q", want)
		}
	}
	if strings.Contains(j, "⭕") {
		t.Error("默认应全开，不应有关闭标记")
	}

	// 部分关闭
	b.SetSettings(PushSettings{
		Digest:  false,
		Rules:   map[string]bool{"good_time": false, "burn_fast": true},
		Windows: map[string]bool{"5h": false},
		Resets:  map[string]bool{"watch": false},
	})
	j, err = b.SettingsView().JSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(j, "⭕") {
		t.Error("关闭项应显示 ⭕")
	}
	if !strings.Contains(j, "✅") {
		t.Error("开启项应显示 ✅")
	}
}

// TestMenuCardHasSettingsButton 菜单卡片含推送设置入口（三个按钮一行）。
func TestMenuCardHasSettingsButton(t *testing.T) {
	b := newTestBot(newFakeStore())
	j, err := b.MenuCard().JSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"订阅总览", "Codex 重置", "推送设置", "column_set"} {
		if !strings.Contains(j, want) {
			t.Errorf("菜单卡片缺少 %q", want)
		}
	}
}

// TestSettingsRoute 设置视图路由（按钮 + 文本指令）。
func TestSettingsRoute(t *testing.T) {
	b := newTestBot(newFakeStore())
	if _, card := b.HandleCardAction(map[string]any{"action": "view_settings"}, "m1"); card == nil {
		t.Error("view_settings 应返回卡片")
	}
}
