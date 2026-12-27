package bot

import (
	"fmt"
	"strings"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"time"
)

func (b *Bot) calendar(day, zone string) *feishu.Card {
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" {
		loc, _ = time.LoadLocation("Asia/Shanghai")
	}
	selected, err := time.ParseInLocation(time.DateOnly, day, loc)
	if err != nil {
		selected = time.Now().In(loc)
	}
	day = selected.Format(time.DateOnly)
	first := selected.AddDate(0, 0, 1-selected.Day())
	last := first.AddDate(0, 1, -1).Day()
	offset := (int(first.Weekday()) + 6) % 7
	c := feishu.NewCard("重置日历 · "+first.Format("2006 年 1 月"), "blue")
	c.Body.Elements = append(c.Body.Elements, feishu.CardElement{Tag: "date_picker", Name: "reset_day", InitialDate: day, ButtonWidth: "fill", Behaviors: []feishu.ButtonBehavior{{Type: "callback", Value: map[string]any{"action": "reset_day"}}}})
	colors := map[int]string{}
	var details []string
	mark := func(at time.Time, p, kind, link, color string) {
		t := at.In(loc)
		if t.Year() != first.Year() || t.Month() != first.Month() {
			return
		}
		if colors[t.Day()] != "blue" {
			colors[t.Day()] = color
		}
		if t.Day() != selected.Day() {
			return
		}
		line := fmt.Sprintf("**%s**　%s · %s", names[p], kind, t.Format("15:04"))
		if link != "" {
			line += "　[原帖](" + link + ")"
		}
		details = append(details, line)
	}
	for _, p := range products {
		if n, _ := b.forecast(p); n != nil && !n.At.IsZero() {
			label := "预计重置"
			if n.Deadline {
				label = "预告截止"
			}
			mark(n.At, p, label, n.URL, "blue")
		}
		h, _ := b.load(p)
		for _, e := range h.Rows {
			if e.Kind == "已重置" {
				mark(e.At, p, "重置公告", e.Link, "green")
			}
		}
	}
	cols := []feishu.CardColumn{}
	for i, w := range []string{"一", "二", "三", "四", "五", "六", "日"} {
		lines := []string{"**" + w + "**"}
		for pos := i; pos < (last+offset+6)/7*7; pos += 7 {
			d := pos - offset + 1
			label := "·"
			if d > 0 && d <= last {
				label = fmt.Sprint(d)
				if d == selected.Day() {
					label = "**" + label + "**"
				}
				if color := colors[d]; color != "" {
					label = "<font color='" + color + "'>" + label + "</font>"
				}
			}
			lines = append(lines, label)
		}
		cols = append(cols, feishu.CardColumn{Tag: "column", Width: "weighted", Weight: 1, Elements: []feishu.CardElement{{Tag: "markdown", TextAlign: "center", TextSize: "normal", Content: strings.Join(lines, "\n")}}})
	}
	c.Body.Elements = append(c.Body.Elements, feishu.CardElement{Tag: "column_set", Columns: cols})
	c.MarkdownAligned("<font color='blue'>●</font> 重置预告　　<font color='green'>●</font> 已重置", "center", "footnote")
	c.HR()
	if len(details) == 0 {
		details = append(details, "暂无公开重置记录或预告")
	}
	c.Markdown("**" + selected.Format("1 月 2 日") + "**　<font color='grey'>" + loc.String() + "</font>\n" + strings.Join(details, "\n"))
	return c
}
