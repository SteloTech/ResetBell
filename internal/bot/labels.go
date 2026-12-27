package bot

import (
	"fmt"
	"time"
)

func statusLabel(state string) string {
	color := "neutral"
	switch state {
	case "正常", "已开启":
		color = "green"
	case "失败":
		color = "red"
	case "过期":
		color = "orange"
	}
	return fmt.Sprintf("<text_tag color='%s'>%s</text_tag>", color, state)
}

func (b *Bot) icon(p string) string {
	if src, ok := b.client.(interface{ IconKey(string) string }); ok {
		return src.IconKey(p)
	}
	return ""
}

func sourceLine(site string, check sourceCheck, now time.Time) string {
	if check.At.IsZero() {
		return statusLabel("待同步") + " " + site
	}
	state := "正常"
	if !check.OK {
		state = "失败"
	} else if now.Sub(check.At) > 15*time.Minute {
		state = "过期"
	}
	stamp := fmt.Sprintf("<local_datetime millisecond='%d' format_type='time'></local_datetime>", check.At.UnixMilli())
	if state != "正常" {
		stamp = localDateTime(check.At)
	}
	return statusLabel(state) + " " + site + "  " + stamp
}
