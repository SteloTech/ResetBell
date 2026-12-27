package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"strings"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"time"
)

var products = []string{"codex", "antigravity", "claude"}
var titles = map[string]string{"calendar": "重置日历", "history": "历史记录", "stats": "历史规律", "forecast": "多源预测", "accuracy": "预测准确率", "news": "官方动态", "sources": "数据源状态", "settings": "提醒设置"}

func (b *Bot) ChatMenu(key string) *feishu.Card {
	if !strings.HasPrefix(key, "tibo_") {
		return nil
	}
	action := strings.TrimPrefix(key, "tibo_")
	if action == "next" {
		return b.MenuCard()
	}
	if titles[action] == "" {
		return nil
	}
	c := feishu.NewCard(titles[action], "blue")
	switch action {
	case "settings":
		return b.settings()
	case "forecast", "accuracy":
		b.predictions(c, action == "accuracy")
	case "sources":
		b.sourceReport(c)
	case "calendar":
		return b.calendar("", "Asia/Shanghai")
	case "history":
		return b.recent("codex")
	case "stats", "news":
		for i, p := range products {
			if i > 0 {
				c.HR()
			}
			h, _ := b.load(p)
			c.Markdown("**" + names[p] + "**")
			if action == "stats" {
				c.Markdown(patterns(h.Rows))
				continue
			}
			if len(h.Rows) == 0 {
				c.Markdown("暂无可核查的公告")
			}
			for _, e := range h.Rows[:min(3, len(h.Rows))] {
				c.Markdown(localDateTime(e.At) + "　[" + e.Kind + " · 原帖](" + e.Link + ")")
			}
		}
		if action == "stats" {
			c.Note("只统计已完成的公开重置，按公告时间计算。历史间隔不能预测下次时间。")
		}
	}
	if action == "news" || action == "stats" || action == "calendar" {
		c.MarkdownAligned("[Codex Resets](https://codex-resets.com) · [Reset Tracker](https://reset-tracker.com) · [Retro AI Tracker](https://retroaitracker.com) · [Antigravity Resets](https://antigravity-resets.com)", "left", "footnote")
	}
	return c
}
func patterns(rows []event) string {
	var prev time.Time
	var longest, sum time.Duration
	var blocks [4]int
	count, peak := 0, 0
	for _, e := range rows {
		if e.Kind != "已重置" {
			continue
		}
		if !prev.IsZero() {
			gap := prev.Sub(e.At)
			sum += gap
			longest = max(longest, gap)
		}
		k := e.At.UTC().Hour() / 6
		blocks[k]++
		if blocks[k] > blocks[peak] {
			peak = k
		}
		prev = e.At
		count++
	}
	if count < 2 {
		return "样本不足，至少需要两次重置。"
	}
	return fmt.Sprintf("%d 次 · 平均间隔 %.1f 天 · 最长 %.1f 天\n常见时段 %02d:00–%02d:00 UTC（%d 次）", count, sum.Hours()/24/float64(count-1), longest.Hours()/24, peak*6, peak*6+6, blocks[peak])
}
func (b *Bot) put(k string, v any) {
	raw, err := json.Marshal(v)
	if err == nil {
		err = b.st.SetKV(k, string(raw))
	}
	if err != nil {
		slog.Warn("菜单数据保存失败", "err", err)
	}
}
func (b *Bot) get(k string, v any) bool {
	raw, ok, err := b.st.GetKV(k)
	return err == nil && ok && json.Unmarshal([]byte(raw), v) == nil
}

type sourceCheck struct {
	At time.Time
	OK bool
}

func (b *Bot) health(p, site string, err error) {
	b.put("health:"+p+":"+site, sourceCheck{time.Now(), err == nil})
}
func (b *Bot) CodexHealth(err error) { b.health("codex", "Codex Resets", err) }
func (b *Bot) sourceReport(c *feishu.Card) {
	for _, p := range append(products, "models") {
		title := names[p]
		var sites []string
		if p == "models" {
			title = "预测模型"
			sites = []string{"AI Resets", "Reset Radar"}
		} else {
			for _, s := range sources(p) {
				sites = append(sites, s.site)
			}
			if p == "codex" {
				sites = append(sites, "Codex Resets")
			}
			if p == "antigravity" {
				sites = append(sites, "预告接口")
			}
		}
		c.ProductLine("**"+title+"**", b.icon(p))
		var lines []string
		now := time.Now()
		for _, site := range sites {
			var v sourceCheck
			b.get("health:"+p+":"+site, &v)
			lines = append(lines, sourceLine(site, v, now))
		}
		c.Markdown(strings.Join(lines, "\n"))
	}
	c.MarkdownAligned("查询时间 "+localDateTime(time.Now())+" · 仅反映接口状态", "left", "footnote")
}

type modelData struct {
	Provider          string
	AsOf, LastResetAt time.Time
	P24, P48, P72     float64
	Backtest          struct {
		Days            int
		Brier, Baseline float64
	}
}
type radarData struct {
	Available, Stale bool
	Evaluated        time.Time `json:"evaluated_at"`
	Adjusted         struct {
		P24 float64 `json:"probability_24h"`
		P48 float64 `json:"probability_48h"`
	}
}

func fetchModel(ctx context.Context, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 18 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(v)
}
func (b *Bot) refreshModels(ctx context.Context) {
	var data struct{ Forecasts []modelData }
	err := fetchModel(ctx, "https://airesets.dev/forecast.json", &data)
	if err == nil && len(data.Forecasts) == 0 {
		err = fmt.Errorf("empty forecast")
	}
	b.health("models", "AI Resets", err)
	if err == nil {
		b.put("ai_forecasts", data.Forecasts)
	}
	var radar radarData
	err = fetchModel(ctx, "https://www.codexreset-news.com/api/v1/probability", &radar)
	if err == nil && radar.Evaluated.IsZero() {
		err = fmt.Errorf("missing evaluation")
	}
	b.health("models", "Reset Radar", err)
	if err == nil {
		b.put("radar_forecast", radar)
	}
}
func (b *Bot) predictions(c *feishu.Card, accuracy bool) {
	var rows []modelData
	b.get("ai_forecasts", &rows)
	if accuracy {
		c.Markdown("**AI Resets · 24 小时预测回测**\nBrier 分数越低越好。与只用历史平均概率的基准比较。")
	} else {
		c.Markdown("模型概率仅供参考，优先看公开预告。")
	}
	for _, p := range products {
		line := "暂无可用模型"
		for _, m := range rows {
			if m.Provider != p {
				continue
			}
			if accuracy {
				t := m.Backtest
				if t.Days > 0 {
					line = fmt.Sprintf("%d 天 · 模型 %.3f · 基准 %.3f", t.Days, t.Brier, t.Baseline)
				}
			} else {
				h, _ := b.load(p)
				line = fmt.Sprintf("AI Resets · 24h %.0f%% · 48h %.0f%% · 72h %.0f%%\n%s · 历史重置间隔模型", m.P24*100, m.P48*100, m.P72*100, localDateTime(m.AsOf))
				if time.Since(m.AsOf) > 24*time.Hour {
					line = "AI Resets · 预测已过期"
				}
				for _, e := range h.Rows {
					if e.Kind == "已重置" && e.At.After(m.LastResetAt.Add(5*time.Minute)) {
						line = "AI Resets · 未纳入最新重置，暂不展示概率"
						break
					}
				}
			}
		}
		if p == "codex" && !accuracy {
			var r radarData
			if b.get("radar_forecast", &r) {
				if !r.Available || r.Stale || time.Since(r.Evaluated) > 24*time.Hour {
					line += "\nReset Radar · 暂无有效预测"
				} else {
					line += fmt.Sprintf("\nReset Radar · 信号修正模型 · 24h %.0f%% · 48h %.0f%%\n%s", r.Adjusted.P24, r.Adjusted.P48, localDateTime(r.Evaluated))
				}
			}
			if s := b.loadResetsStatus(); s != nil && s.Data.ActiveWatch != nil {
				w := s.Data.ActiveWatch
				if w.ExpiresAt.After(time.Now()) && w.ResetChancePercent != nil {
					line += fmt.Sprintf("\nCodex Resets · %s · %d%%", w.ForecastWindow, *w.ResetChancePercent)
				}
			}
		}
		c.Markdown("**" + names[p] + "**\n" + line)
	}
	if accuracy {
		c.Note("采用来源公布的历史回测。其他站点缺少可比较的回测数据。")
	}
	c.MarkdownAligned("[AI Resets · CC BY 4.0](https://airesets.dev/forecast/) · [Reset Radar](https://www.codexreset-news.com/) · [Codex Resets](https://codex-resets.com/)", "left", "footnote")
}
