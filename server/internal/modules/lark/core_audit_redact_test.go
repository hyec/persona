package lark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/botcard"
	"github.com/nwverse/persona/server/internal/i18n"
)

type auditRetryCall struct {
	method   string
	content  string
	fallback string
	key      string
}

type auditRetryScriptHost struct {
	Host
	postErrs        []error
	postContentErrs []error
	calls           []auditRetryCall
}

func (h *auditRetryScriptHost) Post(_ context.Context, _ assistantwire.ChannelTarget, _ string, card *botcard.Card, fallback, key string) (string, error) {
	content := ""
	if card != nil {
		content = card.JSON()
	}
	h.calls = append(h.calls, auditRetryCall{method: "Post", content: content, fallback: fallback, key: key})
	if len(h.postErrs) == 0 {
		return fmt.Sprintf("om_post_%d", len(h.calls)), nil
	}
	err := h.postErrs[0]
	h.postErrs = h.postErrs[1:]
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("om_post_%d", len(h.calls)), nil
}

func (h *auditRetryScriptHost) PostContent(_ context.Context, _ assistantwire.ChannelTarget, _ string, content, fallback, key string) (string, error) {
	h.calls = append(h.calls, auditRetryCall{method: "PostContent", content: content, fallback: fallback, key: key})
	if len(h.postContentErrs) == 0 {
		return fmt.Sprintf("om_redacted_%d", len(h.calls)), nil
	}
	err := h.postContentErrs[0]
	h.postContentErrs = h.postContentErrs[1:]
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("om_redacted_%d", len(h.calls)), nil
}

func TestCoreBotPostToAuditRedactRetrySucceeds(t *testing.T) {
	svc := newTestService(t, newFakeHub())
	svc.lang = string(i18n.En)
	auditErr := &botcard.APIError{
		Op:   "send",
		Code: 230028,
		Msg:  "The messages do NOT pass the audit, ext=contain sensitive data: EMAIL_ADDRESS",
	}
	h := &auditRetryScriptHost{
		Host:            svc,
		postErrs:        []error{auditErr},
		postContentErrs: []error{nil},
	}
	c := core{h: host{h, given(svc)}, t: &turns{h: host{h, given(svc)}}}

	const rawEmail = "author@example.com"
	card := botcard.NewCard("Commit summary", botcard.Blue, "Co-Authored-By: "+rawEmail).
		Markdown("Co-Authored-By: Dev <" + rawEmail + ">").
		Buttons(botcard.Btn("Inspect", botcard.Default, map[string]any{"a": "inspect", "email": rawEmail}))
	longKey := strings.Repeat("k", 48)

	mid, err := c.botPostTo(t.Context(), feishuTarget{}, "om_parent", card, "Fallback "+rawEmail, longKey)
	if err != nil {
		t.Fatalf("botPostTo error = %v, want nil", err)
	}
	if mid != "om_redacted_2" {
		t.Fatalf("message_id = %q, want om_redacted_2", mid)
	}
	if len(h.calls) != 2 {
		t.Fatalf("calls = %d, want 2 (Post + PostContent redacted retry)", len(h.calls))
	}
	retry := h.calls[1]
	if retry.method != "PostContent" {
		t.Fatalf("second call = %s, want PostContent", retry.method)
	}
	if len(retry.key) > maxAuditRetryUUIDLen || !strings.HasSuffix(retry.key, ":redacted") {
		t.Fatalf("derived retry key = %q (len=%d), want <=%d with :redacted suffix", retry.key, len(retry.key), maxAuditRetryUUIDLen)
	}
	if strings.Contains(retry.fallback, rawEmail) {
		t.Fatalf("redacted fallback leaked email: %q", retry.fallback)
	}
	if err := botcard.ValidateCardNesting(retry.content); err != nil {
		t.Fatalf("redacted card nesting invalid: %v\n%s", err, retry.content)
	}
	wantNote := i18n.T(i18n.En, "assistant-feishu_cards.sensitive_redacted_note")
	if !strings.Contains(retry.content, wantNote) {
		t.Fatalf("redacted card missing notation note %q:\n%s", wantNote, retry.content)
	}
	// Verify display markdown and summary lost the email while callback value kept it.
	var parsed map[string]any
	if err := json.Unmarshal([]byte(retry.content), &parsed); err != nil {
		t.Fatalf("invalid redacted card JSON: %v", err)
	}
	els := parsed["body"].(map[string]any)["elements"].([]any)
	md := els[0].(map[string]any)["content"].(string)
	if strings.Contains(md, rawEmail) {
		t.Fatalf("markdown still contains raw email: %q", md)
	}
	if summary := parsed["config"].(map[string]any)["summary"].(map[string]any)["content"].(string); strings.Contains(summary, rawEmail) {
		t.Fatalf("summary still contains raw email: %q", summary)
	}
	// Callback value inside column_set -> column -> button -> behaviors -> value must stay untouched.
	if !strings.Contains(retry.content, `"email":"`+rawEmail+`"`) {
		t.Fatalf("callback payload did not preserve email field:\n%s", retry.content)
	}
	// Logs must record category/count only and never the raw sensitive value.
	svc.tmu.Lock()
	joinedLogs := strings.Join(svc.logs, "\n")
	svc.tmu.Unlock()
	if strings.Contains(joinedLogs, rawEmail) {
		t.Fatalf("logs leaked raw sensitive value:\n%s", joinedLogs)
	}
	if !strings.Contains(joinedLogs, "categories=EMAIL_ADDRESS") || !strings.Contains(joinedLogs, "hits=") {
		t.Fatalf("logs missing category/hit count:\n%s", joinedLogs)
	}
}

func TestCoreBotPostToAuditRedactRetryStillRejectedFallsBack(t *testing.T) {
	svc := newTestService(t, newFakeHub())
	svc.lang = string(i18n.En)
	auditErr := &botcard.APIError{
		Op:   "send",
		Code: 230028,
		Msg:  "The messages do NOT pass the audit, ext=contain sensitive data: EMAIL_ADDRESS",
	}
	h := &auditRetryScriptHost{
		Host:            svc,
		postErrs:        []error{auditErr, nil},
		postContentErrs: []error{auditErr},
	}
	c := core{h: host{h, given(svc)}, t: &turns{h: host{h, given(svc)}}}

	card := botcard.NewCard("Note", botcard.Blue, "Note").Markdown("Contact alice@example.com")
	mid, err := c.botPostTo(t.Context(), feishuTarget{}, "", card, "Contact alice@example.com", "k1")
	if err != nil {
		t.Fatalf("botPostTo error = %v, want nil after safe fallback", err)
	}
	if mid != "om_post_3" {
		t.Fatalf("message_id = %q, want om_post_3", mid)
	}
	if len(h.calls) != 3 {
		t.Fatalf("calls = %d, want 3 (Post, PostContent redacted, Post safe fallback)", len(h.calls))
	}
	if h.calls[1].method != "PostContent" || h.calls[1].key != "k1:redacted" {
		t.Fatalf("unexpected call 2: %+v", h.calls[1])
	}
	if h.calls[2].method != "Post" || h.calls[2].key != "k1:sensitive" {
		t.Fatalf("unexpected call 3: %+v", h.calls[2])
	}
	notice := i18n.T(i18n.En, "assistant-feishu_cards.sensitive_card_notice")
	if !strings.Contains(h.calls[2].content, notice) {
		t.Fatalf("call 3 missing sensitive fallback notice:\n%s", h.calls[2].content)
	}
}

func TestCoreBotPostToAuditZeroHitsFallsBackDirectly(t *testing.T) {
	svc := newTestService(t, newFakeHub())
	svc.lang = string(i18n.En)
	auditErr := &botcard.APIError{
		Op:   "send",
		Code: 230028,
		Msg:  "The messages do NOT pass the audit",
	}
	h := &auditRetryScriptHost{
		Host:     svc,
		postErrs: []error{auditErr, nil},
	}
	c := core{h: host{h, given(svc)}, t: &turns{h: host{h, given(svc)}}}

	card := botcard.NewCard("Clean", botcard.Blue, "Clean").Markdown("No structured PII patterns here")
	mid, err := c.botPostTo(t.Context(), feishuTarget{}, "", card, "No structured PII patterns here", "k0")
	if err != nil {
		t.Fatalf("botPostTo error = %v, want nil", err)
	}
	if mid != "om_post_2" {
		t.Fatalf("message_id = %q, want om_post_2", mid)
	}
	if len(h.calls) != 2 {
		t.Fatalf("calls = %d, want 2 (skip PostContent retry on 0 hits)", len(h.calls))
	}
	if h.calls[1].method != "Post" || h.calls[1].key != "k0:sensitive" {
		t.Fatalf("expected direct safe fallback Post, got %+v", h.calls[1])
	}
}

func TestCoreBotPostToAuditRedactRetrySendNotStartedPassthrough(t *testing.T) {
	svc := newTestService(t, newFakeHub())
	svc.lang = string(i18n.En)
	auditErr := &botcard.APIError{
		Op:   "send",
		Code: 230028,
		Msg:  "The messages do NOT pass the audit, ext=contain sensitive data: EMAIL_ADDRESS",
	}
	fenceErr := notStartedSend{errors.New("writer lease lost")}
	h := &auditRetryScriptHost{
		Host:            svc,
		postErrs:        []error{auditErr},
		postContentErrs: []error{fmt.Errorf("post content: %w", fenceErr)},
	}
	c := core{h: host{h, given(svc)}, t: &turns{h: host{h, given(svc)}}}

	card := botcard.NewCard("Note", botcard.Blue, "Note").Markdown("Contact alice@example.com")
	_, err := c.botPostTo(t.Context(), feishuTarget{}, "", card, "Contact alice@example.com", "kf")
	if !errors.Is(err, fenceErr) {
		t.Fatalf("botPostTo error = %v, want %v", err, fenceErr)
	}
	if len(h.calls) != 2 {
		t.Fatalf("calls = %d, want 2 (must stop immediately on SendNotStarted)", len(h.calls))
	}
}

func TestCoreBotPostToAuditRedactRetryTransientErrorDoesNotFallback(t *testing.T) {
	svc := newTestService(t, newFakeHub())
	svc.lang = string(i18n.En)
	auditErr := &botcard.APIError{
		Op:   "send",
		Code: 230028,
		Msg:  "The messages do NOT pass the audit, ext=contain sensitive data: EMAIL_ADDRESS",
	}
	transientErr := errors.New("gateway timeout")
	h := &auditRetryScriptHost{
		Host:            svc,
		postErrs:        []error{auditErr},
		postContentErrs: []error{transientErr},
	}
	c := core{h: host{h, given(svc)}, t: &turns{h: host{h, given(svc)}}}

	card := botcard.NewCard("Note", botcard.Blue, "Note").Markdown("Contact alice@example.com")
	_, err := c.botPostTo(t.Context(), feishuTarget{}, "", card, "Contact alice@example.com", "kt")
	if !errors.Is(err, transientErr) {
		t.Fatalf("botPostTo error = %v, want %v", err, transientErr)
	}
	if len(h.calls) != 2 {
		t.Fatalf("calls = %d, want 2 (transient retry failure must not degrade to empty safe card)", len(h.calls))
	}
}
