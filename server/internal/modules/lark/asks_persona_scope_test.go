package lark

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestAskWantedPersonaCardsScopeMatrix(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		cards, personaCards, all  bool
		private, driven, direct   bool
		personaStarted, sensitive bool
		want, askPersona, askSens bool
	}{
		{name: "cards off with persona_cards on", personaCards: true, personaStarted: true},
		{name: "persona_cards off skips unverified and persona-started", cards: true, personaStarted: true},
		{name: "persona_cards admits verified persona-started session", cards: true, personaCards: true, personaStarted: true, want: true, askPersona: true, askSens: true},
		{name: "persona_cards rejects desktop or unverified session", cards: true, personaCards: true, personaStarted: false, want: false, askPersona: true, askSens: false},
		{name: "persona_cards blocks private card before ownership check", cards: true, personaCards: true, private: true, personaStarted: true},
		{name: "persona_cards preserves sensitive content check", cards: true, personaCards: true, personaStarted: true, sensitive: true, want: false, askPersona: true, askSens: true},
		{name: "driven conversation skips ownership check", cards: true, personaCards: true, driven: true, sensitive: true, want: true},
		{name: "direct approval skips ownership check", cards: true, personaCards: true, direct: true, want: true, askSens: true},
		{name: "all_cards keeps admitting every agent without ownership check", cards: true, personaCards: true, all: true, personaStarted: false, want: true, askSens: true},
		{name: "all_cards still honors sensitive content check", cards: true, personaCards: false, all: true, sensitive: true, want: false, askSens: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeHub()
			f.answerApp(AppFeishu, FeishuStatusGet, func(json.RawMessage) (any, error) {
				return FeishuStatus{
					Ready: true, Enabled: true, Owner: "ou_a", PairedAt: time.Unix(100, 0),
					Features: FeishuFeatures{Main: true, Cards: tc.cards, PersonaCards: tc.personaCards, AllCards: tc.all},
				}, nil
			})
			s := newTestService(t, f)
			s.chat().setBotCurrent(botTarget{Kind: targetAgent, MachineID: "server", SessionID: "other"})
			askedPersona, askedSensitive := false, false
			s.ch().route = func(proto.Interaction) assistantwire.AskRoute { return assistantwire.AskRoute{Driven: tc.driven} }
			s.ch().direct = func(proto.Interaction) bool { return tc.direct }
			s.ch().personaStarted = func(proto.Interaction) bool { askedPersona = true; return tc.personaStarted }
			s.ch().sensitive = func(proto.Interaction) bool { askedSensitive = true; return tc.sensitive }
			ix := askQuestion("ix_scope")
			ix.Private = tc.private
			if got := s.layer.AskWanted(context.Background(), ix); got != tc.want || askedPersona != tc.askPersona || askedSensitive != tc.askSens {
				t.Fatalf("wanted=%v (want %v), askPersona=%v (want %v), askSensitive=%v (want %v)",
					got, tc.want, askedPersona, tc.askPersona, askedSensitive, tc.askSens)
			}
		})
	}
}

func TestAskAnnouncedPersonaCardsPreservesExistingControlsAcrossKinds(t *testing.T) {
	f, posts := feishuHub("ou_a", time.Unix(100, 0))
	f.answerApp(AppFeishu, FeishuStatusGet, func(json.RawMessage) (any, error) {
		return FeishuStatus{
			Ready: true, Enabled: true, Owner: "ou_a", PairedAt: time.Unix(100, 0),
			Features: FeishuFeatures{Main: true, Cards: true, PersonaCards: true, AllCards: false},
		}, nil
	})
	s := newTestService(t, f)
	s.ch().personaStarted = func(ix proto.Interaction) bool { return ix.SessionID == "persona-task" }

	cases := []struct {
		ix   proto.Interaction
		want []string
	}{
		{
			ix: proto.Interaction{
				ID: "ix_q", Kind: proto.IxQuestion, MachineID: "mac", SessionID: "persona-task",
				Questions: []proto.Question{{Question: "Proceed?", Options: []proto.QuestionOption{{Label: "Yes"}, {Label: "No"}}}},
			},
			want: []string{"Yes", "No", `"q_submit"`},
		},
		{
			ix: proto.Interaction{
				ID: "ix_plan", Kind: proto.IxPlan, MachineID: "mac", SessionID: "persona-task",
				Plan: "1. Add opt-in scope\n2. Verify tests",
			},
			want: []string{`"bypassPermissions"`, `"acceptEdits"`, `"plan_reject"`},
		},
		{
			ix: proto.Interaction{
				ID: "ix_perm", Kind: proto.IxPermission, MachineID: "mac", SessionID: "persona-task",
				ToolName: "Bash", Summary: "go test ./...",
			},
			want: []string{`"allow":"1"`, `"allow":"0"`},
		},
	}
	for _, tc := range cases {
		s.layer.AskAnnounced(tc.ix)
	}
	// Independently opened session on the same computer stays out of Feishu.
	s.layer.AskAnnounced(proto.Interaction{
		ID: "ix_desktop", Kind: proto.IxPermission, MachineID: "mac", SessionID: "desktop-manual",
		ToolName: "Bash", Summary: "ls",
	})
	if len(*posts) != len(cases) {
		t.Fatalf("posted %d cards, want %d: %v", len(*posts), len(cases), *posts)
	}
	for i, tc := range cases {
		cardJSON, _ := (*posts)[i]["card"].(string)
		for _, needle := range tc.want {
			if !strings.Contains(cardJSON, needle) {
				t.Fatalf("card %s missing expected control %q: %s", tc.ix.ID, needle, cardJSON)
			}
		}
	}
}

func TestAskPostSkipsDetachedSameOccurrenceToPreventDuplicateCard(t *testing.T) {
	f, _ := feishuHub("ou_a", time.Unix(100, 0))
	s := newTestService(t, f)
	t0 := time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC)
	ix := askQuestion("ix_det")
	ix.MachineID, ix.SessionID, ix.CreatedAt = "mac", "persona-task", t0

	if err := s.layer.AskPost(context.Background(), ix); err != nil {
		t.Fatalf("initial post: %v", err)
	}
	if got := len(f.appParams(AppFeishu, FeishuPost)); got != 1 {
		t.Fatalf("initial posts = %d, want 1", got)
	}
	// Detach moves the card into dc.cards while waiting for reconnect.
	s.layer.AskDetached([]string{ix.ID}, time.Minute, "")
	waitFor(t, "detached card to close", func() bool {
		return len(f.appParams(AppFeishu, FeishuUpdateCard)) == 1
	})
	// A delayed ownership re-post of the exact same occurrence must not post a second card.
	if err := s.layer.AskPost(context.Background(), ix); err != nil {
		t.Fatalf("duplicate post during detach: %v", err)
	}
	if got := len(f.appParams(AppFeishu, FeishuPost)); got != 1 {
		t.Fatalf("posts after delayed re-check during detach = %d, want 1", got)
	}
}

func TestAskSessionVerifiedDelayedDeliveryDedupesAndRespectsBoundaries(t *testing.T) {
	t0 := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	postCh := make(chan map[string]any, 16)
	statusCh := make(chan struct{}, 32)
	f := newFakeHub()
	var mu sync.Mutex
	features := FeishuFeatures{Main: true, Cards: true, PersonaCards: true, AllCards: false}
	f.answerApp(AppFeishu, FeishuStatusGet, func(json.RawMessage) (any, error) {
		select {
		case statusCh <- struct{}{}:
		default:
		}
		mu.Lock()
		cur := features
		mu.Unlock()
		return FeishuStatus{Ready: true, Enabled: true, Owner: "ou_a", PairedAt: time.Unix(100, 0), Features: cur}, nil
	})
	f.answerApp(AppFeishu, FeishuPost, func(raw json.RawMessage) (any, error) {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		postCh <- m
		return map[string]any{"message_id": "om_delayed"}, nil
	})

	s := newTestService(t, f)
	verified := map[string]bool{}
	sensitive := map[string]bool{"ix_sens": true}
	ended := map[string]bool{}
	s.ch().personaStarted = func(ix proto.Interaction) bool {
		mu.Lock()
		defer mu.Unlock()
		return verified[ix.SessionID]
	}
	s.ch().sensitive = func(ix proto.Interaction) bool {
		mu.Lock()
		defer mu.Unlock()
		return sensitive[ix.ID]
	}
	s.ch().state = func(id string) (bool, bool) {
		mu.Lock()
		defer mu.Unlock()
		return ended[id], !ended[id]
	}

	ixDelayed := proto.Interaction{ID: "ix_delayed", Kind: proto.IxPermission, MachineID: "mac", SessionID: "s_delayed", ToolName: "Bash", Summary: "go test", CreatedAt: t0}
	ixVisitor := proto.Interaction{ID: "ix_visitor", Kind: proto.IxPermission, MachineID: "mac", SessionID: "s_visitor", ToolName: "Bash", Summary: "guest", CreatedAt: t0.Add(time.Second)}
	ixSens := proto.Interaction{ID: "ix_sens", Kind: proto.IxPermission, MachineID: "mac", SessionID: "s_sens", ToolName: "Bash", Summary: "secret", CreatedAt: t0.Add(2 * time.Second)}
	ixEnded := proto.Interaction{ID: "ix_ended", Kind: proto.IxPermission, MachineID: "mac", SessionID: "s_ended", ToolName: "Bash", Summary: "done", CreatedAt: t0.Add(3 * time.Second)}

	for _, ix := range []proto.Interaction{ixDelayed, ixVisitor, ixSens, ixEnded} {
		s.layer.AskAnnounced(ix)
	}
	if len(postCh) != 0 {
		t.Fatalf("unverified sessions posted %d cards prematurely", len(postCh))
	}

	mu.Lock()
	ended[ixEnded.ID] = true
	mu.Unlock()
	s.layer.AskEnded(ixEnded, "answered", false)

	// Mark delayed and sensitive sessions verified, while s_visitor remains rejected (visitor fail-closed).
	mu.Lock()
	verified["s_delayed"] = true
	verified["s_sens"] = true
	verified["s_ended"] = true
	mu.Unlock()
	s.layer.AskSessionVerified("mac", []string{"s_delayed", "s_visitor", "s_sens", "s_ended"})

	select {
	case m := <-postCh:
		if cardJSON, _ := m["card"].(string); !strings.Contains(cardJSON, "ix_delayed") {
			t.Fatalf("unexpected card posted: %s", cardJSON)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for delayed card ix_delayed")
	}

	// Repeat verification for all sessions: ix_delayed must not duplicate, and visitor/sensitive/ended stay blocked.
	s.layer.AskSessionVerified("mac", []string{"s_delayed", "s_visitor", "s_sens", "s_ended"})
	// Verify synchronously via an explicit control announcement that no extra cards landed ahead of it.
	mu.Lock()
	verified["s_ctrl"] = true
	mu.Unlock()
	s.layer.AskAnnounced(proto.Interaction{ID: "ix_ctrl", Kind: proto.IxPermission, MachineID: "mac", SessionID: "s_ctrl", ToolName: "Bash", Summary: "ctrl", CreatedAt: t0.Add(4 * time.Second)})
	select {
	case m := <-postCh:
		if cardJSON, _ := m["card"].(string); !strings.Contains(cardJSON, "ix_ctrl") {
			t.Fatalf("unexpected extra card before control: %s", cardJSON)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for control card ix_ctrl")
	}
}
