package feishu

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTableSerialization(t *testing.T) {
	cols := []TableColumn{
		{Name: "a", DisplayName: "A", DataType: "text"},
		{Name: "s", DisplayName: "S", DataType: "options"},
	}
	rows := []map[string]any{
		{"a": "x", "s": OptionTag("正常", "green")},
	}
	card := NewCard("t", "blue").Table(cols, rows, 10)
	j, err := card.JSON()
	if err != nil {
		t.Fatal(err)
	}
	t.Log(j)

	// 用 json.Unmarshal 校验结构（模拟飞书服务端的解析）
	var m map[string]any
	if err := json.Unmarshal([]byte(j), &m); err != nil {
		t.Fatal(err)
	}
	body := m["body"].(map[string]any)
	elements := body["elements"].([]any)
	table := elements[0].(map[string]any)
	colsRaw, ok := table["columns"]
	if !ok {
		t.Fatalf("table.columns missing in JSON: %s", j)
	}
	if len(colsRaw.([]any)) != 2 {
		t.Fatalf("table.columns should have 2 entries: %v", colsRaw)
	}
	if table["tag"] != "table" {
		t.Fatalf("tag should be table: %v", table["tag"])
	}
	if !strings.Contains(j, `"rows"`) {
		t.Fatalf("rows missing: %s", j)
	}
}

func TestPlatformDisplay(t *testing.T) {
	cases := []struct {
		in, want, color string
	}{
		{"openai", "OpenAI", "green"},
		{"kimi", "Kimi", "turquoise"},
		{"grok", "Grok", "grey"},
		{"minimax", "MiniMax", "carmine"},
		{"anthropic", "Anthropic", "orange"},
		{"unknown-x", "unknown-x", "neutral"},
	}
	for _, c := range cases {
		if got := DisplayPlatform(c.in); got != c.want {
			t.Errorf("DisplayPlatform(%q) = %q, want %q", c.in, got, c.want)
		}
		if got := TagColorOfPlatform(c.in); got != c.color {
			t.Errorf("TagColorOfPlatform(%q) = %q, want %q", c.in, got, c.color)
		}
	}
}

func TestChartSerialization(t *testing.T) {
	spec := map[string]any{
		"type":   "line",
		"data":   map[string]any{"values": []map[string]any{{"time": "t", "value": 1}}},
		"xField": "time",
		"yField": "value",
	}
	card := NewCard("c", "blue").Chart(spec, "16:9")
	j, err := card.JSON()
	if err != nil {
		t.Fatal(err)
	}
	t.Log(j)
	var m map[string]any
	if err := json.Unmarshal([]byte(j), &m); err != nil {
		t.Fatal(err)
	}
	body := m["body"].(map[string]any)
	chart := body["elements"].([]any)[0].(map[string]any)
	if chart["tag"] != "chart" || chart["chart_spec"] == nil {
		t.Fatalf("chart element wrong: %v", chart)
	}
}
