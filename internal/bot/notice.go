package bot

import (
	"fmt"
	"strings"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"github.com/SteloTech/ResetBell/internal/resets"
	"time"
)

// A notification should still read correctly after its deadline. Live clocks
// belong to the query view, which owns the per-chat refresh lifecycle.
func (b *Bot) notice(p string, n *upcoming) *feishu.Card {
	return b.noticeAt(p, n, b.previewLocation())
}
func (b *Bot) noticeAt(p string, n *upcoming, loc *time.Location) *feishu.Card {
	subject := names[p] + "："
	round := ""
	context := ""
	if p == "codex" {
		if s := b.loadResetsStatus(); s != nil && s.Data.LatestReset != nil {
			r := s.Data.LatestReset
			text := strings.ToLower(r.Text)
			if id := resets.PostID(n.URL, ""); id != "" && id == resets.PostID(r.Source.URL, r.ID) && r.ResetType == "regular" {
				if strings.Contains(text, "second reset") {
					round = "第二轮"
				}
				if strings.Contains(text, "mostly propagated") {
					context = "第一轮已基本生效。"
				}
			}
		}
	}
	title := subject + "已预告重置，时间待定"
	line := context + round + "具体时间尚未公布。"
	if !n.At.IsZero() {
		// Plain-text notification previews cannot render Feishu local_datetime tags.
		at := n.At.In(loc)
		stamp := fmt.Sprintf("%s %d:%02d", at.Format("01.02"), at.Hour(), at.Minute())
		suffix := " "
		if n.Deadline {
			suffix = " 前"
		}
		title = subject + "预计 " + stamp + suffix + "重置"

		line = context + round + "预计在 **" + localDateTime(n.At) + "**" + suffix + "重置。"
	}
	c := feishu.NewCard(title, "orange").WithPreview()
	c.ProductLine(line, b.icon(p))
	if n.URL != "" {
		label := "查看公告"
		if resets.PostID(n.URL, "") != "" {
			label = "来源(X.com)"
		}
		c.MarkdownAligned("["+label+"]("+n.URL+")", "left", "footnote")
	}
	return c
}

func noticeColor(done bool) string {
	if done {
		return "green"
	}
	return "orange"
}

func (b *Bot) previewZoneKey() string {
	if client, ok := b.client.(interface{ ChatID() string }); ok {
		return "preview_zone:" + client.ChatID()
	}
	return "preview_zone"
}

func (b *Bot) RememberPreviewZone(zone string) {
	if zone == "" || zone == "Local" {
		return
	}
	if _, err := time.LoadLocation(zone); err == nil {
		b.put(b.previewZoneKey(), zone)
	}
}

func (b *Bot) previewLocation() *time.Location {
	var zone string
	b.get(b.previewZoneKey(), &zone)
	if zone == "" {
		zone = b.prefs().Zone
	}
	if loc, err := time.LoadLocation(zone); err == nil && zone != "" && zone != "Local" {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}
