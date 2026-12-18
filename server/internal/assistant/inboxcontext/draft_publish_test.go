package inboxcontext

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

func TestDraftPublishContextAndDecode(t *testing.T) {
	if pub, txt, by := DraftPublish(context.Background()); pub || txt != "" || by != "" {
		t.Fatalf("bare context = (%v, %q, %q), want (false, \"\", \"\")", pub, txt, by)
	}
	ctx := WithDraftPublish(context.Background(), "  I will check after lunch.  ", "work-context")
	if pub, txt, by := DraftPublish(ctx); !pub || txt != "I will check after lunch." || by != "work-context" {
		t.Fatalf("WithDraftPublish = (%v, %q, %q), want (true, trimmed, work-context)", pub, txt, by)
	}

	ins, txt, pub := DecodeDraftRequest(strings.NewReader(`{"instruction":"tell Alex later","text":"  After lunch  ","publish_suggestion":true}`))
	if ins != "tell Alex later" || txt != "After lunch" || !pub {
		t.Fatalf("DecodeDraftRequest = (%q, %q, %v)", ins, txt, pub)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/id/draft", strings.NewReader(`{"instruction":"later","text":"After lunch","publish_suggestion":true}`))
	req.Header.Set(assistantwire.RoleHeader, "extension")
	req.Header.Set(assistantwire.ExtensionHeader, "work-context")
	dctx, gotIns := DraftRequestContext(context.Background(), req)
	if gotIns != "later" {
		t.Fatalf("DraftRequestContext instruction = %q", gotIns)
	}
	if p, fb, by := DraftPublish(dctx); !p || fb != "After lunch" || by != "work-context" {
		t.Fatalf("DraftRequestContext publish = (%v, %q, %q)", p, fb, by)
	}
}

func TestCompleteOrFallbackDraftAndResponseHelpers(t *testing.T) {
	errUnconf := errors.New("unconfigured")
	isUnconf := func(err error) bool { return errors.Is(err, errUnconf) }

	// Direct fallback when no instruction is given and publish_suggestion=true.
	pctx := WithDraftPublish(context.Background(), "Will check by 2pm.", "work-context")
	got, err := CompleteOrFallbackDraft(pctx, "", false, func() (string, error) {
		t.Fatal("complete should not run when direct fallback applies")
		return "", nil
	}, isUnconf)
	if err != nil || got != "Will check by 2pm." {
		t.Fatalf("direct fallback = (%q, %v)", got, err)
	}

	// Model unconfigured falls back to supplied text when publish_suggestion=true.
	got, err = CompleteOrFallbackDraft(pctx, "tell them 2pm", false, func() (string, error) {
		return "", errUnconf
	}, isUnconf)
	if err != nil || got != "Will check by 2pm." {
		t.Fatalf("unconfigured fallback = (%q, %v)", got, err)
	}

	// WriteDraftSuccess encodes text + optional suggestion_version.
	rec := httptest.NewRecorder()
	WriteDraftSuccess(rec, "Hello", 3)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"suggestion_version":3`) {
		t.Fatalf("WriteDraftSuccess = %d %s", rec.Code, rec.Body.String())
	}

	// AIVisibleFilterConfig fails closed with 503 when config cannot be loaded.
	rec2 := httptest.NewRecorder()
	cfg, prov, ok := AIVisibleFilterConfig(rec2, context.Background(), true, func(context.Context) (*assistantwire.InboxVisibilityConfig, error) {
		return nil, errors.New("db down")
	}, nil, errors.New("inbox unavailable"))
	if ok || cfg != nil || prov != nil || rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("AIVisibleFilterConfig failure = (%v, %v, %v, %d)", cfg, prov, ok, rec2.Code)
	}
}

func TestItemMentionedAndIsExtensionRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   string
		lark   *assistantwire.InboxLark
		doc    *assistantwire.InboxDoc
		moment *assistantwire.InboxMoment
		want   bool
	}{
		{"lark_at_me", "mention", &assistantwire.InboxLark{AtMe: true}, nil, nil, true},
		{"lark_at_all_only", "mention", &assistantwire.InboxLark{AtAll: true, MentionPosition: "12"}, nil, nil, false},
		{"lark_at_all_and_at_me", "mention", &assistantwire.InboxLark{AtAll: true, AtMe: true, MentionPosition: "14"}, nil, nil, true},
		{"lark_mention_pos_without_at_all", "group", &assistantwire.InboxLark{MentionPosition: "15"}, nil, nil, true},
		{"lark_plain_group", "group", &assistantwire.InboxLark{IsGroup: true}, nil, nil, false},
		{"doc_mention", "doc", nil, &assistantwire.InboxDoc{Notice: "mention"}, nil, true},
		{"doc_comment", "doc", nil, &assistantwire.InboxDoc{Notice: "comment"}, nil, false},
		{"moment_at_in_comment", "moment", nil, nil, &assistantwire.InboxMoment{Notice: "atInComment"}, true},
		{"moment_comment", "moment", nil, nil, &assistantwire.InboxMoment{Notice: "comment"}, false},
		{"generic_connector_mention", "mention", nil, nil, nil, true},
		{"generic_connector_group", "group", nil, nil, nil, false},
	} {
		if got := ItemMentioned(tc.kind, tc.lark, tc.doc, tc.moment); got != tc.want {
			t.Errorf("%s: ItemMentioned() = %v, want %v", tc.name, got, tc.want)
		}
	}

	reqFull := httptest.NewRequest(http.MethodGet, "/api/v1/inbox", nil)
	reqFull.Header.Set(assistantwire.RoleHeader, "full")
	if IsExtensionRequest(reqFull) {
		t.Fatal("full-role request classified as extension")
	}
	reqExtRole := httptest.NewRequest(http.MethodGet, "/api/v1/inbox", nil)
	reqExtRole.Header.Set(assistantwire.RoleHeader, "extension")
	if !IsExtensionRequest(reqExtRole) {
		t.Fatal("extension-role request not classified as extension")
	}
	reqExtHeader := httptest.NewRequest(http.MethodGet, "/api/v1/inbox", nil)
	reqExtHeader.Header.Set(assistantwire.RoleHeader, "full")
	reqExtHeader.Header.Set(assistantwire.ExtensionHeader, "work-context")
	if !IsExtensionRequest(reqExtHeader) {
		t.Fatal("request with ExtensionHeader not classified as extension")
	}
}

func TestCheckExtensionSuggestionConfirmAndChainText(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox/id/suggestion", nil)
	req.Header.Set(assistantwire.RoleHeader, "extension")
	rec := httptest.NewRecorder()
	if CheckExtensionSuggestionConfirm(rec, req, "confirm", "confirm") {
		t.Fatal("extension confirm should be refused")
	}
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), CodeExtensionConfirmForbidden) ||
		!strings.Contains(rec.Body.String(), "extensions cannot confirm inbox suggestions") {
		t.Fatalf("unexpected extension confirm refusal: %d %s", rec.Code, rec.Body.String())
	}
	en := i18n.Localize(errExtensionConfirmForbidden, i18n.En)
	zh := i18n.Localize(errExtensionConfirmForbidden, i18n.ZhHans)
	ja := i18n.Localize(errExtensionConfirmForbidden, i18n.Ja)
	const key = "inbox-errors.extension_confirm_forbidden"
	if en == "" || en != i18n.T(i18n.En, key) || zh == "" || zh != i18n.T(i18n.ZhHans, key) || zh == en || ja == "" || ja != i18n.T(i18n.Ja, key) || ja == en {
		t.Fatalf("confirm_forbidden translations invalid: en=%q zh=%q ja=%q", en, zh, ja)
	}
	zhRec := httptest.NewRecorder()
	if CheckExtensionSuggestionConfirm(langRecorder{ResponseRecorder: zhRec, lang: i18n.ZhHans}, req, "confirm", "confirm") {
		t.Fatal("zh-Hans extension confirm should be refused")
	}
	if wantZh := i18n.T(i18n.ZhHans, key); !strings.Contains(zhRec.Body.String(), wantZh) {
		t.Fatalf("zh-Hans confirm refusal body = %s, want %q", zhRec.Body.String(), wantZh)
	}
	if got := SuggestedReplyChainText(i18n.En, "", ""); got != i18n.T(i18n.En, "assistant-inbox_chain.suggested_reply") {
		t.Fatalf("assistant chain text = %q", got)
	}
	if got := SuggestedReplyChainText(i18n.En, "work-context", "Work Helper"); !strings.Contains(got, "Work Helper") || strings.Contains(got, "Assistant") {
		t.Fatalf("extension chain text = %q, want extension label without Assistant", got)
	}
	if got := SuggestedReplyChainText(i18n.ZhHans, "work-context", ""); !strings.Contains(got, "work-context") {
		t.Fatalf("zh-Hans fallback extension chain text = %q, want extension id", got)
	}
}

type langRecorder struct {
	*httptest.ResponseRecorder
	lang i18n.Lang
}

func (r langRecorder) Lang() i18n.Lang { return r.lang }
