//go:build !node_shard || node_assistant

package node

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/proto"
)

// recordedFallbackList is a Codex launcher's list in the order of a recorded failure (#10277). The pure window-selection
// and fit-value cases live in internal/node/assistantrecovery/select_model_test.go and
// internal/node/assistant/fallback_window_test.go; the end-to-end Node recovery test here still needs the fixture.
func recordedFallbackList() (proto.LauncherModels, []byte) {
	list := proto.LauncherModels{Agent: "codex", Models: []proto.AgentModel{
		{ID: "native-default", Default: true},
		{ID: "earlier-1m"},
		{ID: "earlier-272k"},
		{ID: "big-1m"},
		{ID: "small-131k"},
		{ID: "small-131k-fast"},
		{ID: "wide-2m"},
		{ID: "wide-2m-reasoning"},
	}}
	type catalogEntry struct {
		Slug   string `json:"slug"`
		Window int    `json:"context_window"`
	}
	raw, _ := json.Marshal(map[string]any{
		"models": []catalogEntry{
			{Slug: "native-default", Window: 1000000},
			{Slug: "earlier-1m", Window: 1000000},
			{Slug: "earlier-272k", Window: 272000},
			{Slug: "big-1m", Window: 1000000},
			{Slug: "small-131k", Window: 124518},
			{Slug: "small-131k-fast", Window: 124518},
			{Slug: "wide-2m", Window: 2000000},
			{Slug: "wide-2m-reasoning", Window: 2000000},
		},
	})
	return list, raw
}

// The recorded failure end to end: the chain reads the rollout context and Codex catalog and goes to a model that holds
// the conversation.
func TestAssistantRecoveryChoosesAFallbackThatHoldsTheConversation(t *testing.T) {
	list, catalog := recordedFallbackList()
	models, send, debugModels := assistantRecoveryModels, assistantRecoverySend, codexDebugModels
	t.Cleanup(func() {
		assistantRecoveryModels, assistantRecoverySend, codexDebugModels = models, send, debugModels
	})
	assistantRecoveryModels = func(context.Context, *Node, string) (proto.LauncherModels, error) { return list, nil }
	codexDebugModels = func(context.Context, *Node, string) ([]byte, error) { return catalog, nil }
	selected := ""
	assistantRecoverySend = func(_ context.Context, _ *Node, _ *nodeassistant.Process, _, _ string, execution modelExecution) error {
		selected = execution.Model
		return nil
	}
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	rollout := filepath.Join(t.TempDir(), "rollout.jsonl")
	writeFile(t, rollout,
		`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"`+id+`","cwd":"/example"}}`+"\n"+
			`{"timestamp":"2026-01-01T00:00:01Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":193884},"last_token_usage":{"input_tokens":193884},"model_context_window":1000000}}}`+"\n")
	n.localTranscripts.Paths().SetNow(id, rollout)
	p := testProcAt(agentexec.ProcessStart{ID: id, Agent: "codex", Launcher: "codex"}, agentexec.ProcessRun{}, modelExecution{Model: "big-1m"})
	n.processes.Register(id, "", p)
	n.retried(p)
	n.runAssistantRecovery(p, n.failTurn(p))
	if selected != "wide-2m" {
		t.Fatalf("selected %q, want wide-2m", selected)
	}
}

// The launcher's codex runs `debug models` as it runs app-server: a shell launcher through the wrapper that keeps a
// user's codex() function, a managed one through personad launch with the subcommand after its words.
func TestCodexDebugModelsScript(t *testing.T) {
	n, _ := testNode(t)
	if sh := n.codexDebugModelsScript("codex"); !strings.Contains(sh, `codex "$@" debug models "${__persona_args[@]}"`) ||
		!strings.HasSuffix(sh, "\ncodex") {
		t.Errorf("shell launcher: %s", sh)
	}
	n.setManaged([]proto.ManagedLauncher{{Name: "gw", Agent: "codex", BaseURL: "http://127.0.0.1:9/v1", APIKey: "k"}})
	if sh := n.codexDebugModelsScript("gw"); !strings.HasSuffix(sh, " launch gw debug models") {
		t.Errorf("managed launcher: %s", sh)
	}
}
