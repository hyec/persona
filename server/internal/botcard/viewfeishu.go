package botcard

import (
	"fmt"
	"strings"

	"github.com/nwverse/persona/sdk/go/wire"
)

// Feishu native compilation of assistant persona-view cards (#349xx dynamic UI).
//
// The shared wire.View schema is the one declarative UI vocabulary every client renders. Feishu
// cards cannot run the web renderers (no SVG/JS/slider), so this compiler maps the components
// Feishu Card JSON 2.0 draws natively — KPI metric rows, VChart charts and tables — onto the
// existing safe builders. Everything else (html, diagram, control_bar, expressions, actions) is
// skipped: the view's required plain-text fallback still carries the meaning in the answer text.
//
// The output is a companion card sent after the prose answer; it never replaces the answer, and
// the caller keeps the fallback for clients and for card-send refusal.

const (
	// viewFeishuMaxStats caps one KPI row: phone widths and Feishu column limits.
	viewFeishuMaxStats = 6
	// viewFeishuMaxTableRows bounds a compiled table (TableBlock pages by 10 anyway).
	viewFeishuMaxTableRows = 30
	// viewFeishuMaxElements bounds one companion card below the platform's 200-component cap,
	// leaving room for a header and notes added by the answer pipeline.
	viewFeishuMaxElements = 90
	// viewFeishuMaxText clips model text fed to markdown elements.
	viewFeishuMaxText = 600
	// PersonaViewPartsMax is the per-reply cap for native persona-view companion cards, matching
	// the shared view contract's three-cards-per-reply display cap.
	PersonaViewPartsMax = 3
)

// PersonaViewParts compiles the ```persona-view fences in md into answer parts carrying native
// Feishu elements. The parts slot straight into RenderAnswer's part stream: the Lark sender builds
// them with the same card/fallback path as prose parts, and the last part carries the answer foot.
// Fences with no native component are skipped (PersonaCards already wrote their fallback into the
// prose). At most PersonaViewPartsMax parts are returned.
func PersonaViewParts(md string) []AnswerPart {
	blocks := wire.AssistantViewBlocks(md)
	parts := make([]AnswerPart, 0, min(PersonaViewPartsMax, len(blocks)))
	for _, blk := range blocks {
		if len(parts) >= PersonaViewPartsMax {
			break
		}
		if blk.Language != "persona-view" {
			continue // legacy persona-card keeps its sparkline/table text rendering
		}
		v, err := wire.ParseAssistantView(blk.Raw)
		if err != nil {
			continue
		}
		els := ViewFeishuElements(v)
		if len(els) == 0 {
			continue
		}
		fallback := strings.TrimSpace(v.Fallback)
		if fallback == "" {
			fallback = strings.TrimSpace(wire.AssistantViewFallback(blk.Raw))
		}
		var header *cardHeader
		if title := clipRunes(oneLine(v.Title), answerMaxTitle); title != "" {
			header = &cardHeader{Title: text(title), Template: Blue}
		}
		parts = append(parts, AnswerPart{header: header, els: els, Text: fallback})
	}
	return parts
}

// ViewFeishuCard compiles v into a native Feishu card. It returns nil when the view has no
// component Feishu can draw natively (the caller then keeps the text-only fallback).
func ViewFeishuCard(v *wire.View) *Card {
	if v == nil {
		return nil
	}
	els := ViewFeishuElements(v)
	if len(els) == 0 {
		return nil
	}
	title := clipRunes(oneLine(v.Title), answerMaxTitle)
	c := NewCard(title, Blue, clipRunes(oneLine(v.Fallback), 120))
	c.Body.Elements = append(c.Body.Elements, els...)
	return c
}

// ViewFeishuElements returns the native Feishu elements for v's sections in document order. It is
// exported so callers that assemble cards themselves can reuse the same mapping.
func ViewFeishuElements(v *wire.View) []any {
	if v == nil {
		return nil
	}
	var out []any
	add := func(el any) {
		if el == nil || len(out) >= viewFeishuMaxElements {
			return
		}
		out = append(out, el)
	}
	for _, sec := range v.Sections {
		if len(sec.Items) == 0 {
			continue
		}
		if title := strings.TrimSpace(sec.Title); title != "" {
			add(map[string]any{"tag": "markdown", "content": "**" + CardMarkdown(clipRunes(title, answerMaxTitle)) + "**"})
		}
		for i := range sec.Items {
			if len(out) >= viewFeishuMaxElements {
				break
			}
			for _, el := range viewItemElements(&sec.Items[i]) {
				add(el)
			}
		}
	}
	return out
}

func viewItemElements(e *wire.Component) []any {
	if e == nil {
		return nil
	}
	switch e.Type {
	case wire.ComponentText, wire.ComponentMarkdown:
		text := strings.TrimSpace(e.Text)
		if text == "" {
			return nil
		}
		return []any{map[string]any{"tag": "markdown", "content": CardMarkdown(clipRunes(text, viewFeishuMaxText))}}
	case wire.ComponentMetric:
		stat := wire.Stat{Label: e.Label, Value: e.Value, Detail: e.Detail, Tone: e.Tone}
		if strings.TrimSpace(stat.Value) == "" && strings.TrimSpace(stat.Label) == "" {
			return nil
		}
		return []any{statGridBlock([]wire.Stat{stat})}
	case wire.ComponentStatGrid:
		if len(e.Stats) == 0 {
			return nil
		}
		return []any{statGridBlock(e.Stats)}
	case wire.ComponentChart:
		return viewChartElements(e)
	case wire.ComponentTable:
		return viewTableElements(e)
	default:
		return nil
	}
}

// statGridBlock builds a weighted column_set of KPI cells: bold value, muted label, optional
// detail. Colors are limited to Feishu's documented font palette.
func statGridBlock(stats []wire.Stat) map[string]any {
	if len(stats) == 0 {
		return nil
	}
	if len(stats) > viewFeishuMaxStats {
		stats = stats[:viewFeishuMaxStats]
	}
	cols := make([]any, 0, len(stats))
	for _, s := range stats {
		value := EscapeMarkdownSafe(clipRunes(oneLine(s.Value), answerMaxCell))
		if value == "" {
			value = "—"
		}
		label := EscapeMarkdownSafe(clipRunes(oneLine(s.Label), answerMaxLabel))
		if label == "" {
			label = " "
		}
		valueMD := "**" + value + "**"
		if color, ok := statToneColor(s.Tone); ok {
			valueMD = "<font color='" + color + "'>" + valueMD + "</font>"
		}
		elements := []any{
			map[string]any{"tag": "markdown", "content": valueMD},
			map[string]any{"tag": "markdown", "content": "<font color='grey'>" + label + "</font>", "text_size": "notation"},
		}
		if detail := strings.TrimSpace(s.Detail); detail != "" {
			d := EscapeMarkdownSafe(clipRunes(oneLine(detail), answerMaxCell))
			elements = append(elements, map[string]any{
				"tag": "markdown", "content": "<font color='grey'>" + d + "</font>", "text_size": "notation",
			})
		}
		cols = append(cols, map[string]any{
			"tag":            "column",
			"width":          "weighted",
			"weight":         1,
			"vertical_align": "top",
			"elements":       elements,
		})
	}
	return map[string]any{
		"tag":                "column_set",
		"flex_mode":          "none",
		"horizontal_spacing": "8px",
		"columns":            cols,
	}
}

func statToneColor(tone string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "positive", "success", "good", "up", "green":
		return "green", true
	case "danger", "negative", "bad", "down", "red":
		return "red", true
	case "caution", "warning", "warn", "orange":
		return "orange", true
	default:
		return "", false
	}
}

// viewChartElements maps a wire chart onto ChartBlock (native VChart with deterministic table
// fallback). Unsupported chart families (candlestick) are omitted; the fallback text survives.
func viewChartElements(e *wire.Component) []any {
	kind := strings.ToLower(strings.TrimSpace(e.Kind))
	if kind == "" {
		kind = wire.ChartKindLine
	}
	switch kind {
	case wire.ChartKindDonut:
		kind = wire.ChartKindPie
	case wire.ChartKindArea:
		kind = wire.ChartKindLine
	case wire.ChartKindBar, wire.ChartKindLine, wire.ChartKindPie:
	default:
		return nil // candlestick and future families have no safe Feishu mapping
	}
	var points []ChartPoint
	series := e.Series
	if kind == wire.ChartKindPie && len(series) > 1 {
		series = series[:1] // a pie reads one category/value series
	}
	for si, s := range series {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			name = fmt.Sprintf("系列 %d", si+1)
		}
		for _, p := range s.Points {
			if p.Missing {
				continue // a gap is not a zero; the table fallback keeps only real readings
			}
			points = append(points, NewChartPoint(name, p.Label, p.Value))
		}
	}
	if len(points) == 0 {
		return nil
	}
	var out []any
	if title := strings.TrimSpace(e.Title); title != "" {
		out = append(out, map[string]any{"tag": "markdown", "content": "**" + CardMarkdown(clipRunes(title, answerMaxTitle)) + "**"})
	}
	chart := ChartBlock(kind, points, WithChartHeaders("标签", "系列", "数值"))
	if chart != nil {
		out = append(out, chart)
	}
	if detail := strings.TrimSpace(e.Detail); detail != "" {
		out = append(out, map[string]any{
			"tag": "markdown", "content": "<font color='grey'>" + CardMarkdown(clipRunes(detail, viewFeishuMaxText)) + "</font>", "text_size": "notation",
		})
	}
	return out
}

// viewTableElements adapts a wire table (title/alignment columns + string rows) to TableBlock.
func viewTableElements(e *wire.Component) []any {
	if len(e.Columns) == 0 || len(e.Rows) == 0 {
		return nil
	}
	cols := make([]TableColumn, 0, len(e.Columns))
	for i, c := range e.Columns {
		name := fmt.Sprintf("c%d", i)
		display := strings.TrimSpace(c.Title)
		if display == "" {
			display = fmt.Sprintf("列 %d", i+1)
		}
		opts := []TableColumnOption{}
		switch strings.ToLower(strings.TrimSpace(c.Align)) {
		case "center":
			opts = append(opts, func(tc *TableColumn) { tc.align = "center" })
		case "right", "end":
			opts = append(opts, func(tc *TableColumn) { tc.align = "right" })
		case "left", "start":
			// TableBlock draws left by default; nothing to set.
		}
		cols = append(cols, NewTableColumnWith(name, clipRunes(display, answerMaxTitle), opts...))
	}
	rows := e.Rows
	omitted := 0
	if len(rows) > viewFeishuMaxTableRows {
		omitted = len(rows) - viewFeishuMaxTableRows
		rows = rows[:viewFeishuMaxTableRows]
	}
	outRows := make([]map[string]any, 0, len(rows)+1)
	for _, r := range rows {
		row := map[string]any{}
		for i := range cols {
			v := ""
			if i < len(r) {
				v = r[i]
			}
			row[fmt.Sprintf("c%d", i)] = clipRunes(v, answerMaxCell)
		}
		outRows = append(outRows, row)
	}
	if omitted > 0 {
		row := map[string]any{}
		for i := range cols {
			row[fmt.Sprintf("c%d", i)] = ""
		}
		row["c0"] = "… +" + fmt.Sprintf("%d", omitted)
		outRows = append(outRows, row)
	}
	block := TableBlock(cols, outRows, WithTablePageSize(10))
	if block == nil {
		return nil
	}
	var out []any
	if title := strings.TrimSpace(e.Title); title != "" {
		out = append(out, map[string]any{"tag": "markdown", "content": "**" + CardMarkdown(clipRunes(title, answerMaxTitle)) + "**"})
	}
	out = append(out, block)
	if caption := strings.TrimSpace(e.Caption); caption != "" {
		out = append(out, map[string]any{
			"tag": "markdown", "content": "<font color='grey'>" + CardMarkdown(clipRunes(caption, viewFeishuMaxText)) + "</font>", "text_size": "notation",
		})
	}
	return out
}
