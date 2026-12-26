package codexask

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

// TestCodexApprovalOccurrenceTimestampSurvivesScans moved verbatim in intent
// from the node root codexask_mirror_test.go (#33387, W10-1a2). The node
// codexCards shell wrapped ApprovalCard + ApprovalBook.Ensure and used a
// wall-clock wait to make the reopened occurrence strictly later; the core
// test drives the same book with an explicit later scan time (zero sleep),
// preserving every assertion: an unchanged dialog keeps one id and one
// CreatedAt, and after the session is cleared a later scan is a new
// occurrence with the same card id but a strictly later CreatedAt.
func TestCodexApprovalOccurrenceTimestampSurvivesScans(t *testing.T) {
	book := &ApprovalBook{}
	agentKind, cwd := "codex", "/work/example"
	dialog := &screen.CodexApprovalDialog{Rev: "rev-1", Title: "Run command", Command: "printf ok"}
	session := "s1"

	first := ApprovalCard(session, agentKind, cwd, "Conversation", dialog)
	second := ApprovalCard(session, agentKind, cwd, "Conversation", dialog)
	first.CreatedAt = book.Ensure(session, first.ID, first.CreatedAt)
	second.CreatedAt = book.Ensure(session, second.ID, second.CreatedAt)
	if first.ID == "" || second.ID != first.ID || !second.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("unchanged dialog occurrence: first=%+v second=%+v", first, second)
	}

	// The dialog disappeared from the screen (approvalGone -> ClearSession);
	// the next scan sees it again at a later scan time.
	book.ClearSession(session)
	later := first.CreatedAt.Add(time.Second)
	third := ApprovalCard(session, agentKind, cwd, "Conversation", dialog)
	third.CreatedAt = book.Ensure(session, third.ID, later)
	if third.ID != first.ID || !third.CreatedAt.Equal(later) || !third.CreatedAt.After(first.CreatedAt) {
		t.Fatalf("later dialog must be a new occurrence: first=%+v third=%+v", first, third)
	}
}

func approvalRequestFromJSON(t *testing.T, params string) remoteRequest {
	t.Helper()
	var r remoteRequest
	if err := json.Unmarshal([]byte(params), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestExecPolicyAmendmentFromAdvertisedDecision(t *testing.T) {
	decision := ExecPolicyDecision{AcceptWithExecpolicyAmendment: ExecPolicyAmendment{ExecpolicyAmendment: []string{"git", "status"}}}
	encoded, err := json.Marshal(decision)
	if err != nil {
		t.Fatal(err)
	}
	for _, params := range []string{
		`{"proposedExecpolicyAmendment":["git","status"],"availableDecisions":["accept","decline",` + string(encoded) + `]}`,
		`{"availableDecisions":["accept","decline",` + string(encoded) + `]}`,
	} {
		r := approvalRequestFromJSON(t, params)
		var ix proto.Interaction
		a := r.ApprovalAmendments(&ix, "<codex-home>", i18n.Lang("en"))
		if len(a.exec) != 2 || a.exec[0] != "git" || a.exec[1] != "status" || ix.AlwaysLabel == "" {
			t.Fatalf("advertised prefix was not retained: %+v, card=%+v", a, ix)
		}
		if !strings.Contains(ix.Reason, "Changing a listed argument") || !strings.Contains(ix.Reason, "future sessions") {
			t.Fatalf("persistent scope is not disclosed: %q", ix.Reason)
		}
		yes := true
		decision := a.Approval(proto.Resolution{Allow: &yes, Always: true}, false)
		encoded, err := json.Marshal(decision)
		if err != nil || !json.Valid(encoded) {
			t.Fatalf("invalid amendment decision %+v: %v", decision, err)
		}
	}
}

func TestEmptyAdvertisedDecisionListOffersNothing(t *testing.T) {
	r := approvalRequestFromJSON(t, `{"availableDecisions":[],"proposedExecpolicyAmendment":["git","status"]}`)
	if r.OffersDecision("accept") || r.OffersDecision("decline") || r.OffersDecision("acceptForSession") {
		t.Fatal("an explicitly empty decision list offered a decision")
	}
	var ix proto.Interaction
	if a := r.ApprovalAmendments(&ix, "<codex-home>", i18n.Lang("en")); len(a.exec) != 0 || ix.AlwaysLabel != "" {
		t.Fatalf("empty decision list exposed Always: %+v, %+v", a, ix)
	}
	legacy := approvalRequestFromJSON(t, `{"proposedExecpolicyAmendment":["git","status"]}`)
	if !legacy.OffersDecision("accept") {
		t.Fatal("an omitted decision list lost legacy behavior")
	}
}

func TestConflictingExecPolicyPrefixesOfferNoAlways(t *testing.T) {
	first := ExecPolicyDecision{AcceptWithExecpolicyAmendment: ExecPolicyAmendment{ExecpolicyAmendment: []string{"go", "test"}}}
	second := ExecPolicyDecision{AcceptWithExecpolicyAmendment: ExecPolicyAmendment{ExecpolicyAmendment: []string{"go", "build"}}}
	firstJSON, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	secondJSON, err := json.Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	for _, params := range []string{
		`{"availableDecisions":["accept",` + string(firstJSON) + `,` + string(secondJSON) + `]}`,
		`{"proposedExecpolicyAmendment":["go","test"],"availableDecisions":["accept",` + string(secondJSON) + `]}`,
	} {
		r := approvalRequestFromJSON(t, params)
		var ix proto.Interaction
		if a := r.ApprovalAmendments(&ix, "<codex-home>", i18n.Lang("en")); len(a.exec) != 0 || ix.AlwaysLabel != "" {
			t.Fatalf("conflicting prefixes exposed Always: %+v, card=%+v", a, ix)
		}
	}

	consistent := approvalRequestFromJSON(t, `{"proposedExecpolicyAmendment":["go","test"],"availableDecisions":["accept",`+string(firstJSON)+`]}`)
	var ix proto.Interaction
	if a := consistent.ApprovalAmendments(&ix, "<codex-home>", i18n.Lang("en")); len(a.exec) != 2 || ix.AlwaysLabel == "" {
		t.Fatalf("identical prefixes were rejected: %+v, card=%+v", a, ix)
	}
}

func TestHumanCommandHasNoAlwaysOrExtraSupervisorScope(t *testing.T) {
	r := approvalRequestFromJSON(t, `{"kind":"humanCommand","availableDecisions":["accept","decline","cancel"]}`)
	in := NewRemoteAskInput("item/commandExecution/requestApproval", r, proto.Interaction{}, nil, "<codex-home>",
		NewRemoteAskPorts(func(s string) string { return s }, func(s string) string { return s }, i18n.Lang("en")))
	plan, ok := PlanRemoteAsk(in)
	if !ok || plan.Interaction().AlwaysLabel != "" {
		t.Fatalf("human checkpoint offered persistent approval: ok=%v card=%+v", ok, plan.Interaction())
	}
	yes := true
	if decision, valid := plan.Respond()(proto.Resolution{Allow: &yes, Always: true}); valid || decision != nil {
		t.Fatalf("human checkpoint accepted Always: %+v, %v", decision, valid)
	}
	if decision, valid := plan.Respond()(proto.Resolution{Allow: &yes}); !valid || decision == nil {
		t.Fatal("human checkpoint rejected its one-shot accept")
	}
	if r.SupervisorAnswerable("item/commandExecution/requestApproval") {
		t.Fatal("human checkpoint was exposed to supervisor decisions")
	}
}
