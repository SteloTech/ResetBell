package bot

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
	"github.com/SteloTech/ResetBell/internal/store"
	"time"
)

type recorder struct {
	cards []*feishu.Card
	fail  bool
}

func (r *recorder) SendCard(_ context.Context, c *feishu.Card) error {
	if r.fail {
		return errors.New("offline")
	}
	r.cards = append(r.cards, c)
	return nil
}
func TestDelivery(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir() + "/db"
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	b := New(r, st)
	old := event{At: time.Now().Add(-time.Hour), Kind: "已重置", Link: "https://x.com/test/status/1"}
	if err = b.merge(ctx, "codex", []event{old}, true); err != nil || len(r.cards) != 0 {
		t.Fatal(err)
	}
	e := old
	e.At = time.Now()
	e.Link = "https://twitter.com/Test/status/2?s=123"
	alt := e
	alt.Link = "https://x.com/test/status/2"
	var wg sync.WaitGroup
	for _, v := range []event{e, alt, e, alt} {
		wg.Go(func() {
			if err := b.merge(ctx, "codex", []event{v}, true); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(r.cards) != 1 {
		t.Fatalf("sent %d", len(r.cards))
	}
	st.Close()
	st, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	b = New(r, st)
	if err = b.SendCard(ctx, &feishu.Card{DeliveryKey: "reset:2"}); err != nil || len(r.cards) != 1 {
		t.Fatal("duplicate after restart")
	}
	e.Kind = "预告"
	r.fail = true
	if b.merge(ctx, "codex", []event{e}, true) == nil {
		t.Fatal("expected send error")
	}
	r.fail = false
	if err = b.merge(ctx, "codex", []event{e}, true); err != nil || len(r.cards) != 2 {
		t.Fatal("retry failed")
	}
}
func TestFeedTypes(t *testing.T) {
	for _, tc := range []struct {
		p    string
		idx  int
		body string
	}{
		{"claude", 0, `<rss><channel><item><guid>claude:banked:2026-12-21:https://x.com/test/status/123</guid><pubDate>Mon, 21 Dec 2026 19:45:12 GMT</pubDate></item></channel></rss>`},
		{"claude", 1, `{"provider":"claude","entries":[{"label":"Banked reset","at":"2026-12-21T19:45:12Z","source":"https://twitter.com/test/status/123"}]}`},
		{"antigravity", 1, `{"resets":[{"type":"regular","timestamp":"2026-12-21T19:45:12Z","url":"https://x.com/test/status/123"}]}`},
	} {
		rows, err := sources(tc.p)[tc.idx].parse(strings.NewReader(tc.body))
		if err != nil || len(rows) != 1 || rows[0].key() != "reset:123" {
			t.Fatal(rows, err)
		}
	}
}
func TestLiveFeeds(t *testing.T) {
	if os.Getenv("TIBO_LIVE") != "1" {
		t.Skip()
	}
	for p := range names {
		t.Run(p, func(t *testing.T) {
			t.Parallel()
			seen := map[string]int{}
			for _, s := range sources(p) {
				start := time.Now()
				rows, err := s.read(context.Background())
				if err != nil {
					t.Error(s.site, err)
					continue
				}
				t.Log(s.site, len(rows), time.Since(start), rows[0].key(), rows[0].At)
				for _, e := range rows {
					seen[e.key()]++
				}
			}
			n := 0
			for _, v := range seen {
				if v > 1 {
					n++
				}
			}
			t.Log("overlap", n)
			if p == "codex" {
				s, err := resets.NewClient("https://codex-resets.com").GetStatus(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				t.Log("primary", s.Data.LatestReset.ID)
			}
		})
	}
}

type queryRecorder struct {
	recorder
	target string
}

func (r *queryRecorder) ChatID() string { return "bound" }
func (r *queryRecorder) ReplyChat(ctx context.Context, c *feishu.Card, id string) error {
	r.target = id
	return r.SendCard(ctx, c)
}
func TestQueryIsolation(t *testing.T) {
	r := &queryRecorder{}
	b := New(r, newFakeStore())
	for _, tc := range []struct{ id, kind, want string }{{"other", "p2p", "other"}, {"bound", "p2p", "bound"}, {"another", "p2p", "another"}, {"other", "group", ""}, {"bound", "group", "bound"}, {"", "p2p", ""}} {
		r.cards = nil
		r.target = ""
		if err := b.HandleMessage(context.Background(), tc.id, tc.kind, "重置", "m1"); err != nil {
			t.Fatal(err)
		}
		if r.target != tc.want || (tc.want == "" && len(r.cards) != 0) || (tc.want != "" && (len(r.cards) != 1 || r.cards[0].DeliveryKey != "query:m1")) {
			t.Fatal(tc, r.target)
		}
	}
}
func TestQueries(t *testing.T) {
	r := &queryRecorder{}
	b := New(r, newFakeStore())
	for cmd, want := range map[string]string{"重置": "下次重置", "Antigravity重置": "Antigravity", "/claude": "Claude", "T 波": "Codex", "预告": "下次重置", "下一次重置": "下次重置"} {
		if err := b.HandleMessage(context.Background(), "other", "p2p", cmd, ""); err != nil {
			t.Fatal(err)
		}
		if len(r.cards) != 1 || !strings.Contains(r.cards[0].Header.Title.Content, want) {
			t.Fatalf("wrong card for %s", cmd)
		}
		r.cards = nil
	}
	for _, cmd := range []string{" "} {
		_ = b.HandleMessage(context.Background(), "other", "p2p", cmd, "")
	}
	if len(r.cards) != 0 {
		t.Fatal("unexpected card")
	}
}

func TestCombinedCard(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &recorder{}
	b := New(r, newFakeStore())
	b.Window = time.Hour
	for p := range names {
		raw, _ := json.Marshal(history{Since: time.Now().Add(-time.Hour)})
		b.st.SetKV("history:"+p, string(raw))
		e := event{At: time.Now(), Kind: "已重置", Link: "https://x.com/test/status/123"}
		for range 2 {
			if err := b.merge(ctx, p, []event{e}, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := b.SendCard(ctx, &feishu.Card{DeliveryKey: "reset:123"}); err != nil || len(r.cards) != 0 {
		t.Fatal("early delivery")
	}
	if err := b.flush(ctx); err != nil || len(r.cards) != 1 {
		t.Fatal(err)
	}
	body, _ := r.cards[0].JSON()
	for p, name := range names {
		if !strings.Contains(body, name) {
			t.Fatal(name)
		}
		if err := b.merge(ctx, p, nil, true); err != nil {
			t.Fatal(err)
		}
	}
	if len(b.pending) != 0 {
		t.Fatal("duplicate")
	}
}

func TestSamePostResetAndSchedule(t *testing.T) {
	st := newFakeStore()
	b := newTestBot(st)
	s := &resets.Status{}
	when := time.Now().Add(4 * time.Hour)
	s.Data.LatestReset = &resets.Reset{ID: "123", AnnouncedAt: time.Now()}
	s.Data.ScheduledReset = &resets.Scheduled{ID: "123", ScheduledFor: when}
	b.SaveResetsStatus(s)
	if err := b.merge(context.Background(), "codex", []event{{At: time.Now(), Link: "https://x.com/example/status/123", Kind: "已重置"}}, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*feishu.Card{b.MenuCard(), b.next("codex")} {
		raw, _ := c.JSON()
		if !strings.Contains(c.Body.Elements[0].Content, localDateTime(when)) || strings.Contains(raw, "已重置") {
			t.Error("expected only the upcoming schedule")
		}
	}
}

func TestNextOnly(t *testing.T) {
	b := newTestBot(newFakeStore())
	b.Executed = false
	ctx := context.Background()
	for _, p := range []string{"claude", "codex", "antigravity"} {
		if err := b.merge(ctx, p, []event{{At: time.Now().Add(-time.Hour), Kind: "已重置", Link: "https://x.com/test/status/456"}}, true); err != nil {
			t.Fatal(err)
		}
	}
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: time.Now().Add(time.Hour), Text: "landing tomorrow by 4pm PST"}
	b.SaveResetsStatus(s)
	raw, _ := b.MenuCard().JSON()
	if !strings.Contains(raw, "前") || !strings.Contains(raw, "暂无公开预告") || strings.Contains(raw, "已重置") {
		t.Fatal(raw)
	}
	s.Data.ScheduledReset.ScheduledFor = time.Now().Add(-time.Hour)
	b.SaveResetsStatus(s)
	raw, _ = b.MenuCard().JSON()
	if !strings.Contains(raw, "等待确认") || !strings.Contains(raw, "已超出") || strings.Contains(raw, "距离预告截止") {
		t.Fatal(raw)
	}
}

type clockRecorder struct{ updates int }

func (r *clockRecorder) UpdateCard(context.Context, string, *feishu.Card) error {
	r.updates++
	return nil
}
func TestCountdown(t *testing.T) {
	st := newFakeStore()
	b := newTestBot(st)
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: time.Now().Add(19*time.Hour + 5*time.Minute)}
	b.SaveResetsStatus(s)
	c := b.MenuCard()
	raw, _ := c.JSON()
	for _, str := range []string{"**19**", "**05**", "分钟", "weighted"} {
		if !strings.Contains(raw, str) {
			t.Fatal(str)
		}
	}
	c.OnSent("chat", "test")
	b = newTestBot(st)
	r := &clockRecorder{}
	b.tick(context.Background(), r)
	if r.updates != 1 {
		t.Fatal("missing patch")
	}
	b.TrackView("chat", "test", b.recent("codex"))
	b.tick(context.Background(), r)
	if r.updates != 1 {
		t.Fatal("history overwritten")
	}
}

func TestHistoryMenu(t *testing.T) {
	b := newTestBot(newFakeStore())
	for _, card := range []*feishu.Card{b.recent("codex")} {
		raw, _ := card.JSON()
		if strings.Count(raw, `"tag":"select_static"`) != 1 || strings.Count(raw, `"tag":"button"`) != 0 {
			t.Fatal(raw)
		}
		for p, n := range names {
			_, v := b.HandleCardAction(map[string]any{"action": "history_" + p}, "")
			if v == nil || !strings.Contains(v.Header.Title.Content, n) {
				t.Fatal(p)
			}
		}
	}
}

func TestLocalizedClock(t *testing.T) {
	b := newTestBot(newFakeStore())
	s := &resets.Status{}
	when := time.Date(2035, 1, 1, 0, 30, 0, 0, time.UTC)
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: when}
	b.SaveResetsStatus(s)
	card := b.MenuCard()
	if card.Header.Subtitle != nil {
		t.Fatal("unexpected subtitle")
	}
	var text string
	for _, el := range card.Body.Elements {
		text += el.Content
	}
	if strings.Count(text, "<local_datetime ") != 4 || !strings.Contains(text, "最近刷新 <local_datetime") || strings.Contains(text, "北京时间") || strings.Contains(text, "每分钟更新") || strings.Contains(text, "可能提前重置") {
		t.Fatal(text)
	}
	if localDateTime(when) != localDateTime(when.In(time.FixedZone("PST", -8*3600))) {
		t.Fatal("timestamp depends on server timezone")
	}
}

func TestMobileSourceBelowClock(t *testing.T) {
	b := newTestBot(newFakeStore())
	s := &resets.Status{}
	at := time.Now().Add(time.Hour)
	link := "https://x.com/test/status/123"
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: at, Text: "by 4pm", Source: resets.Source{URL: link}}
	b.SaveResetsStatus(s)
	for _, c := range []*feishu.Card{b.MenuCard(), b.next("codex")} {
		el := c.Body.Elements
		if len(el) < 3 || !strings.HasSuffix(el[0].Content, "\n"+localDateTime(at)+" 前") || el[1].Tag != "column_set" || el[2].Content != "[来源(X.com)]("+link+")" {
			t.Fatal(el)
		}
	}
}

func TestChatMenu(t *testing.T) {
	r := &recorder{}
	b := New(r, newFakeStore())
	for _, key := range []string{"next", "calendar", "history", "forecast", "stats", "accuracy", "news", "sources", "settings"} {
		c := b.ChatMenu("tibo_" + key)
		if c == nil || len(c.Body.Elements) == 0 {
			t.Fatal(key)
		}
		if _, err := c.JSON(); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	b.ChangePreference("pref_codex", "")
	if b.allow("codex", now) {
		t.Fatal("muted")
	}
	b.ChangePreference("pref_codex", "")
	b.ChangePreference("pref_quiet", "Asia/Shanghai")
	if b.allow("claude", time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)) {
		t.Fatal("quiet")
	}
	b.ChangePreference("pref_quiet", "")
	b.ChangePreference("pref_15", "")
	s := &resets.Status{}
	s.Data.ScheduledReset = &resets.Scheduled{ScheduledFor: now.Add(time.Minute * 10)}
	b.SaveResetsStatus(s)
	for range 2 {
		b.remind(context.Background(), now)
	}
	if len(r.cards) != 1 {
		t.Fatalf("got %d reminders", len(r.cards))
	}
}

func TestMobileMenus(t *testing.T) {
	b := newTestBot(newFakeStore())
	for key := range titles {
		c := b.ChatMenu("tibo_" + key)
		count := 0
		for _, el := range c.Body.Elements {
			if el.Tag == "button" || (el.Tag == "column_set" && key != "calendar") {
				t.Fatalf("%s contains buttons", key)
			}
			if el.Tag != "select_static" {
				continue
			}
			count++
			if el.ButtonWidth != "fill" {
				t.Fatal("selector width")
			}
			for _, o := range el.Options {
				if strings.HasPrefix(o.Value, "pref_") {
					_, updated := b.ChangePreference(o.Value, "Asia/Shanghai")
					if updated == nil {
						t.Fatal(o.Value)
					}
					before := b.prefs()
					b.ChangePreference(o.Value, "Asia/Shanghai")
					x, _ := json.Marshal(before)
					y, _ := json.Marshal(b.prefs())
					if string(x) != string(y) {
						t.Fatal("duplicate selection", o.Value)
					}
				} else if _, updated := b.HandleCardAction(map[string]any{"action": o.Value}, "id"); updated == nil {
					t.Fatal(o.Value)
				}
			}
		}
		if count != (map[string]int{"history": 1, "settings": 3})[key] {
			t.Fatalf("%s: unexpected selectors %d", key, count)
		}
	}
}

func TestResetCalendar(t *testing.T) {
	b := newTestBot(newFakeStore())
	at := time.Date(2024, 2, 29, 19, 0, 0, 0, time.UTC)
	if err := b.merge(context.Background(), "claude", []event{{At: at, Kind: "已重置", Link: "https://x.com/test/status/12"}}, false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ day, zone, want string }{{"2024-02-29", "UTC", "19:00"}, {"2024-03-01", "Asia/Shanghai", "03:00"}, {"2024-02-29", "Asia/Shanghai", "暂无公开"}} {
		_, c := b.HandleCardAction(map[string]any{"action": "reset_day", "date": tc.day, "zone": tc.zone}, "msg")
		el := c.Body.Elements
		if el[0].Tag != "date_picker" || el[0].InitialDate != tc.day || !strings.Contains(el[4].Content, tc.want) {
			t.Fatal(tc)
		}
		if len(el) != 5 || strings.Count(el[2].Content, "●") != 2 || !strings.Contains(el[2].Content, "已重置") {
			t.Fatal("calendar legend or footer")
		}
		if len(el[1].Columns.([]feishu.CardColumn)) != 7 {
			t.Fatal("week")
		}
	}
}

func TestStatusLabels(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		check sourceCheck
		color string
		dates int
	}{
		{sourceCheck{}, "neutral", 0}, {sourceCheck{now, true}, "green", 1}, {sourceCheck{now, false}, "red", 2}, {sourceCheck{now.Add(-time.Hour), true}, "orange", 2},
	} {
		line := sourceLine("Test", tc.check, now)
		if !strings.Contains(line, "<text_tag color='"+tc.color+"'") || strings.Count(line, "<local_datetime") != tc.dates {
			t.Fatal(line)
		}
	}
	b := newTestBot(newFakeStore())
	_, c := b.ChangePreference("pref_off_codex", "")
	line := c.Body.Elements[0].Content
	if strings.Count(line, "已开启") != 2 || !strings.Contains(line, "已关闭</text_tag>  Codex") {
		t.Fatal(line)
	}
}

func TestNotificationAndLiveQuery(t *testing.T) {
	b := newTestBot(newFakeStore())
	at := time.Now().Add(time.Hour)
	source := resets.Source{URL: "https://x.com/example/status/123"}
	s := &resets.Status{}
	s.Data.LatestReset = &resets.Reset{ID: "123", ResetType: "regular", Source: source, Text: "Mostly propagated. Second reset landing tomorrow by 4pm PST."}
	s.Data.ScheduledReset = &resets.Scheduled{ID: "123", Source: source, ScheduledFor: at, Text: s.Data.LatestReset.Text}
	b.SaveResetsStatus(s)
	n, _ := b.forecast("codex")
	c := b.notice("codex", n)
	if c.Header.Template != "orange" || c.OnSent != nil || !strings.Contains(c.Body.Elements[0].Content, "第一轮已基本生效") || !strings.Contains(c.Body.Elements[0].Content, " 前重置") {
		t.Fatal(c)
	}
	if q := b.MenuCard(); q.OnSent == nil || q.Header.Template != "blue" || q.Header.Title.Content != "下次重置" {
		t.Fatal("missing live countdown")
	}
	if noticeColor(true) != "green" {
		t.Fatal("completion color")
	}
}

func TestPushPreview(t *testing.T) {
	b := newTestBot(newFakeStore())
	n := &upcoming{At: time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC), Deadline: true, URL: "https://x.com/test/status/123"}
	s := &resets.Status{}
	s.Data.LatestReset = &resets.Reset{ID: "123", ResetType: "regular", Text: "Mostly propagated. Second reset landing tomorrow by 4pm PST."}
	b.SaveResetsStatus(s)
	c := b.notice("codex", n)
	if c.Header.Title.Content != "Codex：预计 12.27 8:00 前重置" || c.Config.Summary == nil || c.Config.Summary.Content != c.Header.Title.Content {
		t.Fatal(c.Header.Title, c.Config.Summary)
	}
	raw, _ := c.JSON()
	if !strings.Contains(raw, `"summary":{"content":"Codex：预计 12.27 8:00 前重置"}`) {
		t.Fatal(raw)
	}
	n.Deadline = false
	if got := b.notice("codex", n).Config.Summary.Content; got != "Codex：预计 12.27 8:00 重置" {
		t.Fatal(got)
	}

	b.RememberPreviewZone("America/Los_Angeles")
	b.RememberPreviewZone("")
	b.RememberPreviewZone("bad/zone")
	if got := b.notice("codex", n).Config.Summary.Content; got != "Codex：预计 12.26 16:00 重置" {
		t.Fatal(got)
	}
	n.At = time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	if got := b.notice("codex", n).Config.Summary.Content; got != "Codex：预计 06.30 17:00 重置" {
		t.Fatal(got)
	}
}
