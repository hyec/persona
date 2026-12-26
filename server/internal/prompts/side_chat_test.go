package prompts

import (
	"os"
	"strings"
	"testing"
)

// A side chat's first message (#19005) is pinned for the three interface languages, for a native fork, a session's
// record and a session with nothing to read; the engine-switch handoff's side framing with it. Regenerate with
// UPDATE_GOLDEN=1 and read the diff.
func TestSideChatGolden(t *testing.T) {
	record := RenderEngineHandoff(EngineHandoff{From: "Antigravity", To: "Antigravity", Side: true,
		Index:  []EngineHandoffIndex{{Text: "Plan the release"}, {Reply: true, Text: "Drafted three steps"}},
		Recent: []EngineHandoffTurn{{Text: "Ship it on Friday?", Lines: []EngineHandoffLine{{Kind: EngineHandoffSaid, Text: "Friday works if CI is green."}}}}})
	cases := []struct {
		name string
		s    SideChat
	}{
		{"en_forked", SideChat{Language: "en", Parent: "Release plan", Forked: true, Message: "Why Friday?"}},
		{"en_record", SideChat{Language: "en", Parent: "Release plan", Record: record, Message: "Why Friday?"}},
		{"en_unread", SideChat{Language: "en", Message: "Why Friday?"}},
		{"zh_forked", SideChat{Language: "zh-Hans", Parent: "发布计划", Forked: true, Message: "为什么是周五？"}},
		{"zh_record", SideChat{Language: "zh-Hans", Parent: "发布计划", Record: record, Message: "为什么是周五？"}},
		{"ja_forked", SideChat{Language: "ja", Parent: "リリース計画", Forked: true, Message: "なぜ金曜日？"}},
		{"ja_record", SideChat{Language: "ja", Parent: "リリース計画", Record: record, Message: "なぜ金曜日？"}},
	}
	var b strings.Builder
	for _, c := range cases {
		b.WriteString("===== " + c.name + " =====\n")
		b.WriteString(RenderSideChat(c.s))
		b.WriteString("\n")
	}
	got := b.String()
	const path = "testdata/side_chat.golden"
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("side chat prompt changed; rerun with UPDATE_GOLDEN=1 and read the diff:\n%s", got)
	}
}

func TestSideChatEmptyMessageEndsCleanly(t *testing.T) {
	got := RenderSideChat(SideChat{Language: "en", Parent: "Release plan", Forked: true, Message: ""})
	if !strings.HasSuffix(got, "</persona-context>") {
		t.Fatalf("image-only side chat prompt should end right at </persona-context>, got %q", got)
	}
}

// The side framing changes only a side's record: an engine switch's note stays as it was.
func TestEngineHandoffSideFramingOnlyForSides(t *testing.T) {
	h := EngineHandoff{From: "Claude Code", To: "Codex", Recent: []EngineHandoffTurn{{Text: "hi"}}}
	plain := RenderEngineHandoff(h)
	if !strings.HasPrefix(plain, "[Session handoff · internal context]\nThis conversation was previously driven by the Claude Code engine") ||
		!strings.HasSuffix(plain, "== End of handoff note; the user's new message follows ==") {
		t.Fatalf("engine switch note:\n%s", plain)
	}
	h.Delta = true
	if delta := RenderEngineHandoff(h); !strings.HasPrefix(delta, "[Session handoff · internal context]\nYou (Codex) worked on this conversation before") {
		t.Fatalf("delta note:\n%s", delta)
	}
	h.Delta, h.Side = false, true
	side := RenderEngineHandoff(h)
	if !strings.HasPrefix(side, "[Record of the main session · read-only context]\nThis is a record of the session this side chat was opened from") ||
		strings.Contains(side, "handoff") || !strings.HasSuffix(side, "== End of the record ==") {
		t.Fatalf("side record:\n%s", side)
	}
}
