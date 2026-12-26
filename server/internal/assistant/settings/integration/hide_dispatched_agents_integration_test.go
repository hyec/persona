package integration_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/settings"
	"github.com/nwverse/persona/server/internal/proto"
)

// Whether dispatched Agents leave the owner's list is the owner's to decide: whatever the assistant may do by itself, it
// asks first, for on and for off, alone or as a batch, and nothing changes before the answer.
func TestTheAssistantAsksBeforeItHidesDispatchedAgents(t *testing.T) {
	for _, policy := range []string{settings.OrchestrationGuided, settings.OrchestrationAutonomous} {
		for _, reversible := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, reversible settings by itself: %v", policy, reversible), func(t *testing.T) {
				ctx, store := t.Context(), newDurableBatchMemStore()
				if err := store.PutSetting(ctx, "assistant", map[string]any{"main": "main-sess", "machine_id": "server", "orchestration_policy": policy}); err != nil {
					t.Fatal(err)
				}
				hub := newBatchTestHub("en", reversible, assistant.Device{ID: "server", Name: "Dev Host", Online: true, Reachable: true})
				hub.sessions["server"] = []proto.Session{{MachineID: "server", SessionID: "main-sess", Assistant: true}}
				s := newBatchService(t, hub, store)
				stored := func() (on bool) {
					t.Helper()
					if _, err := store.Setting(ctx, settings.HideDispatchedAgentsKey, &on); err != nil {
						t.Fatal(err)
					}
					return on
				}
				now := false
				for _, step := range []struct{ to, yes, batch bool }{{true, false, false}, {true, true, true}, {false, false, true}, {false, true, false}} {
					args := map[string]any{"action": "set", "key": settings.HideDispatchedAgentsKey, "value": step.to}
					if step.batch {
						args = map[string]any{"action": "batch", "changes": []any{args}}
					}
					done := make(chan proto.ToolResult, 1)
					go func() {
						done <- callSettingsTool(ctx, s, "main-sess", args)
					}()
					card := awaitBatchCard(t, hub)
					if card.Kind != proto.IxPermission || card.ToolName != settings.ToolName || stored() != now {
						t.Fatalf("to %v: the card %+v, stored %v before the answer", step.to, card, stored())
					}
					answerCard(t, ctx, s, card.ID, step.yes)
					res := <-done
					if step.yes {
						now = step.to
					}
					if res.IsError || stored() != now || strings.Contains(toolResultText(res), "declined") == step.yes {
						t.Fatalf("to %v, allowed %v: %q, stored %v", step.to, step.yes, toolResultText(res), stored())
					}
				}
			})
		}
	}
}
