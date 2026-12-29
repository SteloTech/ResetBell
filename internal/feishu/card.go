// Package feishu 封装飞书自建应用 API：token 管理、消息发送、卡片构建。
package feishu

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Card2.0 飞书卡片 JSON 2.0 的极简构建器。
// 文档: https://open.feishu.cn/document/uAjLw4CM/ukzMukzMukzM/feishu-cards/card-json-v2-structure

// Card 飞书卡片 2.0 顶层结构。
type Card struct {
	Navigation  bool                 `json:"-"`
	OnSent      func(string, string) `json:"-"`
	DeliveryKey string               `json:"-"`
	Schema      string               `json:"schema"`
	Config      CardConfig           `json:"config"`
	Header      *CardHeader          `json:"header,omitempty"`
	Body        CardBody             `json:"body"`
}

// CardConfig 卡片行为配置。
type CardSummary struct {
	Content string `json:"content"`
}

func (c *Card) WithPreview() *Card {
	c.Config.Summary = &CardSummary{Content: c.Header.Title.Content}
	return c
}

type CardConfig struct {
	Summary     *CardSummary `json:"summary,omitempty"`
	UpdateMulti bool         `json:"update_multi"`
}

// CardHeader 卡片头。
type CardHeader struct {
	Title       CardText        `json:"title"`
	Subtitle    *CardText       `json:"subtitle,omitempty"`
	Template    string          `json:"template,omitempty"` // blue|turquoise|green|yellow|orange|red|carmine|violet|purple|indigo|grey
	TextTagList []HeaderTextTag `json:"text_tag_list,omitempty"`
	Icon        *CardHeaderIcon `json:"icon,omitempty"`
}

// HeaderTextTag 标题后缀标签。
type HeaderTextTag struct {
	Tag   string   `json:"tag"` // text_tag
	Text  CardText `json:"text"`
	Color string   `json:"color"`
}

// CardHeaderIcon 标题前缀图标。
type CardHeaderIcon struct {
	Tag    string `json:"tag"` // standard_icon
	ImgKey string `json:"img_key,omitempty"`
	Token  string `json:"token,omitempty"`
	Color  string `json:"color,omitempty"`
}

// CardBody 卡片主体。
type CardBody struct {
	Elements []CardElement `json:"elements"`
}

// CardText 文本内容（plain_text 或 lark_md）。
type CardText struct {
	Tag     string `json:"tag"` // plain_text | lark_md
	Content string `json:"content"`
}

// CardElement 卡片元素（以 tag 区分）。
type SelectOption struct {
	Text  CardText `json:"text"`
	Value string   `json:"value"`
}
type CardElement struct {
	InitialDate string         `json:"initial_date,omitempty"`
	Placeholder *CardText      `json:"placeholder,omitempty"`
	Options     []SelectOption `json:"options,omitempty"`
	Name        string         `json:"name,omitempty"`
	Tag         string         `json:"tag"`

	// markdown
	Content   string `json:"content,omitempty"`
	TextSize  string `json:"text_size,omitempty"`  // heading-0..2 | normal | footnote
	TextAlign string `json:"text_align,omitempty"` // left|center|right

	// button
	Text *CardText `json:"text,omitempty"`

	// table
	PageSize         int               `json:"page_size,omitempty"`
	RowHeight        string            `json:"row_height,omitempty"`
	Columns          any               `json:"columns,omitempty"` // []TableColumn（table）| []CardColumn（column_set）
	Rows             []map[string]any  `json:"rows,omitempty"`
	TableHeaderStyle *TableHeaderStyle `json:"header_style,omitempty"`

	// chart
	AspectRatio string         `json:"aspect_ratio,omitempty"`
	ColorTheme  string         `json:"color_theme,omitempty"`
	ChartSpec   map[string]any `json:"chart_spec,omitempty"`

	// button
	ButtonType  string           `json:"type,omitempty"`  // default|primary|danger|text|primary_text|danger_text|primary_filled|danger_filled|laser
	ButtonSize  string           `json:"size,omitempty"`  // tiny|small|medium|large
	ButtonWidth string           `json:"width,omitempty"` // default|fill
	Icon        *CardHeaderIcon  `json:"icon,omitempty"`
	Behaviors   []ButtonBehavior `json:"behaviors,omitempty"`
}

// ButtonBehavior 按钮交互行为。
type ButtonBehavior struct {
	Type       string         `json:"type"` // callback | open_url
	Value      map[string]any `json:"value,omitempty"`
	DefaultURL string         `json:"default_url,omitempty"`
}

// TableColumn 表格列定义。
type TableColumn struct {
	Name            string        `json:"name"`         // 列标识
	DisplayName     string        `json:"display_name"` // 表头显示名
	DataType        string        `json:"data_type"`    // text|lark_md|options|number|persons|date|markdown
	Width           string        `json:"width,omitempty"`
	HorizontalAlign string        `json:"horizontal_align,omitempty"`
	Format          *NumberFormat `json:"format,omitempty"`
	DateFormat      string        `json:"date_format,omitempty"`
}

// NumberFormat 数字列格式。
type NumberFormat struct {
	Symbol    string `json:"symbol,omitempty"`
	Precision *int   `json:"precision,omitempty"`
	Separator bool   `json:"separator,omitempty"`
}

// TableHeaderStyle 表头样式。
type TableHeaderStyle struct {
	TextAlign  string `json:"text_align,omitempty"`
	TextSize   string `json:"text_size,omitempty"`
	Background string `json:"background_style,omitempty"`
	TextColor  string `json:"text_color,omitempty"`
	Bold       bool   `json:"bold"`
	Lines      int    `json:"lines,omitempty"`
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

// MarkdownAligned 追加一个带对齐和字号的 markdown 元素。
// align: left|center|right；size: heading-0..2|normal|footnote（空则默认）。
func (c *Card) MarkdownAligned(text, align, size string) *Card {
	c.Body.Elements = append(c.Body.Elements, CardElement{
		Tag:       "markdown",
		Content:   text,
		TextAlign: align,
		TextSize:  size,
	})
	return c
}

// HR 追加分隔线。
func (c *Card) HR() *Card {
	c.Body.Elements = append(c.Body.Elements, CardElement{Tag: "hr"})
	return c
}

// Note 追加备注（灰色小字）。
// 注意：卡片 JSON 2.0 已不支持 note 元素，改用灰色 lark_md 实现。
func (c *Card) Note(text string) *Card {
	c.Body.Elements = append(c.Body.Elements, CardElement{
		Tag:      "markdown",
		Content:  fmt.Sprintf("<font color='grey'>%s</font>", text),
		TextSize: "normal",
	})
	return c
}

// Table 追加表格组件（2.0，支持分页/类型化列）。
func (c *Card) Table(columns []TableColumn, rows []map[string]any, pageSize int) *Card {
	if pageSize <= 0 {
		pageSize = 10
	}
	c.Body.Elements = append(c.Body.Elements, CardElement{
		Tag:       "table",
		PageSize:  pageSize,
		RowHeight: "low",
		TableHeaderStyle: &TableHeaderStyle{
			TextAlign:  "left",
			TextSize:   "normal",
			Background: "grey",
			TextColor:  "grey",
			Bold:       true,
			Lines:      1,
		},
		Columns: columns,
		Rows:    rows,
	})
	return c
}

// Chart 追加图表组件（基于 VChart spec）。
func (c *Card) Chart(spec map[string]any, aspectRatio string) *Card {
	c.Body.Elements = append(c.Body.Elements, CardElement{
		Tag:         "chart",
		AspectRatio: aspectRatio,
		ColorTheme:  "brand",
		ChartSpec:   spec,
	})
	return c
}

// Button 追加一个回调按钮。
// action 为回调 value 中的动作标识，extra 附加数据。
func (c *Card) Button(text, buttonType string, action string, extra map[string]any) *Card {
	value := map[string]any{"action": action}
	for k, v := range extra {
		value[k] = v
	}
	c.Body.Elements = append(c.Body.Elements, CardElement{
		Tag:        "button",
		ButtonType: buttonType,
		ButtonSize: "medium",
		Text:       &CardText{Tag: "plain_text", Content: text},
		Behaviors:  []ButtonBehavior{{Type: "callback", Value: value}},
	})
	return c
}

// ButtonURL 追加一个跳转链接按钮。
func (c *Card) ButtonURL(text, buttonType, url string) *Card {
	c.Body.Elements = append(c.Body.Elements, CardElement{
		Tag:        "button",
		ButtonType: buttonType,
		ButtonSize: "medium",
		Text:       &CardText{Tag: "plain_text", Content: text},
		Behaviors:  []ButtonBehavior{{Type: "open_url", DefaultURL: url}},
	})
	return c
}

// ButtonSpec 按钮规格（ButtonRow 用）。
type ButtonSpec struct {
	Text   string // 按钮文字
	Type   string // 按钮样式
	Size   string // 字号：tiny|small|medium|large（空则 medium）
	Action string // 回调动作（callback 按钮）；URL 为空时生效
	URL    string // 跳转链接（open_url 按钮）；非空时优先
}

// ButtonRow 追加一行并排按钮（column_set 实现，各列等宽）。
func (c *Card) ButtonRow(specs []ButtonSpec) *Card {
	cols := make([]CardColumn, 0, len(specs))
	for _, s := range specs {
		size := s.Size
		if size == "" {
			size = "medium"
		}
		el := CardElement{
			Tag:         "button",
			ButtonType:  s.Type,
			ButtonSize:  size,
			ButtonWidth: "fill",
			Text:        &CardText{Tag: "plain_text", Content: s.Text},
		}
		if s.URL != "" {
			el.Behaviors = []ButtonBehavior{{Type: "open_url", DefaultURL: s.URL}}
		} else {
			el.Behaviors = []ButtonBehavior{{Type: "callback", Value: map[string]any{"action": s.Action}}}
		}
		cols = append(cols, CardColumn{
			Tag:      "column",
			Width:    "auto",
			Weight:   1,
			Elements: []CardElement{el},
		})
	}
	c.Body.Elements = append(c.Body.Elements, CardElement{
		Tag:     "column_set",
		Columns: cols,
	})
	return c
}

// OptionTag options 类型的单元格值（表格内彩色标签）。
func OptionTag(text, color string) []map[string]string {
	return []map[string]string{{"text": text, "color": color}}
}

// ProgressBar 生成文本进度条（█░）。
func ProgressBar(pct float64) string {
	const width = 8
	filled := int(pct / 100 * width)
	if filled > width {
		filled = width
	}
	if filled < 0 {
		filled = 0
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

// FmtRelDuration 人类可读时长：按 天/小时/分钟 粒度折算（不用小数天）。
func FmtRelDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Minutes())
	days := total / (60 * 24)
	hours := (total / 60) % 24
	mins := total % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	case hours > 0:
		return fmt.Sprintf("%d 小时 %d 分钟", hours, mins)
	case mins > 0:
		return fmt.Sprintf("%d 分钟", mins)
	default:
		return "不到 1 分钟"
	}
}

// PlatformDisplay 平台显示名（保持品牌大小写美观）。
var PlatformDisplay = map[string]string{
	"openai":    "OpenAI",
	"anthropic": "Anthropic",
	"claude":    "Anthropic",
	"google":    "Google",
	"gemini":    "Gemini",
	"kimi":      "Kimi",
	"moonshot":  "Moonshot",
	"zhipu":     "Zhipu",
	"glm":       "GLM",
	"qwen":      "Qwen",
	"deepseek":  "DeepSeek",
	"minimax":   "MiniMax",
	"doubao":    "Doubao",
	"grok":      "Grok",
	"xai":       "xAI",
	"mistral":   "Mistral",
}

// PlatformTagColor 平台对应的标签颜色。
var PlatformTagColor = map[string]string{
	"openai":    "green",
	"anthropic": "orange",
	"claude":    "orange",
	"google":    "blue",
	"gemini":    "blue",
	"kimi":      "turquoise",
	"moonshot":  "turquoise",
	"zhipu":     "violet",
	"glm":       "violet",
	"qwen":      "purple",
	"deepseek":  "indigo",
	"minimax":   "carmine",
	"doubao":    "blue",
	"grok":      "grey",
	"xai":       "grey",
	"mistral":   "wathet",
}

// DisplayPlatform 返回平台美观显示名（未知平台原样返回）。
func DisplayPlatform(platform string) string {
	if d, ok := PlatformDisplay[platform]; ok {
		return d
	}
	return platform
}

// TagColorOfPlatform 返回平台标签颜色（未知平台用 neutral）。
func TagColorOfPlatform(platform string) string {
	if c, ok := PlatformTagColor[platform]; ok {
		return c
	}
	return "neutral"
}

// TextTag 追加标题后缀标签（最多 3 个）。
func (c *Card) TextTag(text, color string) *Card {
	if c.Header == nil {
		c.Header = &CardHeader{}
	}
	if len(c.Header.TextTagList) >= 3 {
		return c
	}
	c.Header.TextTagList = append(c.Header.TextTagList, HeaderTextTag{
		Tag:   "text_tag",
		Text:  CardText{Tag: "plain_text", Content: text},
		Color: color,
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

// Countdown renders a minute-resolution clock in three equal-width columns.
func (c *Card) Countdown(left time.Duration) {
	c.timerDigits(int((left+time.Minute-1)/time.Minute), "blue", left <= 0)
}

// Elapsed displays completed minutes, including 00 in the first minute.
func (c *Card) Elapsed(elapsed time.Duration) {
	c.timerDigits(int(elapsed/time.Minute), "orange", false)
}

func (c *Card) timerDigits(total int, color string, inactive bool) {
	cols := []CardColumn{}
	for i, n := range []int{total / 1440, total / 60 % 24, total % 60} {
		digits := fmt.Sprintf("<font color='%s'>**%02d**</font>", color, n)
		if inactive {
			digits = "<font color='grey'>**--**</font>"
		}
		cols = append(cols, CardColumn{Tag: "column", Width: "weighted", Weight: 1, Elements: []CardElement{
			{Tag: "markdown", TextAlign: "center", TextSize: "heading-0", Content: digits},
			{Tag: "markdown", TextAlign: "center", TextSize: "footnote", Content: []string{"天", "小时", "分钟"}[i]},
		}})
	}
	c.Body.Elements = append(c.Body.Elements, CardElement{Tag: "column_set", Columns: cols})
}
