package bot

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
)

// groupSnapshot never registers an OnSent callback. Old group messages keep
// the values observed at query time even when a new forecast arrives.
func (b *Bot) groupSnapshot(product string) *feishu.Card {
	title := "下次重置"
	if product != "" {
		title = names[product] + " · " + title
	}
	c := feishu.NewCard(title, "blue")
	now := time.Now()
	for _, p := range products {
		if product != "" && p != product {
			continue
		}
		if len(c.Body.Elements) > 0 {
			c.HR()
		}
		var timer clockTimer
		n, msg, stale := b.clockForecast(p, &timer, now)
		if !timer.Confirmed.IsZero() || timer.presumed(now) {
			n, msg = nil, "暂无公开预告"
		}
		label := "**" + names[p] + "**　"
		icon := b.icon(p)
		if n == nil {
			c.ProductLine(label+statusLabel(msg), icon)
			continue
		}
		if n.At.IsZero() {
			c.ProductLine(label+"<text_tag color='blue'>重置预告</text_tag>\n具体时间待确认", icon)
		} else {
			when := localDateTime(n.At)
			if n.Deadline {
				when += " 前"
			}
			if n.At.After(now) {
				c.ProductLine(label+"<text_tag color='blue'>重置预告</text_tag>\n"+when+"\n预计还有 **"+snapshotDuration(n.At.Sub(now))+"**", icon)
			} else {
				c.ProductLine(label+"<text_tag color='orange'>等待确认</text_tag>\n预计时间 "+when+"\n已超出预计时间 **"+snapshotDuration(now.Sub(n.At))+"**", icon)
			}
		}
		if u, err := url.Parse(n.URL); err == nil && u.Scheme == "https" && u.Hostname() != "" {
			host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
			if host == "x.com" || host == "twitter.com" || host == "mobile.twitter.com" {
				host = "X.com"
			}
			c.MarkdownAligned("[来源("+host+")]("+u.String()+")", "left", "footnote")
		}
		if stale {
			c.MarkdownAligned("数据源异常，暂时无法核实重置状态", "left", "footnote")
		}
	}
	c.MarkdownAligned("查询时间 "+localDateTime(now), "left", "footnote")
	return c
}

func snapshotDuration(d time.Duration) string {
	if d >= 24*time.Hour {
		return fmt.Sprintf("%s %d 分钟", fmtRelDuration(d), int(d.Minutes())%60)
	}
	return fmtRelDuration(d)
}
