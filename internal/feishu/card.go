// Package feishu 封装飞书自建应用 API：token 管理、消息发送、卡片构建。
package feishu

import (
	"encoding/json"
	"fmt"
)

// Card2.0 飞书卡片 JSON 2.0 的极简构建器。
// 文档: https://open.feishu.cn/document/uAjLw4CM/ukzMukzMukzM/feishu-cards/card-json-v2-structure

// Card 飞书卡片 2.0 顶层结构。
type Card struct {
	Schema  string      `json:"schema"`
	Config  CardConfig  `json:"config"`
	Header  *CardHeader `json:"header,omitempty"`
	Body    CardBody    `json:"body"`
}

// CardConfig 卡片行为配置。
type CardConfig struct {
	UpdateMulti bool `json:"update_multi"`
}

// CardHeader 卡片头。
type CardHeader struct {
	Title    CardText `json:"title"`
	Subtitle *CardText `json:"subtitle,omitempty"`
	Template string   `json:"template,omitempty"` // blue|turquoise|green|yellow|orange|red|carmine|violet|purple|indigo|grey
	UdIcon   string   `json:"ud_icon,omitempty"`
}

// CardBody 卡片主体。
type CardBody struct {
	Elements []CardElement `json:"elements"`
}

// CardText 文本内容（plain_text 或 lark_md）。
type CardText struct {
	Tag     string `json:"tag"`              // plain_text | lark_md
	Content string `json:"content"`
}

// CardElement 卡片元素（以 tag 区分）。
type CardElement struct {
	Tag string `json:"tag"`

	// markdown
	Content string `json:"content,omitempty"`

	// hr: 无字段

	// note
	Elements []CardText `json:"elements,omitempty"`

	// column_set
	FlexMode string        `json:"flex_mode,omitempty"` // bisect|trisect|custom
	Columns  []CardColumn  `json:"columns,omitempty"`
}

// CardColumn column_set 中的列。
type CardColumn struct {
	Tag      string        `json:"tag"` // column
	Width    string        `json:"width,omitempty"`
	Weight   int           `json:"weight,omitempty"`
	Elements []CardElement `json:"elements"`
}

// NewCard 创建一张卡片。
func NewCard(title string, template string) *Card {
	return &Card{
		Schema: "2.0",
		Config: CardConfig{UpdateMulti: true},
		Header: &CardHeader{
			Title:    CardText{Tag: "plain_text", Content: title},
			Template: template,
		},
		Body: CardBody{Elements: nil},
	}
}

// Subtitle 设置副标题。
func (c *Card) Subtitle(text string) *Card {
	if c.Header == nil {
		c.Header = &CardHeader{}
	}
	c.Header.Subtitle = &CardText{Tag: "plain_text", Content: text}
	return c
}

// Markdown 追加一个 markdown 元素。
func (c *Card) Markdown(text string) *Card {
	c.Body.Elements = append(c.Body.Elements, CardElement{
		Tag:     "markdown",
		Content: text,
	})
	return c
}

// HR 追加分隔线。
func (c *Card) HR() *Card {
	c.Body.Elements = append(c.Body.Elements, CardElement{Tag: "hr"})
	return c
}

// Note 追加备注（灰色小字）。
func (c *Card) Note(text string) *Card {
	c.Body.Elements = append(c.Body.Elements, CardElement{
		Tag:      "note",
		Elements: []CardText{{Tag: "plain_text", Content: text}},
	})
	return c
}

// JSON 序列化为发送用的 JSON 字符串。
func (c *Card) JSON() (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("marshal card: %w", err)
	}
	return string(b), nil
}
