package formats

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func syntheticGB11643(prefix17 string) string {
	sum := 0
	for i := 0; i < 17; i++ {
		sum += int(prefix17[i]-'0') * idCardWeights[i]
	}
	return prefix17 + string(idCardCheckChars[sum%11])
}

func syntheticLuhn(prefix string) string {
	for d := 0; d <= 9; d++ {
		cand := prefix + strconv.Itoa(d)
		if luhnValid(cand) {
			return cand
		}
	}
	panic("unreachable: no valid luhn check digit")
}

func TestParseAuditCategories(t *testing.T) {
	all := []string{AuditCategoryEmail, AuditCategoryPhone, AuditCategoryIDCard, AuditCategoryBankCard}

	cases := []struct {
		name string
		msg  string
		want []string
	}{
		{
			name: "feishu 230028 email",
			msg:  "feishu send: 230028 The messages do NOT pass the audit, ext=contain sensitive data: EMAIL_ADDRESS",
			want: []string{AuditCategoryEmail},
		},
		{
			name: "multiple categories with fullwidth colon and separator",
			msg:  "contain sensitive data：PHONE_NUMBER, EMAIL_ADDRESS",
			want: []string{AuditCategoryEmail, AuditCategoryPhone},
		},
		{
			name: "id card before bank card",
			msg:  "contain sensitive data: ID_CARD_NUMBER | BANK_CARD_NO",
			want: []string{AuditCategoryIDCard, AuditCategoryBankCard},
		},
		{
			name: "unknown type falls back to all",
			msg:  "contain sensitive data: EMAIL_ADDRESS, CUSTOM_SECRET_TOKEN",
			want: all,
		},
		{
			name: "bare canonical token without sensitive data prefix",
			msg:  "feishu send: 230028 EMAIL_ADDRESS",
			want: []string{AuditCategoryEmail},
		},
		{
			name: "generic audit error without type falls back to all",
			msg:  "feishu send: 230028 The messages do NOT pass the audit",
			want: all,
		},
		{
			name: "empty error falls back to all",
			msg:  "",
			want: all,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseAuditCategories(tc.msg)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("ParseAuditCategories(%q) = %v, want %v", tc.msg, got, tc.want)
			}
		})
	}
}

func TestRedactCardJSONFourCategoriesAndFalsePositives(t *testing.T) {
	validID := syntheticGB11643("11010519900101001")
	invalidCheckDigit := "0"
	if validID[17] == '0' {
		invalidCheckDigit = "1"
	}
	invalidID := validID[:17] + invalidCheckDigit
	invalidDateID := syntheticGB11643("11010520200231001")

	validUnionPay := syntheticLuhn("622202000000000")
	validVisa := "4111-1111-1111-1111"
	invalidLuhnVisa := "4111-1111-1111-1112"
	feishuSnowflake := "7412345678901234567"

	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"summary": map[string]any{
				"content": "Co-Authored-By: Alice <alice@example.com>",
			},
			"streaming_config": map[string]any{
				"print_frequency_ms": map[string]any{"default": 50},
			},
		},
		"header": map[string]any{
			"template": "blue",
			"title": map[string]any{
				"tag":     "plain_text",
				"content": "Report from dev@example.org",
			},
		},
		"body": map[string]any{
			"elements": []any{
				map[string]any{
					"tag": "markdown",
					"content": strings.Join([]string{
						"Co-Authored-By: Dev <dev.team+bot@example.com>",
						"Inline code: `dev.team+bot@example.com`",
						"```",
						"git@example.net",
						"```",
						"Phone: +86 138-0013-8000 and 010-12345678",
						"Valid ID: " + validID + " Invalid ID: " + invalidID + " Bad date ID: " + invalidDateID,
						"UnionPay: " + validUnionPay + " Visa: " + validVisa + " Bad Luhn: " + invalidLuhnVisa + " Snowflake: " + feishuSnowflake,
						"Code refs: icon@2x.png app@main.ts pkg@v1.go helper@util.py this@MainActivity.run super@Base.init @scope/pkg@example.com bun@1.4.3 HEAD@{1}",
						"Mention: <at id=\"ou_123\">alice@example.com</at> and <at id=\"all\"/>",
						"URL: https://example.com/orders/13800138000/card/4111111111111111?user=invite@example.com",
					}, "\n"),
				},
				map[string]any{
					"tag":  "button",
					"type": "primary",
					"text": map[string]any{"tag": "plain_text", "content": "Confirm"},
					"value": map[string]any{
						"email": "callback@example.com",
						"phone": "13800138000",
						"id":    json.Number("7412345678901234567"),
					},
					"behaviors": []any{
						map[string]any{
							"type": "callback",
							"value": map[string]any{
								"email": "behavior@example.com",
								"phone": "13800138000",
							},
						},
					},
				},
			},
		},
	}

	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	fallback := "Fallback: alice@example.com phone 13800138000 id " + validID + " card " + validUnionPay
	const note = "Sensitive details were automatically masked."

	redactedCard, redactedFB, hits := RedactCardJSON(string(raw), fallback, nil, note)
	if hits == 0 {
		t.Fatalf("expected hits > 0, got 0")
	}

	// Verify redacted output is valid JSON and preserves 64-bit integers losslessly.
	parsed, ok := decodeCardJSONObject(redactedCard)
	if !ok {
		t.Fatalf("redactedCard is invalid JSON:\n%s", redactedCard)
	}

	// Display sensitive values must be redacted.
	for _, secret := range []string{
		"dev@example.org",
		"dev.team+bot@example.com",
		"git@example.net",
		"138-0013-8000",
		"010-12345678",
		validID,
		validUnionPay,
		validVisa,
		"invite@example.com",
	} {
		if strings.Contains(redactedCard, secret) {
			t.Fatalf("redactedCard still contains sensitive value %q:\n%s", secret, redactedCard)
		}
	}

	// Markdown prose escapes stars as \* while code blocks and inline code use unescaped *.
	bodyEls := parsed["body"].(map[string]any)["elements"].([]any)
	mdContent := bodyEls[0].(map[string]any)["content"].(string)
	if !strings.Contains(mdContent, `Co-Authored-By: Dev <\*\*\*\*\*\*\*\*\*\*\*\*\*example.com>`) {
		t.Fatalf("expected escaped stars in markdown prose, got:\n%s", mdContent)
	}
	if !strings.Contains(mdContent, "`*************example.com`") {
		t.Fatalf("expected unescaped stars in inline code, got:\n%s", mdContent)
	}
	if !strings.Contains(mdContent, "\n****example.net\n") {
		t.Fatalf("expected unescaped stars in fenced code block, got:\n%s", mdContent)
	}

	// Code extensions, Kotlin labels, package paths, versions, reflogs, invalid ID/Luhn, and snowflake IDs stay intact.
	for _, kept := range []string{
		"icon@2x.png",
		"app@main.ts",
		"pkg@v1.go",
		"helper@util.py",
		"this@MainActivity.run",
		"super@Base.init",
		"@scope/pkg@example.com",
		"bun@1.4.3",
		"HEAD@{1}",
		invalidID,
		invalidDateID,
		invalidLuhnVisa,
		feishuSnowflake,
		`<at id="ou_123">alice@example.com</at>`,
		`<at id="all"/>`,
		"https://example.com/orders/13800138000/card/4111111111111111?user=",
	} {
		if !strings.Contains(mdContent, kept) {
			t.Fatalf("expected %q to remain intact in markdown content, got:\n%s", kept, mdContent)
		}
	}

	// Config summary display text is redacted, while config flags remain untouched.
	cfg := parsed["config"].(map[string]any)
	if cfg["update_multi"] != true {
		t.Fatalf("config.update_multi changed: %v", cfg["update_multi"])
	}
	summaryContent := cfg["summary"].(map[string]any)["content"].(string)
	if strings.Contains(summaryContent, "alice@example.com") {
		t.Fatalf("config.summary.content leaked email: %q", summaryContent)
	}
	if !strings.Contains(summaryContent, "******example.com") {
		t.Fatalf("config.summary.content should use plain stars: %q", summaryContent)
	}

	// Callback value and behaviors subtrees must remain byte-for-byte identical.
	origBtn := card["body"].(map[string]any)["elements"].([]any)[1].(map[string]any)
	gotBtn := bodyEls[1].(map[string]any)
	for _, subKey := range []string{"value", "behaviors"} {
		wantSub, _ := json.Marshal(origBtn[subKey])
		gotSub, _ := json.Marshal(gotBtn[subKey])
		if string(wantSub) != string(gotSub) {
			t.Fatalf("button.%s mutated:\n got: %s\nwant: %s", subKey, gotSub, wantSub)
		}
	}

	// Notation footer appended once at the end of body.elements.
	lastEl := bodyEls[len(bodyEls)-1].(map[string]any)
	if lastEl["tag"] != "div" || lastEl["element_id"] != auditRedactedElementID {
		t.Fatalf("expected notation footer element, got %#v", lastEl)
	}
	noteText := lastEl["text"].(map[string]any)
	if noteText["content"] != note || noteText["text_size"] != "notation" || noteText["text_color"] != "grey" {
		t.Fatalf("unexpected notation footer text: %#v", noteText)
	}

	// Fallback text is redacted in sync.
	for _, secret := range []string{"alice@example.com", "13800138000", validID, validUnionPay} {
		if strings.Contains(redactedFB, secret) {
			t.Fatalf("redactedFallback still contains %q: %q", secret, redactedFB)
		}
	}

	// Strict idempotency on second pass.
	secondCard, secondFB, secondHits := RedactCardJSON(redactedCard, redactedFB, nil, note)
	if secondHits != 0 || secondCard != redactedCard || secondFB != redactedFB {
		t.Fatalf("second RedactCardJSON not idempotent: hits=%d cardEq=%v fbEq=%v",
			secondHits, secondCard == redactedCard, secondFB == redactedFB)
	}
}

func TestRedactCardJSONExactCategoryAndFallbackToAll(t *testing.T) {
	// Card with both email and phone: requesting only EMAIL_ADDRESS redacts only email.
	bothCard := `{"schema":"2.0","body":{"elements":[{"tag":"markdown","content":"mail alice@example.com tel 13800138000"}]}}`
	redCard, redFB, hits := RedactCardJSON(bothCard, "mail alice@example.com tel 13800138000", []string{AuditCategoryEmail}, "masked")
	if hits != 1 {
		t.Fatalf("exact email hits = %d, want 1", hits)
	}
	if strings.Contains(redCard, "alice@example.com") {
		t.Fatalf("email was not redacted: %s", redCard)
	}
	if !strings.Contains(redCard, "13800138000") || !strings.Contains(redFB, "13800138000") {
		t.Fatalf("phone should stay untouched when EMAIL_ADDRESS matched: card=%s fb=%s", redCard, redFB)
	}

	// Card with only phone: requesting EMAIL_ADDRESS gets 0 hits and falls back to all categories.
	phoneOnlyCard := `{"schema":"2.0","body":{"elements":[{"tag":"markdown","content":"tel 13800138000"}]}}`
	redCard2, redFB2, hits2 := RedactCardJSON(phoneOnlyCard, "tel 13800138000", []string{AuditCategoryEmail}, "masked")
	if hits2 != 1 {
		t.Fatalf("fallback-to-all hits = %d, want 1", hits2)
	}
	if strings.Contains(redCard2, "13800138000") || strings.Contains(redFB2, "13800138000") {
		t.Fatalf("phone should be redacted on 0-hit exact-category fallback: card=%s fb=%s", redCard2, redFB2)
	}

	// Clean card: 0 hits across all categories -> returns inputs unchanged without appending note.
	cleanCard := `{"schema":"2.0","body":{"elements":[{"tag":"markdown","content":"all clear"}]}}`
	redCard3, redFB3, hits3 := RedactCardJSON(cleanCard, "all clear", []string{AuditCategoryEmail}, "masked")
	if hits3 != 0 || redCard3 != cleanCard || redFB3 != "all clear" {
		t.Fatalf("clean card mutated: hits=%d card=%s fb=%s", hits3, redCard3, redFB3)
	}
}

func TestRedactCardJSONTableAndMailtoAndSchema10(t *testing.T) {
	// Card 2.0 table with a column named "name" (same as structural key) and markdown column.
	tableCard := `{
		"schema": "2.0",
		"body": {
			"elements": [{
				"tag": "table",
				"columns": [
					{"name": "name", "display_name": "Owner", "data_type": "text"},
					{"name": "details", "display_name": "Details", "data_type": "lark_md"}
				],
				"rows": [
					{"name": "alice@example.com", "details": "Reach bob@example.org"}
				]
			}]
		}
	}`
	red, _, hits := RedactCardJSON(tableCard, "", []string{AuditCategoryEmail}, "masked")
	if hits != 2 {
		t.Fatalf("table hits = %d, want 2", hits)
	}
	if strings.Contains(red, "alice@example.com") || strings.Contains(red, "bob@example.org") {
		t.Fatalf("table cells not redacted: %s", red)
	}
	// Plain text cell uses *, markdown cell uses \*.
	if !strings.Contains(red, `"name":"******example.com"`) {
		t.Fatalf("plain table cell expected unescaped stars: %s", red)
	}
	if !strings.Contains(red, `\\*\\*\\*\\*example.org`) {
		t.Fatalf("markdown table cell expected escaped stars: %s", red)
	}

	// Card 1.0 schema with elements at root and mailto link key.
	v1Card := `{"elements":[{"tag":"div","text":{"tag":"plain_text","content":"contact a@example.com"},"extra":{"tag":"button","url":"mailto:b@example.com"}}]}`
	redV1, _, hitsV1 := RedactCardJSON(v1Card, "", []string{AuditCategoryEmail}, "masked")
	if hitsV1 != 2 {
		t.Fatalf("v1 hits = %d, want 2", hitsV1)
	}
	if strings.Contains(redV1, "a@example.com") || strings.Contains(redV1, "b@example.com") {
		t.Fatalf("v1 card not redacted: %s", redV1)
	}
	if !strings.Contains(redV1, `"tag":"note"`) {
		t.Fatalf("v1 card missing note element: %s", redV1)
	}
}
