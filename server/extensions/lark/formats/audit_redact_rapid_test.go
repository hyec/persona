package formats

import (
	"encoding/json"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func genSyntheticEmail(t *rapid.T) string {
	local := rapid.StringMatching(`[a-z][a-z0-9_+-]{1,8}(\.[a-z0-9_+-]{1,5})?`).Draw(t, "local")
	if local == "this" || local == "super" {
		local = "user_" + local
	}
	domain := rapid.SampledFrom([]string{
		"example.com",
		"example.org",
		"example.net",
		"team.example.com",
	}).Draw(t, "domain")
	return local + "@" + domain
}

func genMentionTag(t *rapid.T) string {
	id := rapid.StringMatching(`ou_[a-z0-9]{4,10}`).Draw(t, "mentionID")
	label := rapid.StringMatching(`[A-Za-z0-9 _.-]{1,12}`).Draw(t, "mentionLabel")
	return `<at id="` + id + `">` + label + `</at>`
}

func TestRedactCardJSONRapidInvariants(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		email := genSyntheticEmail(rt)
		mention := genMentionTag(rt)
		prefix := rapid.StringMatching(`[A-Za-z0-9 :,.!?_\-]{0,20}`).Draw(rt, "prefix")
		suffix := rapid.StringMatching(`[A-Za-z0-9 :,.!?_\-]{0,20}`).Draw(rt, "suffix")
		useInlineCode := rapid.Bool().Draw(rt, "inlineCode")
		useFencedCode := rapid.Bool().Draw(rt, "fencedCode")

		var md strings.Builder
		md.WriteString(prefix)
		md.WriteString(" ")
		md.WriteString(mention)
		md.WriteString(" ")
		switch {
		case useFencedCode:
			md.WriteString("\n```\n")
			md.WriteString(email)
			md.WriteString("\n```\n")
		case useInlineCode:
			md.WriteString("`")
			md.WriteString(email)
			md.WriteString("`")
		default:
			md.WriteString(email)
		}
		md.WriteString(" ")
		md.WriteString(suffix)

		callbackEmail := genSyntheticEmail(rt)
		callbackToken := rapid.StringMatching(`[a-zA-Z0-9_-]{4,16}`).Draw(rt, "cbToken")
		callbackID := rapid.Int64Range(1_000_000_000_000_000, 9_000_000_000_000_000).Draw(rt, "cbID")

		callbackVal := map[string]any{
			"a":     "approve",
			"email": callbackEmail,
			"tok":   callbackToken,
			"seq":   callbackID,
		}
		behaviors := []any{
			map[string]any{
				"type":  "callback",
				"value": callbackVal,
			},
		}

		card := map[string]any{
			"schema": "2.0",
			"config": map[string]any{
				"update_multi": true,
				"summary": map[string]any{
					"content": "Summary " + email,
				},
			},
			"header": map[string]any{
				"template": "blue",
				"title": map[string]any{
					"tag":     "plain_text",
					"content": "Title " + prefix,
				},
			},
			"body": map[string]any{
				"elements": []any{
					map[string]any{
						"tag":     "markdown",
						"content": md.String(),
					},
					map[string]any{
						"tag":       "button",
						"type":      "primary",
						"text":      map[string]any{"tag": "plain_text", "content": "OK"},
						"value":     callbackVal,
						"behaviors": behaviors,
					},
				},
			},
		}

		raw, err := json.Marshal(card)
		if err != nil {
			rt.Fatalf("marshal input card: %v", err)
		}
		origValJSON, _ := json.Marshal(callbackVal)
		origBehJSON, _ := json.Marshal(behaviors)
		fallback := "Fallback " + email + " " + mention
		const note = "Sensitive details were automatically masked."

		cats := rapid.SampledFrom([][]string{
			nil,
			{AuditCategoryEmail},
			{AuditCategoryPhone}, // triggers 0-hit fallback to all categories
		}).Draw(rt, "cats")

		redCard, redFB, hits := RedactCardJSON(string(raw), fallback, cats, note)
		if hits == 0 {
			rt.Fatalf("expected hits > 0 for email %q in card %s", email, raw)
		}

		// 1. Redacted card must be valid JSON object.
		parsed, ok := decodeCardJSONObject(redCard)
		if !ok {
			rt.Fatalf("redacted card is not a valid JSON object: %s", redCard)
		}

		// 2. Display fields must not retain the original email; mention tag must remain intact.
		bodyEls := parsed["body"].(map[string]any)["elements"].([]any)
		gotMD := bodyEls[0].(map[string]any)["content"].(string)
		if strings.Contains(gotMD, email) {
			rt.Fatalf("original email %q remained in markdown: %q", email, gotMD)
		}
		if !strings.Contains(gotMD, mention) {
			rt.Fatalf("mention %q was corrupted in markdown: %q", mention, gotMD)
		}
		gotSummary := parsed["config"].(map[string]any)["summary"].(map[string]any)["content"].(string)
		if strings.Contains(gotSummary, email) {
			rt.Fatalf("original email %q remained in config.summary.content: %q", email, gotSummary)
		}
		if strings.Contains(redFB, email) {
			rt.Fatalf("original email %q remained in fallback: %q", email, redFB)
		}
		if !strings.Contains(redFB, mention) {
			rt.Fatalf("mention %q was corrupted in fallback: %q", mention, redFB)
		}

		// 3. Callback value and behaviors must remain byte-for-byte identical.
		gotBtn := bodyEls[1].(map[string]any)
		gotValJSON, _ := json.Marshal(gotBtn["value"])
		gotBehJSON, _ := json.Marshal(gotBtn["behaviors"])
		if string(gotValJSON) != string(origValJSON) {
			rt.Fatalf("button.value changed:\n got: %s\nwant: %s", gotValJSON, origValJSON)
		}
		if string(gotBehJSON) != string(origBehJSON) {
			rt.Fatalf("button.behaviors changed:\n got: %s\nwant: %s", gotBehJSON, origBehJSON)
		}

		// 4. Strictly idempotent on second invocation.
		redCard2, redFB2, hits2 := RedactCardJSON(redCard, redFB, cats, note)
		if hits2 != 0 || redCard2 != redCard || redFB2 != redFB {
			rt.Fatalf("second RedactCardJSON not idempotent: hits2=%d cardEq=%v fbEq=%v",
				hits2, redCard2 == redCard, redFB2 == redFB)
		}
	})
}
