package bot

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/SteloTech/ResetBell/internal/feishu"
)

type notice struct {
	product string
	item    event
}

// Called with b.mu held. Later sources enrich the card without extending the window.
func (b *Bot) enqueue(ctx context.Context, key, p string, e event) {
	if b.pending == nil {
		b.pending = make(map[string]notice)
	}
	if len(b.pending) == 0 {
		time.AfterFunc(b.Window, func() {
			if ctx.Err() != nil {
				return
			}
			if err := b.flush(ctx); err != nil {
				slog.Error("合并卡片发送失败，将在下轮同步重试", "err", err)
			}
		})
	}
	b.pending[key] = notice{p, e}
}

func (b *Bot) flush(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch := b.pending
	b.pending = nil
	if len(batch) == 0 {
		return nil
	}
	var keys []string

	prefs, now := b.prefs(), time.Now()
	allReset := true
	for k, n := range batch {
		if !prefs.allows(n.product, now) || !prefs.allows(n.product, n.item.At) || !n.item.At.After(prefs.ResetSince[n.product]) {
			// Suppressed events must not replay on the next source poll.
			if err := b.st.SetKV("sent:"+k, "suppressed"); err != nil {
				return err
			}
			continue
		}
		keys = append(keys, k)

		allReset = allReset && n.item.Kind == "已重置"
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	var results []string
	seen := map[string]bool{}
	for _, key := range keys {
		n := batch[key]
		result := names[n.product] + " " + n.item.Kind
		if !seen[result] {
			results = append(results, result)
			seen[result] = true
		}
	}
	card := feishu.NewCard(strings.Join(results, "，"), noticeColor(allReset)).WithPreview()
	card.DeliveryKey = strings.Join(keys, "|")
	if client, ok := b.client.(chatClient); ok && prefs.MentionAll {
		for _, k := range keys {
			if batch[k].item.Kind == "已重置" {
				b.mentionReset(ctx, card, client.ChatID(), prefs)
				break
			}
		}
	}

	for _, p := range []string{"codex", "antigravity", "claude"} {
		for _, key := range keys {
			n := batch[key]
			if n.product != p {
				continue
			}
			if len(card.Body.Elements) > 0 {
				card.HR()
			}
			card.Markdown(n.item.summary(names[p]))
			card.MarkdownAligned(n.item.links(), "left", "footnote")
		}
	}

	if err := b.client.SendCard(ctx, card); err != nil {
		return err
	}
	for _, k := range keys {
		if err := b.st.SetKV("sent:"+k, batch[k].item.Site); err != nil {
			return err
		}
	}
	slog.Info("已处理合并通知", "events", keys)
	return nil
}
