package bot

import (
	"context"
	"github.com/SteloTech/ResetBell/internal/feishu"
	"strings"
	"sync"
	"time"
)

type chatClient interface {
	ChatID() string
	ReplyChat(context.Context, *feishu.Card, string) error
}
type menuGuard struct {
	sync.Mutex
	recent map[string]time.Time
}

func navigation() *feishu.Card {
	c := feishu.NewCard("AI 重置通知", "blue")
	c.Markdown("查看 Codex、Antigravity 和 Claude 的公开重置预告，按平台订阅提醒。")
	c.Button("下次重置", "primary", "menu", nil)
	c.Body.Elements[len(c.Body.Elements)-1].ButtonWidth = "fill"
	dropdown(c, "analysis_menu", "数据分析", choice{"多源预测", "forecast"}, choice{"重置日历", "calendar"}, choice{"历史规律", "stats"}, choice{"预测准确率", "accuracy"}, choice{"历史记录", "history"})
	dropdown(c, "more_menu", "更多功能", choice{"官方动态", "news"}, choice{"提醒设置", "settings"}, choice{"数据源状态", "sources"}, choice{"使用帮助", "guide"})
	c.MarkdownAligned("发送「菜单」可重新打开，发送「订阅」可设置提醒。", "left", "footnote")
	return c
}
func back(c *feishu.Card) *feishu.Card {
	if c != nil {
		c.Navigation = true
		c.Button("返回菜单", "default", "home", nil)
	}
	return c
}

func command(s string) string {
	s = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "/")
	s = strings.ReplaceAll(s, " ", "")
	if s == "?" || s == "？" {
		return "home"
	}
	s = strings.TrimRight(s, "？?！!。")
	switch s {
	case "菜单", "帮助", "menu", "help", "start", "你好", "hi", "hello":
		return "home"
	case "重置", "查询", "重置查询", "查询重置", "什么时候重置", "下次什么时候重置", "状态", "status", "resets", "reset", "今天", "最新", "预告", "下次", "下一次", "下次重置", "下一次重置", "下次重置时间", "重置时间", "next":
		return "menu"
	case "重置日历", "日历", "calendar":
		return "calendar"
	case "历史", "记录", "历史记录", "history":
		return "history"
	case "预测", "多源预测", "forecast":
		return "forecast"
	case "规律", "历史规律", "stats":
		return "stats"
	case "准确率", "预测准确率", "accuracy":
		return "accuracy"
	case "动态", "官方动态", "news":
		return "news"
	case "数据源", "数据源状态", "sources":
		return "sources"
	case "提醒", "提醒设置", "设置", "订阅", "settings", "subscribe":
		return "settings"
	case "取消订阅", "退订", "unsubscribe":
		return "pref_stop"
	}
	s = strings.TrimPrefix(s, "查询")
	for _, suffix := range []string{"什么时候重置", "下次重置", "重置", "预告"} {
		s = strings.TrimSuffix(s, suffix)
	}
	switch s {
	case "ag", "antigravity":
		return "antigravity"
	case "t波", "tibo", "codex":
		return "codex"
	case "claude":
		return "claude"
	}
	return ""
}

func (b *Bot) view(chat string, value map[string]any, zone string) (string, *feishu.Card) {
	a, _ := value["action"].(string)
	switch a {
	case "home":
		return "", navigation()
	case "guide":
		c := feishu.NewCard("使用帮助", "blue")
		c.Markdown("**查询预告**\n发送「重置」查看全部平台，或发送 Codex、AG、Claude 单独查询。\n\n**查看分析**\n发送「日历」「历史」「预测」「准确率」或「动态」。\n\n**管理提醒**\n发送「订阅」选择平台，发送「取消订阅」停止全部推送。倒计时最长保留 48 小时。")
		c.Markdown("[ResetBell 源码](https://github.com/SteloTech/ResetBell) · AGPL-3.0 · LynnGuo666")
		return "", back(c)
	case "settings":
		return "", back(b.personalSettings(chat))
	}
	if strings.HasPrefix(a, "pref_") {
		toast, c := b.changeFor(chat, a, zone)
		return toast, back(c)
	}
	_, c := b.HandleCardAction(value, "")
	if c != nil {
		b.MarkCadence(chat, c)
	}
	return "", back(c)
}
func (b *Bot) Navigate(chat, id string, v map[string]any, zone string, actor ...string) (string, *feishu.Card) {
	if chat == "" {
		return "请在单聊中发送「菜单」", nil
	}
	if _, group, err := b.st.GetKV("group:" + chat); err != nil {
		return "暂时无法验证会话", nil
	} else if group {
		return b.groupView(chat, v, zone, actor)
	}
	toast, c := b.view(chat, v, zone)
	if c != nil {
		b.TrackView(chat, id, c)
	}
	return toast, c
}
func (b *Bot) sendHome(ctx context.Context, client chatClient, chat, key string) error {
	g := &b.guard
	g.Lock()
	now := time.Now()
	if g.recent == nil {
		g.recent = map[string]time.Time{}
	}
	for k, t := range g.recent {
		if now.Sub(t) >= 5*time.Second {
			delete(g.recent, k)
		}
	}
	if _, ok := g.recent[chat]; ok {
		g.Unlock()
		return nil
	}
	g.recent[chat] = now
	g.Unlock()
	c := navigation()
	c.DeliveryKey = key
	err := client.ReplyChat(ctx, c, chat)
	if err != nil {
		g.Lock()
		if g.recent[chat] == now {
			delete(g.recent, chat)
		}
		g.Unlock()
	}
	return err
}
func (b *Bot) Welcome(ctx context.Context, chat string) error {
	client, ok := b.client.(chatClient)
	if !ok || chat == "" || chat == client.ChatID() {
		return nil
	}
	key := "welcome:" + chat
	if _, seen, err := b.st.GetKV(key); err != nil || seen {
		return err
	}
	if err := b.st.SetKV("private:"+chat, "1"); err != nil {
		return err
	}
	if err := b.sendHome(ctx, client, chat, key); err != nil {
		return err
	}
	return b.st.SetKV(key, "1")
}

// A native menu event identifies the user, not the private chat.
func (b *Bot) NativeMenu(key, user string) *feishu.Card {
	var chat string
	b.get("native:"+user, &chat)
	var c *feishu.Card
	if key == "tibo_settings" {
		if chat != "" {
			return back(b.personalSettings(chat))
		}
		c = feishu.NewCard("提醒设置", "blue")
		c.Button("查看我的设置", "primary", "settings", nil)
	} else {
		c = b.ChatMenu(key)
	}
	if c == nil {
		return nil
	}
	sent := c.OnSent
	c.OnSent = func(id, msg string) {
		if !strings.HasPrefix(id, "oc_") {
			return
		}
		b.put("native:"+user, id)
		_ = b.st.SetKV("private:"+id, "1")
		if sent != nil {
			sent(id, msg)
		}
	}
	return c
}
