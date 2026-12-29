package bot

import (
	"strings"
	"testing"
	"time"

	"github.com/SteloTech/ResetBell/internal/resets"
)

func TestGroupSnapshotStatic(t *testing.T) {
	b := newTestBot(newFakeStore())
	now := time.Now()
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{
		ID: "1", ScheduledFor: now.Add(25*time.Hour + 3*time.Minute + 30*time.Second),
		Text: "reset by tomorrow", Source: resets.Source{URL: "https://x.com/example/status/1"},
	}
	b.SaveResetsStatus(s)
	b.CodexHealth(nil)
	b.put(agKey, agState{Checked: now, Next: &upcoming{At: now.Add(-33*time.Minute - 10*time.Second)}})
	b.put("history:claude", history{Checked: now, Rows: []event{{At: now, Kind: "预告", Link: "https://x.com/example/status/2"}}})
	card := b.groupSnapshot("")
	raw, err := card.JSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Codex", "Antigravity", "Claude", "查询时间", "预计还有 **1 天 1 小时 3 分钟**", " 前", "来源(X.com)", "已超出预计时间 **33 分钟**", "等待确认", "具体时间待确认"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("missing %s: %s", want, raw)
		}
	}
	for _, unwanted := range []string{"column_set", "最近刷新", "已失效", "每小时更新"} {
		if strings.Contains(raw, unwanted) {
			t.Fatal(raw)
		}
	}
	if card.OnSent != nil || len(b.clocks()) != 0 {
		t.Fatal("group snapshot registered a clock")
	}
	one := b.groupSnapshot("codex")
	body, _ := one.JSON()
	if one.OnSent != nil || !strings.Contains(body, "Codex") || strings.Contains(body, "Antigravity") || strings.Contains(body, "Claude") {
		t.Fatal(body)
	}
}

func TestGroupSnapshotOnlyUpcoming(t *testing.T) {
	b := newTestBot(newFakeStore())
	now := time.Now()
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ID: "1", ScheduledFor: now.Add(-time.Hour)}
	s.Data.LatestReset = &resets.Reset{ID: "2", ResetType: "regular", AnnouncedAt: now.Add(-time.Minute)}
	b.SaveResetsStatus(s)
	b.put(agKey, agState{Checked: now, Next: &upcoming{At: now.Add(-12 * time.Hour)}})
	for _, p := range []string{"codex", "antigravity"} {
		c := b.groupSnapshot(p)
		raw, _ := c.JSON()
		if c.OnSent != nil || !strings.Contains(raw, "暂无公开预告") || strings.Contains(raw, "已重置") || strings.Contains(raw, "等待确认") {
			t.Fatal(raw)
		}
	}
}
