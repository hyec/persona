package larkxdm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestReviewPromptCarriesBoundaryAndCustomGuidance(t *testing.T) {
	got := prompts.RenderLarkxDMReview(prompts.LarkxDMReview{
		Language: "English", OwnerNote: "Project progress may be answered directly.",
		CustomPrompt: "Prefer allow for release dates already announced.",
	})
	for _, want := range []string{
		"Owner answer boundary", "Project progress may be answered directly.",
		"Owner's supplementary review guidance", "Prefer allow for release dates already announced.",
		"never overrides the hard safety rules",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("review prompt missing %q:\n%s", want, got)
		}
	}
}

func TestReviewPromptEmptyKeepsBuiltInShape(t *testing.T) {
	got := prompts.RenderLarkxDMReview(prompts.LarkxDMReview{Language: "English"})
	if strings.Contains(got, "Owner answer boundary") || strings.Contains(got, "Owner's supplementary") {
		t.Fatalf("empty owner guidance must render no extra sections: %s", got)
	}
	if !strings.Contains(got, `{"action":"allow|confirm|block"`) {
		t.Fatalf("built-in JSON contract missing: %s", got)
	}
}

// The live model path must actually receive the resolved boundary and custom prompt in its system prompt.
func TestReviewModelPassesBoundaryAndCustomPrompt(t *testing.T) {
	s, h, rec := newTestService("auto")
	rec.Review = "model_and_rules"
	rec.OwnerBoundary = "Alpha project status is public."
	rec.ReviewPrompt = "Allow already-announced milestones."
	res := call(s, rec, "Alpha is on track for the announced milestone.")
	if res.IsError || len(h.answerSends()) != 1 {
		t.Fatalf("safe answer should send: %+v sends=%+v", res, h.sends)
	}
	if len(h.reviewSystems) != 1 {
		t.Fatalf("review calls = %d, want 1", len(h.reviewSystems))
	}
	sys := h.reviewSystems[0]
	if !strings.Contains(sys, "Alpha project status is public.") || !strings.Contains(sys, "Allow already-announced milestones.") {
		t.Fatalf("review system prompt missing owner guidance:\n%s", sys)
	}
}

func TestHoldNoticeSentAtMostOncePerRequest(t *testing.T) {
	s, h, rec := newTestService("all_confirm")
	if res := call(s, rec, "a draft for approval"); res.IsError {
		t.Fatal(res)
	}
	if err := s.holdDraft(context.Background(), rec.Key, "second held draft", "possible_credential"); err.IsError {
		t.Fatalf("second hold failed: %+v", err)
	}
	if n := len(h.noticeSends()); n != 1 {
		t.Fatalf("hold notices = %d, want exactly 1: %+v", n, h.sends)
	}
	if h.decisions != 2 {
		t.Fatalf("second hold raises a fresh card; decisions=%d want 2", h.decisions)
	}
}

func TestHoldNoticeUsesCustomCopy(t *testing.T) {
	s, h, rec := newTestService("all_confirm")
	rec.HoldNotice = "Custom wait line."
	if res := call(s, rec, "draft"); res.IsError {
		t.Fatal(res)
	}
	notices := h.noticeSends()
	if len(notices) != 1 || notices[0]["text"] != "Custom wait line." {
		t.Fatalf("custom notice not sent verbatim: %+v", notices)
	}
}

func TestHoldNoticeLanguageFollowsQuestionScript(t *testing.T) {
	zh := holdNoticeText(&testHost{}, context.Background(), "项目进展如何？", "", "possible_credential")
	if !strings.Contains(zh, "问题已收到") {
		t.Fatalf("zh notice = %q", zh)
	}
	ja := holdNoticeText(&testHost{}, context.Background(), "プロジェクトの進捗は？", "", "possible_credential")
	if !strings.Contains(ja, "メッセージを受け取りました") {
		t.Fatalf("ja notice = %q", ja)
	}
	en := holdNoticeText(&testHost{}, context.Background(), "What is the project status?", "", "possible_credential")
	if !strings.Contains(en, "Thanks for your message") {
		t.Fatalf("en notice = %q", en)
	}
}

// all_confirm holds a clean draft with no finding: the built-in line must stay neutral and must not claim the
// message contained sensitive information, in every shipped language.
func TestHoldNoticeAllConfirmUsesNeutralCopy(t *testing.T) {
	cases := []struct {
		question string
		want     string
	}{
		{"项目进展如何？", "已收到，本人确认后"},
		{"プロジェクトの進捗は？", "本人の確認後"},
		{"What is the project status?", "queued for the owner's confirmation"},
	}
	for _, tc := range cases {
		got := holdNoticeText(&testHost{}, context.Background(), tc.question, "", "manual_approval_required")
		if !strings.Contains(got, tc.want) {
			t.Fatalf("neutral notice for %q = %q, want substring %q", tc.question, got, tc.want)
		}
	}
	for _, sensitive := range []string{"需要本人确认的信息", "needs the owner's confirmation, so", "確認が必要な情報を含む"} {
		got := holdNoticeText(&testHost{}, context.Background(), "project status", "", "manual_approval_required")
		if strings.Contains(got, sensitive) {
			t.Fatalf("neutral notice must not claim a sensitive finding, got %q", got)
		}
	}
	// A custom notice still wins over the reason-specific built-in line.
	if got := holdNoticeText(&testHost{}, context.Background(), "项目", "Custom wait.", "manual_approval_required"); got != "Custom wait." {
		t.Fatalf("custom copy must win: %q", got)
	}
}

// End-to-end wiring: an all_confirm hold of an otherwise clean draft passes manual_approval_required and the
// visitor receives the neutral built-in line, not the wording that assumes a sensitive finding.
func TestAllConfirmHoldSendsNeutralBuiltInNotice(t *testing.T) {
	s, h, rec := newTestService("all_confirm")
	if res := call(s, rec, "a perfectly ordinary draft"); res.IsError {
		t.Fatal(res)
	}
	notices := h.noticeSends()
	if len(notices) != 1 {
		t.Fatalf("notices = %d, want 1: %+v", len(notices), h.sends)
	}
	text, _ := notices[0]["text"].(string)
	if !strings.Contains(text, "已收到，本人确认后") {
		t.Fatalf("all_confirm notice must use the neutral built-in copy, got %q", text)
	}
}

func TestManualApprovalRequiredHasReasonText(t *testing.T) {
	zh := ReasonText(i18n.ZhHans, "manual_approval_required")
	if !strings.Contains(zh, "manual_approval_required") || !strings.Contains(zh, "所有访客回复") {
		t.Fatalf("zh manual reason missing label/code: %q", zh)
	}
	en := ReasonText(i18n.En, "manual_approval_required")
	if !strings.Contains(en, "manual_approval_required") || !strings.Contains(en, "every guest reply") {
		t.Fatalf("en manual reason missing label/code: %q", en)
	}
}

func TestReasonTextKnownAndUnknownCodes(t *testing.T) {
	zh := ReasonText(i18n.ZhHans, "internal_release_details")
	if !strings.Contains(zh, "internal_release_details") || !strings.Contains(zh, "未公开") {
		t.Fatalf("zh reason text missing explanation/code: %q", zh)
	}
	en := ReasonText(i18n.En, "possible_credential")
	if !strings.Contains(en, "possible_credential") || !strings.Contains(en, "credentials") {
		t.Fatalf("en reason text missing explanation/code: %q", en)
	}
	if got := ReasonText(i18n.ZhHans, "weird_model_code_xyz"); got != "weird_model_code_xyz" {
		t.Fatalf("unknown code must pass through verbatim, got %q", got)
	}
	if ReasonText(i18n.ZhHans, "") != "" {
		t.Fatal("empty code must render empty")
	}
}

func TestDecisionCardBackgroundShowsReason(t *testing.T) {
	s, h, rec := newTestService("auto")
	rec.Review = "model_and_rules"
	s.SetReviewForTest(func(context.Context, string, string) (reviewDecision, error) {
		return reviewDecision{Action: "confirm", Reason: "internal_release_details"}, nil
	})
	if res := call(s, rec, "internal release detail draft"); res.IsError {
		t.Fatal(res)
	}
	if len(h.backgrounds) != 1 {
		t.Fatalf("backgrounds = %d", len(h.backgrounds))
	}
	bg := h.backgrounds[0]
	if !strings.Contains(bg, "internal_release_details") || !strings.Contains(bg, "未公开") {
		t.Fatalf("card background must show the reason code and explanation:\n%s", bg)
	}
}

// A review-model outage that falls back to confirmation (on_review_error=confirm) has no concrete sensitive finding:
// the deterministic rules already passed, so the visitor must get the neutral queued wording, not the line claiming
// the message contains information needing confirmation.
func TestReviewUnavailableConfirmUsesNeutralNotice(t *testing.T) {
	s, h, rec := newTestService("auto")
	rec.Review = "model_and_rules"
	rec.OnReviewError = "confirm"
	s.SetReviewForTest(func(context.Context, string, string) (reviewDecision, error) {
		return reviewDecision{}, errors.New("review model timeout")
	})
	if res := call(s, rec, "ordinary project status update"); res.IsError {
		t.Fatal(res)
	}
	notices := h.noticeSends()
	if len(notices) != 1 {
		t.Fatalf("review_unavailable hold must send one notice: %+v", h.sends)
	}
	text, _ := notices[0]["text"].(string)
	if !strings.Contains(text, "已收到，本人确认后") {
		t.Fatalf("review_unavailable notice must be neutral, got %q", text)
	}
	if strings.Contains(text, "需要本人确认的信息") {
		t.Fatalf("review_unavailable notice must not imply a sensitive finding, got %q", text)
	}
	if got := holdNoticeText(&testHost{}, context.Background(), "project status", "", "review_unavailable"); !strings.Contains(got, "queued for the owner's confirmation") {
		t.Fatalf("en review_unavailable notice = %q", got)
	}
}

// While RaiseDecision is in flight, a newer visitor message can replace the slot. The in-flight hold must detect the
// replacement, withdraw its freshly created orphan card, and never send the placeholder for the stale request.
func TestHoldDraftReplacedDuringDecisionSendsNoStaleNotice(t *testing.T) {
	s, h, rec := newTestService("all_confirm")
	entered, release := make(chan struct{}), make(chan struct{})
	h.raiseHook = func(context.Context, assistantwire.OutsideDecisionRequest) (string, error) {
		close(entered)
		<-release
		h.decisions++
		return "decision_stale", nil
	}
	done := make(chan proto.ToolResult, 1)
	go func() { done <- s.holdDraft(context.Background(), rec.Key, "stale draft", "possible_credential") }()
	<-entered
	turn := assistantwire.LarkxDMGuestTurn{RequestID: "om_2", ChatID: "oc_dm", SenderID: "u_guest",
		Question: "new question", Mode: "all_confirm", Review: "rules", MaxAnswer: 1000,
		ExpiresAt: time.Now().Add(time.Hour)}
	if err := s.Start(context.Background(), turn); err != nil {
		t.Fatal(err)
	}
	close(release)
	res := <-done
	if !res.IsError {
		t.Fatalf("replaced hold must return a non-send tool result, got %+v", res)
	}
	if len(h.noticeSends()) != 0 {
		t.Fatalf("stale hold must not send a placeholder: %+v", h.sends)
	}
	if len(h.answerSends()) != 0 {
		t.Fatalf("stale hold must not send an answer: %+v", h.sends)
	}
	if len(h.withdrawn) != 1 || h.withdrawn[0] != "decision_stale" {
		t.Fatalf("orphan card must be withdrawn once, got %+v", h.withdrawn)
	}
	current := s.book.records[rec.Key]
	if current.RequestID != "om_2" || current.State != stateAsked || current.DecisionID != "" {
		t.Fatalf("new request record must remain untouched: %+v", current)
	}
}

// If the owner already resolved the request while RaiseDecision was in flight, the in-flight hold must not send a
// duplicate waiting notice and must withdraw its own orphan card.
func TestHoldDraftAlreadyDecidedDuringDecisionSendsNoNotice(t *testing.T) {
	s, h, rec := newTestService("all_confirm")
	entered, release := make(chan struct{}), make(chan struct{})
	h.raiseHook = func(context.Context, assistantwire.OutsideDecisionRequest) (string, error) {
		close(entered)
		<-release
		h.decisions++
		return "decision_stale", nil
	}
	done := make(chan proto.ToolResult, 1)
	go func() { done <- s.holdDraft(context.Background(), rec.Key, "draft", "manual_approval_required") }()
	<-entered
	// The owner approves the pending request (an earlier card) while the new card RPC is still outstanding.
	s.DecisionDecided(context.Background(), "larkx_dm:om_1", "send")
	close(release)
	res := <-done
	if !res.IsError {
		t.Fatalf("already-decided hold must return a non-send tool result, got %+v", res)
	}
	if len(h.noticeSends()) != 0 {
		t.Fatalf("already-decided hold must not send a placeholder: %+v", h.sends)
	}
	if len(h.answerSends()) != 1 {
		t.Fatalf("only the owner-approved draft may be sent once: %+v", h.sends)
	}
	if len(h.withdrawn) != 1 || h.withdrawn[0] != "decision_stale" {
		t.Fatalf("orphan card must be withdrawn once, got %+v", h.withdrawn)
	}
}

// The deferred Answering clear of an in-flight ReplyCall must not remove the delivery lock of a newer request that
// replaced the record while the old call was blocked in the decision RPC.
func TestReplyCallAnsweringLockStaysWithCurrentRequest(t *testing.T) {
	s, h, rec := newTestService("all_confirm")
	entered, release := make(chan struct{}), make(chan struct{})
	h.raiseHook = func(context.Context, assistantwire.OutsideDecisionRequest) (string, error) {
		close(entered)
		<-release
		h.decisions++
		return "decision_old", nil
	}
	done := make(chan proto.ToolResult, 1)
	go func() { done <- call(s, rec, "old draft") }()
	<-entered
	turn := assistantwire.LarkxDMGuestTurn{RequestID: "om_2", ChatID: "oc_dm", SenderID: "u_guest",
		Question: "new question", Mode: "all_confirm", Review: "rules", MaxAnswer: 1000,
		ExpiresAt: time.Now().Add(time.Hour)}
	if err := s.Start(context.Background(), turn); err != nil {
		t.Fatal(err)
	}
	// The new request's own ReplyCall takes the lock while the old call is still finishing.
	s.book.mu.Lock()
	s.book.records[rec.Key].Answering = true
	s.book.mu.Unlock()
	close(release)
	<-done
	s.book.mu.Lock()
	got := s.book.records[rec.Key]
	answering := got.Answering
	requestID := got.RequestID
	s.book.mu.Unlock()
	if requestID != "om_2" || !answering {
		t.Fatalf("old call's deferred unlock cleared the new request's lock: request=%s answering=%v", requestID, answering)
	}
}

// Terminal writes from a ReplyCall must be gated on its request still owning the slot; a replaced record must keep
// the new request's state.
func TestFinishRecordDoesNotClobberReplacedRequest(t *testing.T) {
	s, h, rec := newTestService("auto")
	b := s.larkxDMBook()
	b.mu.Lock()
	rec.RequestID, rec.State = "om_2", stateAsked
	_ = b.save(context.Background(), h)
	b.mu.Unlock()
	finishRecord(context.Background(), h, b, rec.Key, "om_1", stateSent, "model_allow")
	b.mu.Lock()
	got := b.records[rec.Key]
	defer b.mu.Unlock()
	if got.RequestID != "om_2" || got.State != stateAsked {
		t.Fatalf("stale finishRecord clobbered the replacement: %+v", got)
	}
}

func TestSendPayloadUsesDistinctHoldRef(t *testing.T) {
	answer := SendPayload("oc_dm", "om_1", "draft", SendClassAnswer)
	notice := SendPayload("oc_dm", "om_1", "wait", SendClassHoldNotice)
	if answer["ref"] != "larkxdm:om_1" {
		t.Fatalf("answer ref = %v", answer["ref"])
	}
	if notice["ref"] != "larkxdm-hold:om_1" {
		t.Fatalf("notice ref = %v", notice["ref"])
	}
	if notice["reply_to"] != "om_1" || notice["kind"] != "answer" {
		t.Fatalf("notice must still target the guest request: %+v", notice)
	}
}
