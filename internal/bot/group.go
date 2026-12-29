package bot

import (
	"context"
	"strings"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
)

type groupClient interface {
	GroupAdmin(context.Context, string, string) (bool, error)
	CanMentionAll(context.Context, string) (bool, error)
}

func (b *Bot) groupView(chat string, value map[string]any, zone string, actor []string) (string, *feishu.Card) {
	a, _ := value["action"].(string)
	switch a {
	case "menu":
		return "", b.groupSnapshot("")
	case "view_resets", "refresh_resets":
		return "", b.groupSnapshot("codex")
	case "codex", "antigravity", "claude":
		return "", b.groupSnapshot(a)
	case "guide":
		c := feishu.NewCard("群聊帮助", "blue")
		c.Markdown("@机器人 发送「重置」查看当前状态，发送「历史」查看记录。群内查询不会自动刷新。\n\n群主或管理员可发送「订阅」选择平台，发送「取消订阅」关闭本群通知。")
		c.Markdown("[ResetBell 源码](https://github.com/SteloTech/ResetBell) · AGPL-3.0 · LynnGuo666")
		return "", back(c)
	case "settings":
		return "", back(b.groupSettings(chat))
	}
	if !strings.HasPrefix(a, "pref_") {
		return b.view(chat, value, zone)
	}
	client, ok := b.client.(groupClient)
	if !ok || len(actor) != 1 || actor[0] == "" {
		return "无法验证群管理员身份", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	admin, err := client.GroupAdmin(ctx, chat, actor[0])
	if err != nil {
		return "群身份验证失败，请检查查看群信息权限", nil
	}
	if !admin {
		return "仅群主或管理员可修改群通知", nil
	}
	if a == "pref_atall_on" {
		allowed, err := client.CanMentionAll(ctx, chat)
		if err != nil || !allowed {
			return "当前无法 @所有人，请检查群权限", nil
		}
	}
	toast, c := b.savePreference(chat, a, zone, true)
	if c == nil {
		return toast, nil
	}
	return toast, back(b.groupSettings(chat))
}

func (b *Bot) groupSettings(chat string) *feishu.Card {
	var p preferences
	if b.owner(chat) {
		p = b.prefs()
	} else {
		all, err := b.subscribers()
		if err != nil {
			return feishu.NewCard("无法读取群通知设置", "grey")
		}
		p = guestPrefs(all, chat)
	}
	c := settingsCard(p)
	c.Header.Title.Content = "群通知设置"
	label := "关闭"
	if p.MentionAll {
		label = "已开启"
	}
	dropdown(c, "more_menu", "重置确认时 @所有人 · "+label, choice{"开启 @所有人", "pref_atall_on"}, choice{"关闭 @所有人", "pref_atall_off"})
	c.MarkdownAligned("仅群主或管理员可修改。预告和提前提醒不会 @所有人。", "left", "footnote")
	return c
}

func (b *Bot) mentionReset(ctx context.Context, c *feishu.Card, chat string, p preferences) {
	if !p.MentionAll || chat == "" {
		return
	}
	if _, group, err := b.st.GetKV("group:" + chat); err != nil || !group {
		return
	}
	client, ok := b.client.(groupClient)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if allowed, err := client.CanMentionAll(ctx, chat); err == nil && allowed {
		c.Markdown("<at id=all></at>")
	}
}
