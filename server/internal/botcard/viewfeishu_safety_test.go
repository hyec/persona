package botcard

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/i18n"
)

func rawMsg(s string) *json.RawMessage {
	r := json.RawMessage(s)
	return &r
}

func TestViewFeishuSkipsHiddenAndBound(t *testing.T) {
	// A section hidden by a literal false is dropped.
	v := &wire.View{
		Fallback: "f",
		Sections: []wire.Section{{
			Visible: rawMsg("false"),
			Items:   []wire.Component{{Type: wire.ComponentMetric, Label: "a", Value: "1"}},
		}},
	}
	if els := ViewFeishuElements(v, nil); len(els) != 0 {
		t.Fatalf("hidden section must be skipped, got %v", els)
	}

	// An expression-bound visibility cannot be evaluated: skip.
	v = &wire.View{
		Fallback: "f",
		Sections: []wire.Section{{Items: []wire.Component{{
			Type:    wire.ComponentMetric,
			Label:   "a",
			Value:   "1",
			Visible: rawMsg(`{"$expr":["gt",1,0]}`),
		}}}},
	}
	if els := ViewFeishuElements(v, nil); len(els) != 0 {
		t.Fatalf("expr visibility must be skipped, got %v", els)
	}

	// A stat whose value is an $expr binding is not rendered as a fake dash.
	v = &wire.View{
		Fallback: "f",
		Sections: []wire.Section{{Items: []wire.Component{{
			Type: wire.ComponentStatGrid,
			Stats: []wire.Stat{{
				Label:    "动态",
				Value:    "",
				Bindings: wire.ExprBindings{"value": json.RawMessage(`{"$expr":["add",1,2]}`)},
			}},
		}}}},
	}
	if c := ViewFeishuCard(v); c != nil {
		t.Fatalf("bound stat grid must be skipped, got %s", c.JSON())
	}

	// A component with a bind reference is skipped.
	v = &wire.View{
		Fallback: "f",
		Sections: []wire.Section{{Items: []wire.Component{{
			Type: wire.ComponentText, Text: "x", Bind: "model.title",
		}}}},
	}
	if els := ViewFeishuElements(v, nil); len(els) != 0 {
		t.Fatalf("bound component must be skipped, got %v", els)
	}
}

func TestViewFeishuTitleOnlyUnsupportedSectionOmitsTitle(t *testing.T) {
	v := parseTestView(t, `{"fallback":"f","sections":[{"title":"图","items":[{"type":"html","html":"<b>x</b>"}]}]}`)
	if els := ViewFeishuElements(v, nil); len(els) != 0 {
		t.Fatalf("title-only unsupported section must produce nothing, got %v", els)
	}
}

func TestViewFeishuChartFidelity(t *testing.T) {
	base := func(extra string) string {
		return `{"fallback":"f","sections":[{"items":[{"type":"chart","kind":"line","series":[` + extra + `]}]}]}`
	}
	// dual axis
	raw := base(`{"points":[{"label":"a","value":1}],"axis":"right"}`)
	if c := ViewFeishuCard(parseTestView(t, raw)); c != nil {
		t.Fatalf("dual-axis chart must be skipped: %s", c.JSON())
	}
	// mixed series kinds
	raw = `{"fallback":"f","sections":[{"items":[{"type":"chart","kind":"line","series":[
		{"name":"a","kind":"line","points":[{"label":"a","value":1}]},
		{"name":"b","kind":"bar","points":[{"label":"a","value":2}]}]}]}]}`
	if c := ViewFeishuCard(parseTestView(t, raw)); c != nil {
		t.Fatalf("mixed-kind chart must be skipped: %s", c.JSON())
	}
	// missing point (gap) must not be connected
	raw = base(`{"points":[{"label":"a","value":1},{"label":"b","value":0,"missing":true},{"label":"c","value":3}]}`)
	if c := ViewFeishuCard(parseTestView(t, raw)); c != nil {
		t.Fatalf("gapped chart must be skipped: %s", c.JSON())
	}
	// reference line not representable by ChartBlock
	raw = `{"fallback":"f","sections":[{"items":[{"type":"chart","kind":"line","reference_lines":[{"value":5}],"series":[{"points":[{"label":"a","value":1}]}]}]}]}`
	if c := ViewFeishuCard(parseTestView(t, raw)); c != nil {
		t.Fatalf("reference-line chart must be skipped: %s", c.JSON())
	}
	// a plain faithful chart still compiles and carries the unit in a caption.
	raw = `{"fallback":"f","sections":[{"items":[{"type":"chart","kind":"bar","unit":"%","series":[{"points":[{"label":"a","value":1}]}]}]}]}`
	c := ViewFeishuCard(parseTestView(t, raw))
	if c == nil || !strings.Contains(c.JSON(), `"tag":"chart"`) || !strings.Contains(c.JSON(), "单位：%") {
		t.Fatalf("faithful chart with unit missing: %v", c)
	}
}

func TestPersonaViewPartsBlockRulesAndEscaping(t *testing.T) {
	view := func(n int) string {
		return "```persona-view\n{\"title\":\"v\",\"fallback\":\"fb" + string(rune('a'+n)) +
			"\",\"sections\":[{\"items\":[{\"type\":\"metric\",\"label\":\"k\",\"value\":\"" + string(rune('0'+n)) + "\"}]}]}\n```"
	}
	var md strings.Builder
	for i := 0; i < 4; i++ {
		md.WriteString("答案\n" + view(i) + "\n")
	}
	parts := PersonaViewParts(md.String(), i18n.ZhHans, nil)
	if len(parts) != PersonaViewPartsMax {
		t.Fatalf("four blocks must yield %d parts, got %d", PersonaViewPartsMax, len(parts))
	}

	// unclosed fence is not compiled even if its JSON is complete
	unclosed := "```persona-view\n" + `{"fallback":"fb","sections":[{"items":[{"type":"metric","label":"k","value":"1"}]}]}`
	if parts := PersonaViewParts(unclosed, i18n.ZhHans, nil); len(parts) != 0 {
		t.Fatalf("unclosed fence must be skipped, got %d", len(parts))
	}

	// fallback is escaped for the markdown degradation path
	inject := "```persona-view\n" +
		`{"fallback":"<at id=all> & <script>x</script>","sections":[{"items":[{"type":"metric","label":"k","value":"1"}]}]}` + "\n```"
	parts = PersonaViewParts(inject, i18n.ZhHans, nil)
	if len(parts) != 1 {
		t.Fatalf("expected one part, got %d", len(parts))
	}
	if strings.Contains(parts[0].Text, "<at") || strings.Contains(parts[0].Text, "<script>") {
		t.Fatalf("fallback not escaped: %q", parts[0].Text)
	}
}

func TestAnswerFallbackTextTail(t *testing.T) {
	if got := AnswerFallbackText("body", false, true, "cut", "foot"); got != "body" {
		t.Fatalf("non-last must be unchanged: %q", got)
	}
	got := AnswerFallbackText("body", true, true, "cut", "foot")
	if !strings.Contains(got, "body") || !strings.Contains(got, "cut") || !strings.Contains(got, "foot") {
		t.Fatalf("last fallback missing tail: %q", got)
	}
}

func TestViewFeishuTableCountCap(t *testing.T) {
	// Six native tables in one view must collapse to the platform's MaxCardTables (5).
	var items []wire.Component
	for i := 0; i < 6; i++ {
		items = append(items, wire.Component{
			Type:    wire.ComponentTable,
			Columns: []wire.TableColumn{{Title: "a"}},
			Rows:    [][]string{{"1"}},
		})
	}
	v := &wire.View{Fallback: "f", Sections: []wire.Section{{Items: items}}}
	els := ViewFeishuElements(v, nil)
	n := 0
	for _, el := range els {
		if m, ok := el.(map[string]any); ok && m["tag"] == "table" {
			n++
		}
	}
	if n != MaxCardTables {
		t.Fatalf("tables = %d, want %d", n, MaxCardTables)
	}
}

func TestViewFeishuMarkdownTableCountCap(t *testing.T) {
	// A single markdown element carrying six GFM pipe tables must not pass the per-card table
	// budget (Feishu renders and counts them as tables).
	var md strings.Builder
	for i := 0; i < 6; i++ {
		md.WriteString("| a | b |\n| --- | --- |\n| 1 | 2 |\n\n")
	}
	v := &wire.View{Fallback: "f", Sections: []wire.Section{{Items: []wire.Component{
		{Type: wire.ComponentMarkdown, Text: md.String()},
	}}}}
	els := ViewFeishuElements(v, nil)
	for _, el := range els {
		if m, ok := el.(map[string]any); ok && m["tag"] == "markdown" {
			if n := CountMarkdownTables(m["content"].(string)); n > MaxCardTables {
				t.Fatalf("markdown element with %d tables escaped the budget", n)
			}
		}
	}
	// The over-budget element is rejected entirely, so the card has no elements.
	if len(els) != 0 {
		t.Fatalf("expected over-table markdown to be skipped, got %d elements", len(els))
	}

	// Five markdown tables still fit.
	md.Reset()
	for i := 0; i < 5; i++ {
		md.WriteString("| a | b |\n| --- | --- |\n| 1 | 2 |\n\n")
	}
	v = &wire.View{Fallback: "f", Sections: []wire.Section{{Items: []wire.Component{
		{Type: wire.ComponentMarkdown, Text: md.String()},
	}}}}
	if els := ViewFeishuElements(v, nil); len(els) != 1 {
		t.Fatalf("five markdown tables should fit, got %d elements", len(els))
	}
}

func TestViewFeishuUnsupportedChartFidelityFeatures(t *testing.T) {
	cases := map[string]string{
		"stacked": `{"fallback":"f","sections":[{"items":[{"type":"chart","kind":"bar","stacked":true,"series":[{"name":"a","points":[{"label":"x","value":1}]}]}]}]}`,
		"center":  `{"fallback":"f","sections":[{"items":[{"type":"chart","kind":"donut","center":"50%","series":[{"name":"a","points":[{"label":"x","value":1},{"label":"y","value":2}]}]}]}]}`,
		"display": `{"fallback":"f","sections":[{"items":[{"type":"chart","kind":"line","series":[{"name":"a","points":[{"label":"x","value":1,"display":"1元"}]}]}]}]}`,
	}
	for name, raw := range cases {
		if c := ViewFeishuCard(parseTestView(t, raw)); c != nil {
			t.Fatalf("%s chart must be skipped when fidelity cannot be expressed: %s", name, c.JSON())
		}
	}
}

func TestPersonaViewPartsLocalizesUnit(t *testing.T) {
	md := "```persona-view\n" + `{"fallback":"f","sections":[{"items":[{"type":"chart","kind":"bar","unit":"%","series":[{"points":[{"label":"a","value":1}]}]}]}]}` + "\n```"
	zh := PersonaViewParts(md, i18n.ZhHans, nil)
	if len(zh) != 1 || !strings.Contains(zh[0].Text, "f") {
		t.Fatalf("zh parts: %+v", zh)
	}
	// The unit caption lives in the card elements; check the rendered card JSON via the parts' els.
	var sb strings.Builder
	for _, el := range zh[0].els {
		sb.WriteString(elementJSON(t, el))
	}
	if !strings.Contains(sb.String(), "单位：%") {
		t.Fatalf("zh unit label missing: %s", sb.String())
	}
	en := PersonaViewParts(md, i18n.En, nil)
	var enSB strings.Builder
	for _, el := range en[0].els {
		enSB.WriteString(elementJSON(t, el))
	}
	if !strings.Contains(enSB.String(), "Unit: %") {
		t.Fatalf("en unit label missing: %s", enSB.String())
	}
}

func TestViewFeishuNoOrphanTitleOnBudgetExhaustion(t *testing.T) {
	// Many large text items fill the byte budget; a following titled section whose children
	// cannot fit must not leave its bold title as the only element.
	var items []wire.Component
	for i := 0; i < 40; i++ {
		items = append(items, wire.Component{Type: wire.ComponentText, Text: strings.Repeat("字", 500)})
	}
	items = append(items, wire.Component{Type: wire.ComponentMetric, Label: "later", Value: "1"})
	v := &wire.View{
		Fallback: "f",
		Sections: []wire.Section{
			{Items: items},
			{Title: "孤儿子标题", Items: []wire.Component{{Type: wire.ComponentMetric, Label: "x", Value: "2"}}},
		},
	}
	els := ViewFeishuElements(v, nil)
	for i, el := range els {
		m, ok := el.(map[string]any)
		if !ok || m["tag"] != "markdown" {
			continue
		}
		content, _ := m["content"].(string)
		if strings.Contains(content, "孤儿子标题") {
			// The title is only acceptable if a child element follows it.
			if i+1 >= len(els) {
				t.Fatalf("orphan section title at end of elements: %v", els)
			}
		}
	}
}

func elementJSON(t *testing.T, el any) string {
	t.Helper()
	b, err := json.Marshal(el)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
