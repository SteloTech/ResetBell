package bot

import "github.com/SteloTech/ResetBell/internal/feishu"

type choice struct{ label, action string }

// Give each selector the full line on narrow screens.
func dropdown(c *feishu.Card, name, placeholder string, options ...choice) {
	el := feishu.CardElement{Tag: "select_static", Name: name, ButtonWidth: "fill",
		Placeholder: &feishu.CardText{Tag: "plain_text", Content: placeholder},
		Behaviors:   []feishu.ButtonBehavior{{Type: "callback", Value: map[string]any{"action": name}}}}
	for _, opt := range options {
		el.Options = append(el.Options, feishu.SelectOption{Text: feishu.CardText{Tag: "plain_text", Content: opt.label}, Value: opt.action})
	}
	c.Body.Elements = append(c.Body.Elements, el)
}
