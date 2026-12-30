package node

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/compaction"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/rpc"
)

func TestCompactRecoveryDeliveryRetryAndRestart(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.put(id, sessionState{Launcher: "claude", Cwd: "/example", CompactProfile: compaction.Discussion(), CompactInstructions: "discussion", DiscussionLedger: `{"version":1}`})
	n.contextCompacted(id)
	st, _ := n.state.get(id)
	if st.RecoveryPending == "" {
		t.Fatal("compaction did not create a checkpoint")
	}
	// A restart keeps only what the hub kept: the record goes the way state.put and state.load take it, through the
	// hub's db.NodeSession, which once dropped the checkpoint (#24652).
	raw, err := json.Marshal(st) // state.put
	if err != nil {
		t.Fatal(err)
	}
	var kept db.NodeSession
	if err := json.Unmarshal(raw, &kept); err != nil {
		t.Fatal(err)
	}
	if raw, err = json.Marshal(map[string]db.NodeSession{id: kept}); err != nil { // state.load
		t.Fatal(err)
	}
	var reloaded map[string]sessionState
	if err := json.Unmarshal(raw, &reloaded); err != nil {
		t.Fatal(err)
	}
	loaded := reloaded[id]
	if loaded.DiscussionLedger != st.DiscussionLedger || loaded.CompactProfile != st.CompactProfile || loaded.CompactInstructions != st.CompactInstructions || loaded.RecoveryPending != st.RecoveryPending || loaded.RecoveryHookPending != st.RecoveryHookPending {
		t.Fatalf("hub copy lost the checkpoint: %q/%v, want %q/%v", loaded.RecoveryPending, loaded.RecoveryHookPending, st.RecoveryPending, st.RecoveryHookPending)
	}
	n.state = newState()
	n.state.merge(reloaded)
	// A manager on the previous format still sends an opaque block with the same recovery ID.
	answer := contextAnswer{RecoveryID: loaded.RecoveryPending, Recovery: `<persona-context kind="context" title="Compaction recovery" checkpoint="` + loaded.RecoveryPending + `">Recovery records</persona-context>`}
	first, _ := n.turnContext(id, answer) // failed delivery: no commit
	second, commit := n.turnContext(id, answer)
	if first != second || !strings.Contains(second, answer.Recovery) {
		t.Fatal("failed delivery consumed recovery")
	}
	commit()
	st, _ = n.state.get(id)
	if st.RecoveryPending != "" {
		t.Fatal("confirmed delivery did not consume recovery")
	}
	if duplicate, _ := n.turnContext(id, answer); strings.Contains(duplicate, answer.Recovery) {
		t.Fatal("consumed checkpoint was delivered twice")
	}
	n.contextCompacted(id)
	fresh, _ := n.state.get(id)
	if fresh.RecoveryPending == answer.RecoveryID {
		t.Fatal("new compaction reused its checkpoint")
	}
	_, staleCommit := n.turnContext(id, answer)
	staleCommit()
	freshAfter, _ := n.state.get(id)
	if freshAfter.RecoveryPending != fresh.RecoveryPending {
		t.Fatal("stale delivery consumed a newer checkpoint")
	}
}

func TestCompactRecoverySummaryInstructionsReachRuntimes(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	const custom = "CUSTOM_COMPACT_RULES: keep open tasks and exact paths."

	for _, tc := range []struct {
		name           string
		instructions   string
		wantCommand    string
		wantCodexKey   bool
		wantCodexValue string
	}{
		{name: "default native compaction", instructions: "", wantCommand: "/compact", wantCodexKey: false},
		{name: "custom instructions", instructions: custom, wantCommand: "/compact " + custom, wantCodexKey: true, wantCodexValue: custom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := assistantNode(t)
			n.state.put(id, sessionState{CompactInstructions: tc.instructions})
			if got := n.assistantCompactCommand(id); got != tc.wantCommand {
				t.Fatalf("Claude command = %q, want %q", got, tc.wantCommand)
			}
			config := n.codexAssistantConfig("proc-test", codexThreadOptions{compactPrompt: n.assistantCompactInstructions(id)})
			gotPrompt, hasPrompt := config["compact_prompt"]
			if hasPrompt != tc.wantCodexKey || (tc.wantCodexKey && gotPrompt != tc.wantCodexValue) {
				t.Fatalf("Codex compact_prompt = (%v, %q), want (%v, %q)", hasPrompt, gotPrompt, tc.wantCodexKey, tc.wantCodexValue)
			}

			// External runtimes (e.g. Antigravity) receive the same bare or custom command.
			rn, hub := runtimeNode(t)
			assistantHub(hub)
			rtID := agyAgent + "-" + id
			cwd := filepath.Join(rn.home, ".persona", "assistant")
			rn.state.put(rtID, sessionState{Launcher: agyAgent, Cwd: cwd, CompactInstructions: tc.instructions})
			host := dialAgyCompanionForStoppedTest(t, rn, rtID, time.Now().Add(-time.Minute))
			var sent map[string]any
			setRuntimeAnswer(host, func(method string, raw json.RawMessage) (any, error) {
				if method == "session.send" {
					if err := json.Unmarshal(raw, &sent); err != nil {
						return nil, err
					}
				}
				return map[string]any{"ok": true}, nil
			})
			if err := rn.assistantCompactRuntime(context.Background(), rtID, false); err != nil {
				t.Fatalf("assistantCompactRuntime: %v", err)
			}
			wantCompactOnly := tc.instructions != ""
			if sent["text"] != tc.wantCommand || (sent["compact_only"] == true) != wantCompactOnly {
				t.Fatalf("unexpected maintenance command: text=%q, compact_only=%v (want %v)", sent["text"], sent["compact_only"], wantCompactOnly)
			}
		})
	}
}

func TestCompactInstructionsRollingUpgradeAndCacheClear(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	empty := ""
	legacy := "LEGACY_HUB_TEMPLATE"

	t.Run("empty hub instruction clears stale node cache", func(t *testing.T) {
		n, _ := closeoutHookNode(t, func(method string, _ json.RawMessage) (any, error) {
			if method != "assistant.context" {
				return nil, &rpc.Error{Code: "unexpected", Message: method}
			}
			return contextAnswer{CompactProfile: compaction.Delivery(), CompactInstructions: &empty}, nil
		})
		n.state.put(id, sessionState{Launcher: "claude", Cwd: "/example", CompactProfile: compaction.Delivery(), CompactInstructions: "STALE_CACHED_4KB"})
		if got := n.assistantCompactCommand(id); got != "/compact" {
			t.Fatalf("command = %q, want bare /compact", got)
		}
		st, _ := n.state.get(id)
		if st.CompactInstructions != "" {
			t.Fatalf("stale cached instruction was not cleared: %q", st.CompactInstructions)
		}
		config := n.codexAssistantConfig("proc-test", codexThreadOptions{compactPrompt: n.assistantCompactInstructions(id)})
		if _, ok := config["compact_prompt"]; ok {
			t.Fatalf("Codex config unexpectedly kept compact_prompt: %+v", config)
		}
	})

	t.Run("older hub omitting field keeps cached instruction", func(t *testing.T) {
		n, _ := closeoutHookNode(t, func(method string, _ json.RawMessage) (any, error) {
			if method != "assistant.context" {
				return nil, &rpc.Error{Code: "unexpected", Message: method}
			}
			return contextAnswer{Text: "snapshot"}, nil
		})
		n.state.put(id, sessionState{Launcher: "claude", Cwd: "/example", CompactInstructions: "KEEP_CACHED"})
		if got := n.assistantCompactCommand(id); got != "/compact KEEP_CACHED" {
			t.Fatalf("command = %q, want cached instruction preserved", got)
		}
	})

	t.Run("older hub sending legacy template still delivers it", func(t *testing.T) {
		n, _ := closeoutHookNode(t, func(method string, _ json.RawMessage) (any, error) {
			if method != "assistant.context" {
				return nil, &rpc.Error{Code: "unexpected", Message: method}
			}
			return contextAnswer{CompactProfile: compaction.Delivery(), CompactInstructions: &legacy}, nil
		})
		n.state.put(id, sessionState{Launcher: "claude", Cwd: "/example"})
		if got := n.assistantCompactCommand(id); got != "/compact "+legacy {
			t.Fatalf("command = %q, want legacy hub template", got)
		}
	})
}

func TestCompactRecoveryDoesNotFetchIntentionallyOmittedContext(t *testing.T) {
	n, asked := closeoutHookNode(t, func(string, json.RawMessage) (any, error) { return contextAnswer{Text: "PRIVATE_OWNER_STATE"}, nil })
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.put(id, sessionState{Launcher: "claude", Cwd: "/example", CompactProfile: compaction.Discussion(), CompactInstructions: "discussion"})
	n.contextCompacted(id)
	block, commit := n.turnContext(id, contextAnswer{}) // guest/public delivery intentionally supplied no context
	commit()
	if block != "" || asked.Load() != 0 {
		t.Fatalf("omitted context fetched owner state: %q (%d asks)", block, asked.Load())
	}
	st, _ := n.state.get(id)
	if st.RecoveryPending == "" {
		t.Fatal("omitted context consumed a future authorized recovery")
	}
}

func TestCompactRecoveryRefreshesOnlyAPrefetchFromBeforeItsCheckpoint(t *testing.T) {
	n, asked := closeoutHookNode(t, func(method string, raw json.RawMessage) (any, error) {
		var p struct {
			RecoveryID string `json:"recovery_id"`
		}
		if method != "assistant.context" {
			return nil, &rpc.Error{Code: "unexpected", Message: method}
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		out := contextAnswer{Text: "snapshot", RecoveryID: p.RecoveryID}
		if p.RecoveryID != "" {
			out.Recovery = "recovered checkpoint"
		}
		return out, nil
	})
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.put(id, sessionState{Launcher: "claude", Cwd: "/example"})
	prefetched := n.assistantContext(id)
	n.contextCompacted(id)
	block, commit := n.turnContext(id, prefetched)
	if !strings.Contains(block, "recovered checkpoint") || asked.Load() != 2 {
		t.Fatalf("prefetch not refreshed: %q (%d asks)", block, asked.Load())
	}
	commit()
	// A request already made for this checkpoint must not be fetched again after an empty/unsupported answer.
	n.contextCompacted(id)
	current := n.assistantContext(id)
	current.Recovery, current.RecoveryID = "", ""
	_, _ = n.turnContext(id, current)
	if asked.Load() != 3 {
		t.Fatalf("same-checkpoint answer retried immediately: %d asks", asked.Load())
	}
}

// TestDiscussionCommitLockRecheck keeps the in-lock ledger check in the root: a ledger that changed
// before the writeback is rejected. Cancel/loading/identity/same-content cases live in
// sessionexec/record.TestDiscussionCommitAllowed.
func TestDiscussionCommitLockRecheck(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	const incarnation = "inc-1"
	prior, next := `{"version":1}`, `{"version":2}`
	n := assistantNode(t)
	n.state.put(id, sessionState{Launcher: "claude", CompactProfile: compaction.Discussion(), DiscussionLedger: prior, Incarnation: incarnation})
	n.state.update(id, func(v *sessionState) bool { v.DiscussionLedger = `{"version":9}`; return true })
	writes := countingPersist(n)
	if n.state.recordDiscussion(t.Context(), id, prior, next, incarnation) {
		t.Fatal("stale ledger accepted")
	}
	if writes.Load() != 0 {
		t.Fatalf("stale ledger wrote %d times", writes.Load())
	}

	// A real file capture runs the same commit callback after scan, rename and readback.
	n2 := assistantNode(t)
	n2.dir = t.TempDir()
	n2.state.put(id, sessionState{Launcher: "claude", CompactProfile: compaction.Discussion()})
	captureWrites := countingPersist(n2)
	path := writeRefusalTranscript(t, n2, id, `{"type":"user","sessionId":"`+id+`","message":{"content":"Tail?"}}`)
	n2.localTranscripts.Paths().SetNow(id, path)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	st, _ := n2.state.get(id)
	if !n2.captureCompactEvidence(ctx, id, st) {
		t.Fatal("discussion capture did not commit")
	}
	if captureWrites.Load() != 1 {
		t.Fatalf("capture persist calls = %d, want 1", captureWrites.Load())
	}
}
