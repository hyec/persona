package pushburst_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/i18n"
)

func payloadAlertBody(t *testing.T, payload map[string]any) string {
	t.Helper()
	return payload["aps"].(map[string]any)["alert"].(map[string]any)["body"].(string)
}

func TestDonePushOfATableOrFoldedAnswer(t *testing.T) {
	for in, want := range map[string]string{
		"| 项 | 状态 | |---|---| | 构建 | 通过 |":             "项 · 状态 · 构建 · 通过",
		"<details><summary>结果</summary>全部通过</details>": "结果 全部通过",
	} {
		if body := payloadAlertBody(t, pushburst.DonePayloadIn(i18n.ZhHans, "m1", "box", "s1", "构建", in)); body != want {
			t.Errorf("%q: body %q, want %q", in, body, want)
		}
	}
}

func TestWithKindDisambiguatesSessionDonePayloads(t *testing.T) {
	base := func(l i18n.Lang) map[string]any {
		return pushburst.DonePayloadIn(l, "m1", "box", "s1", "Title", "Body")
	}
	for _, kind := range []string{"done", "assistant", "reply"} {
		p := pushburst.WithKind(kind, base)(i18n.En)
		if got := p["kind"]; got != kind {
			t.Fatalf("kind = %v, want %q", got, kind)
		}
		if cat := p["aps"].(map[string]any)["category"]; cat != "SESSION_DONE" {
			t.Fatalf("category = %v, want SESSION_DONE", cat)
		}
	}
	// Existing kind is never overwritten.
	preset := pushburst.WithKind("assistant", func(i18n.Lang) map[string]any {
		return map[string]any{"kind": "reply"}
	})(i18n.En)
	if preset["kind"] != "reply" {
		t.Fatalf("existing kind overwritten: %v", preset["kind"])
	}
}
