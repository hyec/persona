//go:build !node_shard || node_assistant

package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/node/assistantrecovery"
	"github.com/nwverse/persona/server/internal/node/runtimeextras"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/testkit/runnerexit"
)

// A transient failure goes to the manager's durable retry scheduler: the node must not replay the request or retry immediately.
func TestAssistantTransientErrorWaitsForManager(t *testing.T) {
	f := cliTest(t)
	script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init"}'
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
    count=$(cat "$CLI_FAKE_DIR/refusals" 2>/dev/null || echo 0)
    if [ "$count" -eq 0 ]; then
      echo 1 > "$CLI_FAKE_DIR/refusals"
      echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"API Error: 503 no eligible upstream account is currently available"}'
    else
      echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
      echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"answered"}},"parent_tool_use_id":null}'
      echo '{"type":"result","subtype":"success","is_error":false,"result":"answered"}'
    fi ;;
  esac
done
`
	replaceFakeClaude(t, script)
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if got := f.file("user.jsonl"); strings.Count(got, `"type":"user"`) != 1 || strings.Count(got, "original request") != 1 {
		t.Fatalf("node started a retry instead of waiting for the manager: %s", got)
	}
}

// A model that answered moments ago can be transiently missing at the gateway; the real stream-json seam retries it once without repeating the owner's message (#5234).
func TestAssistantTransientErrorRetriesAModelThatJustAnswered(t *testing.T) {
	f := cliTest(t)
	script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init"}'
while IFS= read -r line; do
  case "$line" in *'"type":"user"'*)
    printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
    count=$(cat "$CLI_FAKE_DIR/failures" 2>/dev/null || echo 0)
    if [ "$count" -eq 0 ]; then
      echo 1 > "$CLI_FAKE_DIR/failures"
      echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
      echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"first answer"}},"parent_tool_use_id":null}'
      printf '{"type":"assistant","uuid":"first","timestamp":"2026-11-10T00:00:00Z","message":{"role":"assistant","model":"primary-model","content":[{"type":"text","text":"first answer"}]}}\n' >> "$CLI_FAKE_DIR/transcript.jsonl"
      echo '{"type":"result","subtype":"success","is_error":false,"result":"first answer"}'
    elif [ "$count" -eq 1 ]; then
      echo 2 > "$CLI_FAKE_DIR/failures"
      echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"There is an issue with the selected model (primary-model). It may not exist or you may not have access to it."}'
    else
      echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
      echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"recovered answer"}},"parent_tool_use_id":null}'
      printf '{"type":"assistant","uuid":"recovered","timestamp":"2026-11-10T00:01:00Z","message":{"role":"assistant","model":"primary-model","content":[{"type":"text","text":"recovered answer"}]}}\n' >> "$CLI_FAKE_DIR/transcript.jsonl"
      echo '{"type":"result","subtype":"success","is_error":false,"result":"recovered answer"}'
    fi ;;
  esac
done
`
	replaceFakeClaude(t, script)
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	f.n.localTranscripts.Paths().SetNow(id, filepath.Join(f.dir, "transcript.jsonl"))
	if _, err := f.n.assistantSend(context.Background(), id, t.TempDir(), "claude", "next request", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	got := f.file("user.jsonl")
	if strings.Count(got, "next request") != 1 {
		t.Fatalf("the owner's message was not sent exactly once: %s", got)
	}
	var retryText string
	for _, raw := range strings.Split(strings.TrimSpace(got), "\n") {
		var line struct {
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatal(err)
		}
		for _, block := range line.Message.Content {
			if strings.Contains(block.Text, "temporary model-service error") {
				retryText = block.Text
			}
		}
	}
	if retryText != prompts.RenderModelRetry() {
		t.Fatalf("a transient model route did not use the retry prompt: %s", got)
	}
	if p := f.proc(id); p == nil || nowOf(p).ReplyModel != "primary-model" || !repliedYet(p) {
		t.Fatalf("the recovered model did not answer: %+v", p)
	}
}

func TestAssistantServiceFailureDoesNotSwitchLauncher(t *testing.T) {
	f := cliTest(t)
	script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init"}'
echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
model=primary-model
case "$*" in *'--model fallback-model'*) model=fallback-model ;; esac
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"default","displayName":"Default"},{"value":"primary-model","resolvedModel":"primary-model","displayName":"Primary"},{"value":"fallback-model","resolvedModel":"fallback-model","displayName":"Fallback"}]}}}' ;;
    *'"type":"user"'*)
      printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
      count=$(cat "$CLI_FAKE_DIR/attempts" 2>/dev/null || echo 0)
      count=$((count+1))
      echo "$count" > "$CLI_FAKE_DIR/attempts"
      if [ "$count" -le 2 ]; then
        if [ "$count" -eq 2 ]; then
          echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
        fi
        echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"API Error: 503 no eligible upstream account is currently available"}'
      else
        printf '{"type":"stream_event","event":{"type":"message_start","message":{"model":"%s","usage":{"input_tokens":5}}},"parent_tool_use_id":null}\n' "$model"
        printf '{"type":"assistant","uuid":"final","timestamp":"2026-11-10T00:00:00Z","message":{"role":"assistant","model":"%s","content":[{"type":"text","text":"answered by fallback"}]}}\n' "$model" >> "$CLI_FAKE_DIR/transcript.jsonl"
        echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"answered by fallback"}},"parent_tool_use_id":null}'
        echo '{"type":"result","subtype":"success","is_error":false,"result":"answered by fallback"}'
      fi ;;
  esac
done
`
	replaceFakeClaude(t, script)
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.n.mu.Lock()
	f.n.localTranscripts.Paths().SetNow(id, filepath.Join(f.dir, "transcript.jsonl"))
	f.n.mu.Unlock()
	f.idle(t, id)
	if got := f.file("user.jsonl"); strings.Count(got, `"type":"user"`) != 1 {
		t.Fatalf("node replayed an outage instead of awaiting scheduled recovery: %s", got)
	}
	if got := f.file("cli-argv"); strings.Contains(got, "--model fallback-model") {
		t.Fatalf("temporary outage switched models before manager recovery: %s", got)
	}
}

// A recovery resend continues the failed turn, not a user interjection: neither the same-model retry nor the next-model resend carries the mid-turn note or moves foreground work to background even with interject_background and background_tasks (#10178); the fake CLI is the real process/stream-json seam, not a model call.
func TestAssistantRecoveryResendIsNoInterjection(t *testing.T) {
	f := cliTest(t)
	script := `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init","claude_code_version":"2.1.322"}'
echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
model=primary-model
case "$*" in *'--model fallback-model'*) model=fallback-model ;; esac
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$CLI_FAKE_DIR/stdin.jsonl"
  case "$line" in
    *'"subtype":"initialize"'*)
      echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"default","displayName":"Default"},{"value":"primary-model","resolvedModel":"primary-model","displayName":"Primary"},{"value":"fallback-model","resolvedModel":"fallback-model","displayName":"Fallback"}]}}}' ;;
    *'"type":"control_request"'*)
      id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s"}}\n' "$id" ;;
    *'"type":"user"'*)
      printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
      count=$(cat "$CLI_FAKE_DIR/attempts" 2>/dev/null || echo 0)
      count=$((count+1))
      echo "$count" > "$CLI_FAKE_DIR/attempts"
      if [ "$count" -eq 1 ]; then
        echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
        echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"There is an issue with the selected model (primary-model). It may not exist or you may not have access to it."}'
      elif [ "$count" -eq 2 ]; then
        # The same-model retry fails a moment later: any control the node writes after it is in reaches this process.
        echo '{"type":"stream_event","event":{"type":"message_start","message":{"model":"primary-model","usage":{"input_tokens":5}}},"parent_tool_use_id":null}'
        (sleep 0.5; echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"There is an issue with the selected model (primary-model). It may not exist or you may not have access to it."}') &
      else
        printf '{"type":"stream_event","event":{"type":"message_start","message":{"model":"%s","usage":{"input_tokens":5}}},"parent_tool_use_id":null}\n' "$model"
        echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"answered by fallback"}},"parent_tool_use_id":null}'
        echo '{"type":"result","subtype":"success","is_error":false,"result":"answered by fallback"}'
      fi ;;
  esac
done
`
	replaceFakeClaude(t, script)
	// The manager sends every message of a conversation with interject_background while the setting is on.
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "", modelExecution{Fingerprint: "fp", Interject: true})
	if err != nil {
		t.Fatal(err)
	}
	cliWait(t, "the same-model retry, then the next launcher model's resend", func() bool {
		return strings.Count(f.file("user.jsonl"), `"type":"user"`) == 3
	})
	f.idle(t, id)
	if p := f.proc(id); p == nil || nowOf(p).Model.Model != "fallback-model" {
		t.Fatalf("the next model did not answer: %+v", p)
	}
	notes := map[string]bool{prompts.RenderInterject(prompts.Interject{}): true, prompts.RenderInterject(prompts.Interject{Background: true}): true}
	lines := strings.Split(strings.TrimSpace(f.file("user.jsonl")), "\n")
	for i, raw := range lines {
		var line struct {
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatal(err)
		}
		retry, note := false, false
		for _, block := range line.Message.Content {
			retry = retry || block.Text == prompts.RenderModelRetry()
			note = note || notes[block.Text]
		}
		if i > 0 && !retry {
			t.Fatalf("resend %d is not the model retry prompt: %s", i, raw)
		}
		if note {
			t.Errorf("resend %d (%s) carries the mid-turn interjection note: %s", i, map[int]string{0: "the owner's message", 1: "same-model retry", 2: "next model"}[i], raw)
		}
	}
	if got := f.file("stdin.jsonl"); strings.Contains(got, `"subtype":"background_tasks"`) {
		t.Errorf("a recovery resend moved foreground work to the background:\n%s", got)
	}
}

func TestAssistantCodexStructuredRecoveryClasses(t *testing.T) {
	send := assistantRecoverySend
	t.Cleanup(func() { assistantRecoverySend = send })
	for _, tc := range []struct {
		name string
		info any
		want bool
	}{
		{"internal server error", "internalServerError", true},
		{"server overloaded", "serverOverloaded", true},
		{"rate limit", "rateLimitExceeded", true},
		{"structured 429", map[string]any{"httpConnectionFailed": map[string]any{"httpStatusCode": 429}}, true},
		{"structured 502", map[string]any{"responseTooManyFailedAttempts": map[string]any{"httpStatusCode": 502}}, true},
		{"usage limit", "usageLimitExceeded", false},
		{"stream lost without a status", map[string]any{"responseStreamDisconnected": map[string]any{"httpStatusCode": nil}}, false},
		{"request timeout is not a 429 or 5xx", map[string]any{"httpConnectionFailed": map[string]any{"httpStatusCode": 408}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			p, c, _ := newFakeCodexOn(t, n, t.TempDir(), agentexec.CodexLink{Thread: testThread}, func(v *procNow) { v.ID = testThread; v.Busy = true })
			n.processes.Register(testThread, "", p)
			called := make(chan struct{}, 1)
			assistantRecoverySend = func(context.Context, *Node, *nodeassistant.Process, string, string, modelExecution) error {
				called <- struct{}{}
				return nil
			}
			params, err := json.Marshal(map[string]any{"threadId": testThread, "turn": map[string]any{
				"id": "structured-error", "status": "failed",
				"error": map[string]any{"message": "Internal server error", "codexErrorInfo": tc.info},
			}})
			if err != nil {
				t.Fatal(err)
			}
			n.codexNotified(c, "turn/completed", params)
			select {
			case <-called:
				t.Fatal("model service error bypassed the durable scheduler")
			default:
			}
			busy := nowOf(p).Busy
			if busy {
				t.Fatal("failed turn held the execution process busy")
			}
		})
	}
}

func TestModelRetryPromptGolden(t *testing.T) {
	goldenNode(t, "model_retry", prompts.RenderModelRetry())
}

func stubRecoveryModels(t *testing.T, list proto.LauncherModels) chan string {
	t.Helper()
	models, send := assistantRecoveryModels, assistantRecoverySend
	selected := make(chan string, 4)
	assistantRecoveryModels = func(context.Context, *Node, string) (proto.LauncherModels, error) { return list, nil }
	assistantRecoverySend = func(_ context.Context, _ *Node, _ *nodeassistant.Process, _, _ string, execution modelExecution) error {
		selected <- execution.Model
		return nil
	}
	t.Cleanup(func() { assistantRecoveryModels, assistantRecoverySend = models, send })
	return selected
}

// answeredOn has a process answer a turn with model just now.
func answeredOn(model string) func(*nodeassistant.Process) {
	return func(p *nodeassistant.Process) {
		p.MessageStarted(0, model, true)
		p.ReleaseTurn()
	}
}

func TestAssistantFallbackDoesNotRepeatTheResolvedAlias(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	p := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{TasksObserved: true}, modelExecution{Model: "opus"}, answeredOn("resolved-opus"))
	n.processes.Register(id, "", p)
	n.retried(p)
	selected := stubRecoveryModels(t, proto.LauncherModels{Models: []proto.AgentModel{
		{ID: "opus", Resolved: "resolved-opus"}, {ID: "resolved-opus", Resolved: "resolved-opus"}, {ID: "sonnet", Resolved: "resolved-sonnet"},
	}})
	if !n.recoverAssistantResult(p, true, "There is an issue with the selected model (opus). It may not exist or you may not have access to it.") {
		t.Fatal("the failed turn did not enter recovery")
	}
	select {
	case got := <-selected:
		if got != "sonnet" {
			t.Fatalf("the alias and its resolved model were retried as different models: selected %q, want sonnet", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the resolved alias was not followed by a genuinely different model")
	}
}

func TestAssistantRecoveryStopsAfterBothModelsAndTheirRetries(t *testing.T) {
	f := cliTest(t)
	script := `echo '{"type":"system","subtype":"init"}'
echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
model=primary-model
case "$*" in *'--model fallback-model'*) model=fallback-model ;; esac
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"default"},{"value":"primary-model","resolvedModel":"primary-model"},{"value":"fallback-model","resolvedModel":"fallback-model"}]}}}' ;;
    *'"type":"user"'*)
      printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
      printf '{"type":"stream_event","event":{"type":"message_start","message":{"model":"%s","usage":{"input_tokens":5}}},"parent_tool_use_id":null}\n' "$model"
      echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"There is an issue with the selected model ('"$model"'). It may not exist or you may not have access to it."}' ;;
  esac
done
`
	replaceFakeClaude(t, script)
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if got := strings.Count(f.file("user.jsonl"), `"type":"user"`); got != 3 {
		t.Fatalf("two unavailable models made %d requests, want 3", got)
	}
	if p := f.proc(id); p == nil || nowOf(p).Model.Model != "fallback-model" || nowOf(p).ReplyModel != "fallback-model" || nowOf(p).Busy {
		t.Fatalf("the exhausted recovery did not retain the final model and error state: %+v", p)
	}
}

// The switch registers the replacement before marking it busy and sending the retry; the fixture's turn-end wait must not mistake that gap for an idle turn (#3815): busy-only waiting counted requests before the fallback was asked.
func TestCLIFixtureIdleWaitsOutTheModelSwitch(t *testing.T) {
	n := assistantNode(t)
	f := &cliFixture{n: n}
	const id = "11111111-2222-3333-4444-555555555555"
	replacement := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{TasksObserved: true}, modelExecution{Model: "fallback-model"})
	n.processes.Register(id, "", replacement)
	n.failTurn(replacement)
	replacement.ReleaseTurn()
	if f.turnOver(id) {
		t.Fatal("the registered replacement, not yet busy, ended a turn its recovery still holds")
	}
	if sessions := n.assistantSessionsIn(nil); len(sessions) != 1 || sessions[0].Status != proto.StatusWorking {
		t.Fatalf("the node publishes the model switch as %+v, want working", sessions)
	}
	n.mu.Lock()
	n.recoveries().Drop(id) // finishAssistantRecovery ends the recovery before it clears busy
	n.mu.Unlock()
	if !f.turnOver(id) {
		t.Fatal("an idle process with no recovery did not end the turn")
	}
}

func TestAssistantStartupRetryKeepsItsRecovery(t *testing.T) {
	fakeClaudeHome(t, "read line\necho '{\"type\":\"system\",\"subtype\":\"init\"}'\nsleep 30\n")
	shortStartRetries(t, 300*time.Millisecond)
	claude := filepath.Join(os.Getenv("HOME"), "bin", "claude")
	moved := claude + ".installing"
	if err := os.Rename(claude, moved); err != nil {
		t.Fatal(err)
	}
	back := make(chan error, 1)
	// the install finishes half a second in, while the start is being retried
	time.AfterFunc(500*time.Millisecond, func() { back <- os.Rename(moved, claude) })
	n := codexTestNode(t)
	withFakeHub(t, n)
	const id = "11111111-2222-3333-4444-555555555555"
	cwd := t.TempDir()
	p := keptProc(t, n, id, "claude", func(v *procNow) { v.Launcher, v.Cwd = "claude", cwd; v.TasksObserved = true })
	r := n.failTurn(p).Recovery()
	_, err := n.assistantSend(withAssistantRecovery(context.Background(), r, true), id, cwd, "claude", "retry", nil, "", "")
	if err := <-back; err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatalf("the launcher's internal startup retry failed: %v", err)
	}
	n.mu.Lock()
	current, recovery := n.processes.Session(id), n.recoveries().Of(id)
	n.mu.Unlock()
	if current == nil || !current.Alive() {
		t.Fatal("the launcher retry did not leave a live process")
	}
	if recovery != r {
		n.stopAssistant(id)
		t.Fatal("the failed starter's exit watcher finalized the recovery before its replacement was delivered")
	}
	if n.recoveries().Standing()[id] != current {
		n.stopAssistant(id)
		t.Fatal("the recovery still follows the starter that exited, not its replacement (#3495)")
	}
	n.stopAssistant(id)
}

func TestRunnerExitOwnership(t *testing.T) {
	p := testProc(agentexec.ProcessStart{Agent: "codex"})
	runnerexit.CheckStop(t, func() { p.Named("fixture") }, func(bool) { p.Stop() })
	runnerexit.CheckRecovery(t, func(last string, err error) (string, bool) {
		n := assistantNode(t)
		p := testProcAt(agentexec.ProcessStart{ID: "fixture"}, agentexec.ProcessRun{Busy: true}, modelExecution{})
		n.processes.Register(p.ID(), "", p)
		refused := assistantrecovery.ClassifyFailure(true, false, false, false, false, false, "claude",
			"API Error: 400 ToolSearch is not supported on this endpoint (defer_loading:true, tool_search_*, tool_reference)", "", time.Time{}, time.Now(), 0, nil)
		attempt, _ := n.recoveries().Next(&n.processes, p, nil, nodeassistant.Failure{}, refused) // with every tool, which keeps no words
		r := attempt.Recovery()
		if last != "" {
			n.recoveries().Next(&n.processes, p, nil, nodeassistant.NewFailure(last, nil), refused)
		}
		n.processes.Forget(p.ID(), "", p)
		n.finishAssistantRecoveryOnExit(p, r, err)
		return n.exitErrors[p.ID()].text, n.recoveries().Of(p.ID()) != nil
	})
}

func TestAssistantProcessExitClearsItsRecovery(t *testing.T) {
	f := cliTest(t)
	replaceFakeClaude(t, runnerexit.ExitOnRetry)
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if got := strings.Count(f.file("user.jsonl"), `"type":"user"`); got != 1 {
		t.Fatalf("temporary failure was immediately replayed: %d sends", got)
	}
	f.n.stopAssistant(id)
	cliWait(t, "the exited process to publish its final state", func() bool {
		f.n.mu.Lock()
		defer f.n.mu.Unlock()
		return f.n.processes.Session(id) == nil && f.n.recoveries().Of(id) == nil
	})
}

func TestAssistantRecoveryKeepsSessionWorkingBetweenProcesses(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	p := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{TasksObserved: true}, modelExecution{Model: "primary-model"}, answeredOn("primary-model"))
	n.processes.Register(id, "", p)
	n.retried(p)
	models := assistantRecoveryModels
	assistantRecoveryModels = func(context.Context, *Node, string) (proto.LauncherModels, error) {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}}}, nil
	}
	send := assistantRecoverySend
	gap, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	assistantRecoverySend = func(_ context.Context, n *Node, p *nodeassistant.Process, _, _ string, _ modelExecution) error {
		n.mu.Lock()
		n.processes.Forget(p.ID(), "", n.processes.Session(p.ID())) // the old process is gone; the replacement has not finished starting
		n.mu.Unlock()
		close(gap)
		<-release
		close(returned)
		return nil
	}
	t.Cleanup(func() { assistantRecoveryModels, assistantRecoverySend = models, send })
	if !n.recoverAssistantResult(p, true, recoveryChoiceFailure(p)) {
		t.Fatal("the failed turn did not enter recovery")
	}
	select {
	case <-gap:
	case <-time.After(2 * time.Second):
		t.Fatal("recovery did not reach the process replacement gap")
	}
	sessions := n.assistantSessionsIn(nil)
	if len(sessions) != 1 || sessions[0].SessionID != id || sessions[0].Status != proto.StatusWorking {
		close(release)
		<-returned
		t.Fatalf("the recovery gap was published as a final non-working state: %+v", sessions)
	}
	n.mu.Lock()
	n.processes.Register(id, "", testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{}, modelExecution{Model: "fallback-model"}))
	n.mu.Unlock()
	sessions = n.assistantSessionsIn(nil)
	if len(sessions) != 1 || sessions[0].Status != proto.StatusWorking {
		close(release)
		<-returned
		t.Fatalf("the registered replacement published Done before its message was delivered: %+v", sessions)
	}
	close(release)
	<-returned
}

func TestAssistantRecoveryCancelReleasesTheHeldTurn(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	p := testProcAt(agentexec.ProcessStart{ID: id}, agentexec.ProcessRun{Busy: true}, modelExecution{})
	n.processes.Register(id, "", p)
	n.failTurn(p)
	n.cancelAssistantRecovery(id)
	busy := nowOf(p).Busy
	if busy {
		t.Fatal("a newer message's failed send would leave the cancelled turn working forever")
	}
	if n.recoveries().Of(id) != nil {
		t.Fatal("the newer message did not cancel the old recovery")
	}
}

func TestAssistantRecoveryIgnoresAReplacedProcessCleanup(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	old, current := testProc(agentexec.ProcessStart{ID: id}), testProc(agentexec.ProcessStart{ID: id})
	n.processes.Register(id, "", current)
	n.failTurn(current)
	n.clearAssistantRecovery(old, true)
	if n.recoveries().Of(id) == nil {
		t.Fatal("a replaced process cleared its replacement's recovery")
	}
	n.clearAssistantRecovery(current, true)
	if n.recoveries().Of(id) != nil {
		t.Fatal("the current process did not clear its completed recovery")
	}
}

func TestAssistantFallbackNeverKillsUnknownOrRunningBackgroundTasks(t *testing.T) {
	for _, tc := range []struct {
		name     string
		observed bool
		tasks    []string
	}{
		{"unknown inventory", false, nil},
		{"running task", true, []string{"deploy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := assistantNode(t)
			const id = "11111111-2222-3333-4444-555555555555"
			p := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{TasksObserved: tc.observed, Tasks: tc.tasks}, modelExecution{})
			n.processes.Register(id, "", p)
			r := n.retried(p)
			_, err := n.assistantSend(withAssistantRecovery(context.Background(), r, true), id, "", "claude", "retry", nil, "", "")
			if !errors.Is(err, errAssistantRecoveryTasks) {
				t.Fatalf("restart error = %v, want %v", err, errAssistantRecoveryTasks)
			}
			if n.processes.Session(id) != p {
				t.Fatal("the old process was stopped without a proven empty background inventory")
			}
		})
	}
}

func TestCodexBackgroundInventoryRequiresAnExplicitDataList(t *testing.T) {
	for _, tc := range []struct {
		name     string
		result   map[string]any
		observed bool
	}{
		{"missing data", map[string]any{}, false},
		{"null data", map[string]any{"data": nil}, false},
		{"explicitly empty", map[string]any{"data": []any{}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			p, c, f := newFakeCodexOn(t, n, t.TempDir(), agentexec.CodexLink{Thread: testThread}, func(s *procNow) { s.ID = testThread })
			n.processes.Register(p.ID(), "", p)
			f.results["thread/backgroundTerminals/list"] = tc.result
			syncTasks(context.Background(), c.Process())
			observed, tasks := nowOf(p).TasksObserved, len(nowOf(p).Tasks)
			if observed != tc.observed || tasks != 0 {
				t.Fatalf("inventory observed=%v tasks=%d, want observed=%v and no tasks", observed, tasks, tc.observed)
			}
		})
	}
}

func TestAssistantHandoverKeepsTheDeliveredRecoveryTurnWorking(t *testing.T) {
	a, b := assistantNode(t), assistantNode(t)
	residentOf(a, b)
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude", func(v *procNow) {
		v.Busy, v.Model, v.ReplyModel = true, modelExecution{Model: "primary-model"}, "resolved-primary"
	})
	r := a.retried(p)
	a.handOverAssistants()
	if adopted := b.takeOverAssistants(); len(adopted) != 1 || adopted[0] != p {
		t.Fatalf("the running recovery turn was not handed over: %+v", adopted)
	}
	if !nowOf(p).Busy {
		t.Fatal("handover marked a delivered, still-running model turn idle")
	}
	p.MessageStarted(0, "primary-model", true) // the later answer does not name what the alias stands for
	attempt := b.failTurn(p)
	if b.recoveries().Of(id) != r || !attempt.Switches() {
		t.Fatal("handover lost the recovery's per-model retry budget")
	}
	list := proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "resolved-primary"}, {ID: "fallback-model"}}}
	if moved, ok := attempt.Switch(&b.processes, list, assistantrecovery.Fit{}); !ok || moved.To() != "fallback-model" {
		t.Fatalf("after the handover the chain moved to %q, a model it had tried", moved.To())
	}
}

func TestAssistantHandoverResumesPendingFailureWithTheSameBudget(t *testing.T) {
	a, b := assistantNode(t), assistantNode(t)
	residentOf(a, b)
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude", func(v *procNow) {
		v.Launcher = "claude"
		v.Model, v.Busy = modelExecution{Model: "primary-model"}, true
	})
	r := a.retried(p)
	a.handOverAssistants()
	if !a.recoverAssistantResult(p, true, recoveryChoiceFailure(p)) {
		t.Fatal("a result in the handover gap was published instead of queued")
	}
	selected := stubRecoveryModels(t, proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}}})
	if adopted := b.takeOverAssistants(); len(adopted) != 1 || adopted[0] != p {
		t.Fatalf("the live conversation was not adopted: %+v", adopted)
	}
	select {
	case got := <-selected:
		t.Fatalf("the carried failure resumed (on %q) before the new connection's session state loaded", got)
	case <-time.After(50 * time.Millisecond):
	}
	b.resumeAdoptedFailures(true) // startState, once the state is in
	select {
	case got := <-selected:
		if got != "fallback-model" {
			t.Fatalf("the queued failure restarted or consumed the wrong budget: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the queued handover failure did not resume on the new Node")
	}
	if b.recoveries().Of(id) != r {
		t.Fatal("the pending handover lost its original recovery budget")
	}
}

func TestAssistantSuccessBeforeAdoptionDoesNotMigrateRecovery(t *testing.T) {
	a, b := assistantNode(t), assistantNode(t)
	residentOf(a, b)
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude", func(v *procNow) { v.Busy = true })
	a.retried(p)
	a.handOverAssistants()
	a.clearAssistantRecovery(p, true) // success is recorded, but the result handler has not cleared busy yet
	if adopted := b.takeOverAssistants(); len(adopted) != 1 {
		t.Fatalf("the live conversation was not adopted: %+v", adopted)
	}
	p.ReleaseTurn()
	if b.recoveries().Of(id) != nil {
		t.Fatal("adoption migrated a recovery whose successful result had already arrived")
	}
}

func TestAssistantSuccessOnTheOldNodeClearsTheAdoptedRecovery(t *testing.T) {
	a, b := assistantNode(t), assistantNode(t)
	residentOf(a, b)
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude", func(v *procNow) { v.Busy = true })
	a.retried(p)
	a.handOverAssistants()
	if adopted := b.takeOverAssistants(); len(adopted) != 1 {
		t.Fatalf("the live conversation was not adopted: %+v", adopted)
	}
	a.clearAssistantRecovery(p, true) // the result handler read the old owner before adoption
	p.ReleaseTurn()
	if b.recoveries().Of(id) != nil {
		t.Fatal("a successful result on the old owner left the adopted session recovering forever")
	}
}

func TestAssistantResultOnTheOldNodeForwardsAfterAdoption(t *testing.T) {
	a, b := assistantNode(t), assistantNode(t)
	residentOf(a, b)
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude", func(v *procNow) {
		v.Launcher = "claude"
		v.Model, v.Busy = modelExecution{Model: "primary-model"}, true
	})
	a.retried(p)
	a.handOverAssistants()
	if adopted := b.takeOverAssistants(); len(adopted) != 1 {
		t.Fatalf("the live conversation was not adopted: %+v", adopted)
	}
	selected := stubRecoveryModels(t, proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}}})
	if !a.recoverAssistantResult(p, true, recoveryChoiceFailure(p)) {
		t.Fatal("a result that read the old owner was not forwarded after adoption")
	}
	select {
	case got := <-selected:
		if got != "fallback-model" {
			t.Fatalf("the forwarded result lost its recovery budget: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the old owner's delayed result did not resume on the new Node")
	}
}

func TestAssistantRecoveryCannotRestartOnTheOldNodeAfterHandover(t *testing.T) {
	a, b := assistantNode(t), assistantNode(t)
	residentOf(a, b)
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude", func(v *procNow) { v.Launcher = "claude"; v.Model = modelExecution{Model: "primary-model"} })
	r := a.retried(p)
	entered, release, handed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var released atomic.Bool
	releaseSend := func() {
		if released.CompareAndSwap(false, true) {
			close(release)
		}
	}
	t.Cleanup(releaseSend)
	var spawned atomic.Int32
	attempts := stubHandoverRecovery(t, a, func(n *Node, p *nodeassistant.Process, _ modelExecution) error {
		close(entered)
		<-release // the connection starts handing over before this send enters assistantSend's session lock
		defer n.execution().Writes().Take(p.ID())()
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.recoveries().Of(p.ID()) == r && n.processes.Session(p.ID()) == nil {
			n.processes.Register(p.ID(), "", testProc(agentexec.ProcessStart{ID: agentexec.SessionID(p.ID()), Agent: "claude", Launcher: "claude"}))
			spawned.Add(1)
		}
		return nil
	})
	if !a.recoverAssistantResult(p, true, recoveryChoiceFailure(p)) {
		t.Fatal("the failed turn did not enter recovery")
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("recovery did not reach the send")
	}
	go func() {
		a.handOverAssistants()
		close(handed)
	}()
	select {
	case <-handed: // an implementation that does not wait for the active send
	case <-time.After(50 * time.Millisecond):
	}
	releaseSend()
	select {
	case <-handed:
	case <-time.After(2 * time.Second):
		t.Fatal("handover did not finish after the active send returned")
	}
	// Adoption clears the old recovery map. Join the sender first so it cannot hide an old-node restart.
	attempts.wait(t)
	if adopted := b.takeOverAssistants(); len(adopted) != 1 || adopted[0] != p {
		t.Fatalf("the live conversation was not handed over: %+v", adopted)
	}
	if spawned.Load() != 0 {
		t.Fatal("the ended connection's Node started a replacement process after the new Node took over")
	}
	a.mu.Lock()
	left := a.processes.Count()
	a.mu.Unlock()
	if left != 0 {
		t.Fatal("the old Node retained a process after handover")
	}
	if b.recoveries().Of(id) != r {
		t.Fatal("the new Node did not retain the handed-over recovery")
	}
}

func TestAssistantPendingFailureUsesTheReplacementProcess(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	old := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{TasksObserved: true}, modelExecution{Model: "primary-model"})
	n.processes.Register(id, "", old)
	n.retried(old)
	models := assistantRecoveryModels
	assistantRecoveryModels = func(context.Context, *Node, string) (proto.LauncherModels, error) {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}, {ID: "second-fallback"}}}, nil
	}
	send := assistantRecoverySend
	var calls atomic.Int32
	assistantRecoverySend = func(_ context.Context, n *Node, p *nodeassistant.Process, _, _ string, execution modelExecution) error {
		call := calls.Add(1)
		if call == 1 {
			replacement := testProcAt(agentexec.ProcessStart{ID: agentexec.SessionID(p.ID()), Agent: "claude", Launcher: p.StartedWith().Launcher}, agentexec.ProcessRun{Busy: true, TasksObserved: true}, execution)
			n.mu.Lock()
			n.processes.Register(p.ID(), "", replacement)
			n.mu.Unlock()
			// The replacement's first result arrives before its recovery send has returned.
			n.recoverAssistantResult(replacement, true, recoveryChoiceFailure(replacement))
		}
		return nil
	}
	t.Cleanup(func() {
		waitWithin(t, 2*time.Second, "recovery workers finish", func() bool {
			_, sending := n.recoveries().Sending(id)
			return !sending
		})
		assistantRecoveryModels, assistantRecoverySend = models, send
	})
	n.runAssistantRecovery(old, n.failTurn(old))
	waitWithin(t, 2*time.Second, "the replacement's recovery send", func() bool { return calls.Load() >= 2 })
	if got := calls.Load(); got != 2 {
		t.Fatalf("the replacement's pending failure was dropped: %d recovery send(s), want 2", got)
	}
}

// A task's explicit execution choice keeps the same-model retry, then surfaces the error without a model switch.
func TestTaskExecutionEachTurnCanRetryWithoutModelFallback(t *testing.T) {
	f := cliTest(t)
	retryResult := filepath.Join(f.dir, "retry-result")
	t.Setenv("CLI_FAKE_RETRY_RESULT_GATE", retryResult)
	replaceFakeClaude(t, claudeLikeCLI)
	cwd := t.TempDir()
	execution := modelExecution{Strict: true}
	var id string
	var process *nodeassistant.Process
	for turn := 1; turn <= 3; turn++ {
		// Every turn and its retry receive the same transient failure from the fake process.
		if err := os.WriteFile(filepath.Join(f.dir, "attempts"), []byte("0\n"), 0600); err != nil {
			t.Fatal(err)
		}
		next, err := f.n.assistantSend(t.Context(), id, cwd, "claude", "task request", nil, "", "", execution)
		if err != nil || (id != "" && next != id) {
			t.Fatalf("send turn %d: previous=%q next=%q error=%v", turn, id, next, err)
		}
		id = next
		cliWait(t, "the same-model retry", func() bool {
			return strings.Count(f.file("user.jsonl"), `"type":"user"`) >= 2*turn
		})
		// Exercise result handling after the recovery send returns. Early results take the pending-failure path.
		cliWait(t, "the recovery send to return", func() bool {
			_, sending := f.n.recoveries().Sending(id)
			return f.n.recoveries().Of(id) != nil && !sending
		})
		if err := os.WriteFile(retryResult, nil, 0600); err != nil {
			t.Fatal(err)
		}
		f.idle(t, id)
		if err := os.Remove(retryResult); err != nil {
			t.Fatal(err)
		}
		if count := strings.Count(f.file("user.jsonl"), `"type":"user"`); count != 2*turn {
			t.Fatalf("turn %d ended after %d total attempts, want %d", turn, count, 2*turn)
		}
		p := f.proc(id)
		if p == nil {
			t.Fatalf("turn %d lost its process", turn)
		}
		if turn == 1 {
			process = p
		} else if p != process {
			t.Fatalf("turn %d replaced the process", turn)
		}
		model, failure, recovery := nowOf(p).Model, p.LastState().TurnErr, chainNow(p)
		if !model.Strict || model.Model == "fallback-model" || !strings.Contains(failure.Text, "503") {
			t.Errorf("turn %d ended with model %+v and error %q", turn, model, failure)
		}
		if recovery != nil {
			t.Errorf("turn %d left its exhausted recovery on the idle process", turn)
		}
		rows := f.n.assistantSessionsIn(nil)
		if len(rows) != 1 || rows[0].SessionID != id || rows[0].TurnErrorKind != proto.TurnErrorUser || !strings.Contains(rows[0].TurnError, "503") {
			t.Fatalf("turn %d exposed a failure for generic continuation: %+v", turn, rows)
		}
	}
	if strings.Contains(f.file("cli-argv"), "--model fallback-model") {
		t.Fatal("task silently changed models")
	}
	ctx := runtimeextras.WithClientMsgID(t.Context(), "model-retry:"+id+":1:1")
	if _, err := f.n.assistantSend(ctx, id, "", "", "Continue", nil, "", ""); !errors.Is(err, errAssistantRecoveryCancelled) {
		t.Fatalf("stale manager continuation was not refused: %v", err)
	}
	if count := strings.Count(f.file("user.jsonl"), `"type":"user"`); count != 6 {
		t.Fatalf("stale manager continuation reached the conversation: %d total sends", count)
	}
}

// claudeLikeCLI mirrors Claude Code 2.1.311 on recovery seams: no background_tasks_changed at start, a control response with the request id, the empty task set only after a repeated initialize, and the model list via a separate persona-models request.
const claudeLikeCLI = `printf '%s\n' "$*" >> "$CLI_FAKE_DIR/cli-argv"
echo '{"type":"system","subtype":"init"}'
model=primary-model
case "$*" in *'--model fallback-model'*) model=fallback-model ;; esac
inits=0
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      rid=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      if [ "$rid" = persona-models ]; then
        echo '{"type":"control_response","response":{"subtype":"success","request_id":"persona-models","response":{"models":[{"value":"default","displayName":"Default"},{"value":"primary-model","resolvedModel":"primary-model"},{"value":"fallback-model","resolvedModel":"fallback-model"}]}}}'
      else
        inits=$((inits+1))
        printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$rid"
        if [ "$inits" -ge 2 ]; then
          echo '{"type":"system","subtype":"background_tasks_changed","tasks":[]}'
        fi
      fi ;;
    *'"type":"user"'*)
      printf '%s\n' "$line" >> "$CLI_FAKE_DIR/user.jsonl"
      count=$(cat "$CLI_FAKE_DIR/attempts" 2>/dev/null || echo 0)
      count=$((count+1))
      echo "$count" > "$CLI_FAKE_DIR/attempts"
      if [ "$count" -eq 2 ] && [ -n "$CLI_FAKE_RETRY_RESULT_GATE" ]; then
        while [ ! -f "$CLI_FAKE_RETRY_RESULT_GATE" ]; do sleep 0.01; done
      fi
      printf '{"type":"stream_event","event":{"type":"message_start","message":{"model":"%s","usage":{"input_tokens":5}}},"parent_tool_use_id":null}\n' "$model"
      if [ -n "$CLI_FAKE_RETRY_RESULT_GATE" ] && [ "$count" -le 2 ]; then
        echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"API Error: 503 no eligible upstream account is currently available"}'
      elif [ "$count" -le 2 ]; then
        echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"There is an issue with the selected model (primary-model). It may not exist or you may not have access to it."}'
      else
        echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"answered by fallback"}},"parent_tool_use_id":null}'
        echo '{"type":"result","subtype":"success","is_error":false,"result":"answered by fallback"}'
      fi ;;
  esac
done
`

// A Claude conversation that never ran a background task still moves to the next model: Claude Code reports its task set only on change, so the node asks before restart (#3495).
func TestAssistantFallbackAsksClaudeForItsTasks(t *testing.T) {
	f := cliTest(t)
	replaceFakeClaude(t, claudeLikeCLI)
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "original request", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	cliWait(t, "the retry and fallback on the next launcher model", func() bool {
		return strings.Count(f.file("user.jsonl"), `"type":"user"`) == 3
	})
	f.idle(t, id)
	if p := f.proc(id); p == nil || nowOf(p).Model.Model != "fallback-model" {
		t.Fatalf("the next model did not take the turn: %+v", p)
	}
	if got := f.file("cli-argv"); !strings.Contains(got, "--model fallback-model") {
		t.Fatalf("no process was started on the fallback model: %s", got)
	}
}

// A user message while a delivered recovery turn answers must not find the process idle (it would restart mid-answer); only a recovery still holding the failed turn gives its busy back (#3495).
func TestAssistantRecoveryCancelKeepsADeliveredTurnBusy(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, tc := range []struct {
		name     string
		recovery func(*Node, *nodeassistant.Process)
		busy     bool
	}{
		{"delivered and answering", func(n *Node, p *nodeassistant.Process) { n.retried(p) }, true},
		{"still sending", func(n *Node, p *nodeassistant.Process) { n.failTurn(p) }, false},
		{"carried, not resumed yet", func(n *Node, p *nodeassistant.Process) {
			n.recoveries().Park(&n.processes, p, nil, nodeassistant.NewFailure("API Error: 503", nil), false)
		}, false},
	} {
		n := assistantNode(t)
		p := testProcAt(agentexec.ProcessStart{ID: id}, agentexec.ProcessRun{Busy: true}, modelExecution{})
		n.processes.Register(id, "", p)
		tc.recovery(n, p)
		n.cancelAssistantRecovery(id)
		busy := nowOf(p).Busy
		if busy != tc.busy {
			t.Errorf("%s: busy %v after a newer message, want %v", tc.name, busy, tc.busy)
		}
		if n.recoveries().Of(id) != nil {
			t.Errorf("%s: the newer message did not cancel the recovery", tc.name)
		}
	}
}

// A handover-carried failure goes on only once session state is in; one that cannot go on, or lands on a connection whose state did not load, ends idle instead of keeping the conversation Working (#3495).
func TestAssistantAdoptedFailureEndsWhenItCannotResume(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, tc := range []struct {
		name   string
		loaded bool
		manual bool
	}{
		{"state not loaded", false, false},
		{"refused (a manual compaction)", true, true},
	} {
		old, n := assistantNode(t), assistantNode(t)
		residentOf(old, n)
		p := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude"}, agentexec.ProcessRun{Busy: true}, modelExecution{})
		old.publishSession(p)
		old.handOverAssistants()
		failure := nodeassistant.NewFailure("API Error: 503 no eligible upstream account is currently available", nil)
		if parked, _ := old.seat().Park(p, nil, failure, old.recoveries()); !parked || len(n.takeOverAssistants()) != 1 {
			t.Fatalf("%s: the failure did not come with the conversation", tc.name)
		}
		if tc.manual {
			p.CompactionAsked("", time.Now())
		}
		n.resumeAdoptedFailures(tc.loaded)
		busy := nowOf(p).Busy
		if busy || n.recoveries().Of(id) != nil {
			t.Errorf("%s: the conversation stays Working (busy %v, recovery %v)", tc.name, busy, n.recoveries().Of(id) != nil)
		}
	}
}

// A model switch whose new start is refused leaves the conversation its live process: it stops only once the new start is checked (#3495).
func TestAssistantFallbackRefusedKeepsTheProcess(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	const id = "11111111-2222-3333-4444-555555555555"
	cwd := t.TempDir()
	old := keptProc(t, n, id, "claude", func(v *procNow) { v.Launcher, v.Cwd = "claude", cwd; v.TasksObserved = true })
	r := n.failTurn(old).Recovery()
	_, err := n.assistantSend(withAssistantRecovery(context.Background(), r, true), id, cwd, "claude", "retry", nil, "not-a-mode", "",
		modelExecution{Model: "fallback-model"})
	if err == nil {
		t.Fatal("an invalid start was accepted")
	}
	n.mu.Lock()
	current := n.processes.Session(id)
	n.mu.Unlock()
	if current != old || !old.Alive() {
		t.Fatal("the refused switch stopped the conversation's process")
	}
}

// The structured kind wins over the words and a non-429 4xx is never replayed; a Claude usage limit is read from the transcript, not the result's words (#3495).
func TestClaudeResultKindsReadTheTranscript(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	line := func(extra string) string {
		return `{"type":"assistant","uuid":"e","timestamp":"2026-01-01T12:00:00Z","isSidechain":false,"isApiErrorMessage":true,` + extra +
			`"message":{"id":"m-e","model":"<synthetic>","role":"assistant","usage":{"input_tokens":0,"output_tokens":0},` +
			`"content":[{"type":"text","text":"API Error: Rate limit reached"}]}}` + "\n"
	}
	for _, tc := range []struct {
		name, extra, want string
	}{
		{"subscription limit", `"error":"rate_limit","apiErrorStatus":429,"quotaLimits":{"status":"rejected","resetsAt":1767284400},`, proto.TurnErrorUsageLimit},
		{"authentication", `"error":"authentication_failed","apiErrorStatus":401,`, proto.TurnErrorUser},
		{"throttled", `"error":"rate_limit","apiErrorStatus":429,`, ""},
	} {
		n := assistantNode(t)
		path := filepath.Join(t.TempDir(), id+".jsonl")
		if err := os.WriteFile(path, []byte(line(tc.extra)), 0o600); err != nil {
			t.Fatal(err)
		}
		n.localTranscripts.Paths().SetNow(id, path)
		got := ""
		if kinds := n.claudeResultKinds(id); len(kinds) > 0 {
			got = kinds[0]
		}
		if got != tc.want {
			t.Errorf("%s: kind %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A default that failed before naming its model is never selected again under another alias (#3495).
func TestAssistantFallbackMarksTheResolvedDefaultUsed(t *testing.T) {
	list := proto.LauncherModels{Models: []proto.AgentModel{{ID: "default", Default: true, Resolved: "sonnet-x"}, {ID: "opus"},
		{ID: "sonnet", Resolved: "sonnet-x"}}}
	selected := stubRecoveryModels(t, list)
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	p := testProc(agentexec.ProcessStart{ID: id, Agent: "claude"})
	n.processes.Register(id, "", p)
	n.retried(p)
	n.runAssistantRecovery(p, n.failTurn(p))
	if got := <-selected; got != "opus" {
		t.Fatalf("selected %q, want opus", got)
	}
	if next, ok := n.failTurn(p).Switch(&n.processes, list, assistantrecovery.Fit{}); ok {
		t.Fatalf("the failed default is selected again as %q", next.To())
	}
}

// Stop cancels a recovery that has not started sending at once, not after the send in flight (#3495).
func TestAssistantInterruptCancelsBeforeWaiting(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.put(id, sessionState{RuntimeAssistant: true})
	n.failTurn(testProc(agentexec.ProcessStart{ID: id}))
	unlock := n.execution().Writes().Take(id) // another send holds the conversation
	done := make(chan error, 1)
	go func() { done <- interruptAssistantEntry(n, id) }()
	waitWithin(t, time.Second, "Stop cancels the recovery before the send lock is released", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.recoveries().Of(id) == nil
	})
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A turn's first failure while the connection hands over is carried to the next one, not published as final (#3495).
func TestAssistantFirstFailureInTheHandoverGapIsCarried(t *testing.T) {
	a, b := assistantNode(t), assistantNode(t)
	residentOf(a, b)
	const id = "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude", func(v *procNow) {
		v.Launcher = "claude"
		v.Model, v.Busy = modelExecution{Model: "primary-model"}, true
	})
	a.handOverAssistants()
	if !a.recoverAssistantResult(p, true, recoveryChoiceFailure(p)) {
		t.Fatal("the first failure in the handover gap was published as final")
	}
	selected := make(chan string, 1)
	stubHandoverRecovery(t, a, func(_ *Node, _ *nodeassistant.Process, execution modelExecution) error {
		selected <- execution.Model
		return nil
	})
	if adopted := b.takeOverAssistants(); len(adopted) != 1 || adopted[0] != p {
		t.Fatalf("the live conversation was not adopted: %+v", adopted)
	}
	b.resumeAdoptedFailures(true)
	select {
	case got := <-selected:
		if got != "primary-model" {
			t.Fatalf("the carried first failure did not retry primary-model first: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the carried first failure did not resume on the new Node")
	}
}

// A safeguards refusal never triggers automatic same-model retry or model switch on either Claude or Codex.
func TestAssistantSafeguardsRefusalNeverRecovers(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	got := stubRecoveryModels(t, proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}}})
	for _, agent := range []string{"claude", "codex"} {
		n := assistantNode(t)
		p := testProcAt(agentexec.ProcessStart{ID: id, Agent: agent, Launcher: agent}, agentexec.ProcessRun{}, modelExecution{Model: "primary-model"})
		n.processes.Register(id, "", p)
		if n.recoverAssistantResult(p, true, "API Error: Opus 5.5's safeguards flagged this message") || len(got) != 0 {
			t.Fatalf("%s: safeguards refusal entered automatic recovery", agent)
		}
	}
}

// A fallback the gateway does not have is the recovery's own pick: spent, the next model takes the turn; the same failure on the model the user asked for stays theirs (#4283).
func TestAssistantUnavailableFallbackMovesOn(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	const missing = "There's an issue with the selected model (ccone/claude-fable-5-2). It may not exist or you may not have access to it."
	got := stubRecoveryModels(t, proto.LauncherModels{Models: []proto.AgentModel{{ID: "default", Default: true, Resolved: "claude-opus-5-5"},
		{ID: "fable", Resolved: "ccone/claude-fable-5-2"}, {ID: "haiku", Resolved: "gemini-3.8-flash-tiered"}}})
	n := assistantNode(t)
	first := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{}, modelExecution{}, answeredOn("claude-opus-5-5"))
	n.processes.Register(id, "", first)
	n.retried(first, "fable")
	p := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{}, modelExecution{Model: "fable"})
	n.processes.Register(id, "", p)
	if !n.recoverAssistantResult(p, true, missing, proto.TurnErrorUser, assistantRecordKind) {
		t.Fatal("an unavailable fallback ended the recovery")
	}
	select {
	case m := <-got:
		if m != "haiku" {
			t.Fatalf("the chain went on to %q, want haiku", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no recovery send after the unavailable fallback")
	}
	own := assistantNode(t)
	q := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{}, modelExecution{Model: "fable"})
	own.processes.Register(id, "", q)
	if own.recoverAssistantResult(q, true, missing, proto.TurnErrorUser, assistantRecordKind) {
		t.Fatal("a model the user asked for that does not exist was replayed")
	}
}

// A fallback the gateway does not serve is remembered for its launcher, so no chain in this or another conversation picks it again until it expires (#5234).
func TestAssistantUnavailableFallbackIsRemembered(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	const missing = "There's an issue with the selected model (ccone/claude-fable-5-2). It may not exist or you may not have access to it."
	list := proto.LauncherModels{Models: []proto.AgentModel{{ID: "default", Default: true, Resolved: "claude-opus-5-5"},
		{ID: "fable", Resolved: "ccone/claude-fable-5-2"}, {ID: "haiku", Resolved: "gemini-3.8-flash-tiered"}}}
	got := stubRecoveryModels(t, list)
	n := assistantNode(t)
	first := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{}, modelExecution{}, answeredOn("claude-opus-5-5"))
	n.processes.Register(id, "", first)
	n.retried(first, "fable")
	p := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{}, modelExecution{Model: "fable"}, answeredOn("ccone/claude-fable-5-2"))
	n.processes.Register(id, "", p)
	if !n.recoverAssistantResult(p, true, missing, proto.TurnErrorUser, assistantRecordKind) {
		t.Fatal("an unavailable fallback ended the recovery")
	}
	if m := <-got; m != "haiku" || !n.processes.Unavailable("claude", "fable", "") || !n.processes.Unavailable("claude", "ccone/claude-fable-5-2", "") {
		t.Fatalf("went on to %q, want haiku, with both names of the model known to be unavailable", m)
	}
	// The next message's chain, from the configured model: after its same-model retry is spent, it must not offer fable again.
	const other = "22222222-3333-4444-5555-666666666666"
	q := testProcAt(agentexec.ProcessStart{ID: other, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{}, modelExecution{}, answeredOn("claude-opus-5-5"))
	n.mu.Lock()
	n.processes.Register(other, "", q)
	n.mu.Unlock()
	n.retried(q)
	if !n.recoverAssistantResult(q, true, "There's an issue with the selected model (claude-opus-5-5). It may not exist or you may not have access to it.") {
		t.Fatal("the transient 404 was not recovered")
	}
	if m := <-got; m != "haiku" {
		t.Fatalf("a later chain picked %q, want haiku (fable is unavailable)", m)
	}
	// Once it expires the model is offered again.
	n.processes.LeaveHolds()
	n.processes.ModelUnavailable("claude", time.Now().Add(-assistantrecovery.UnavailableDuration-time.Minute), "fable")
	used := map[string]bool{}
	n.processes.PassOver("claude", used)
	if len(used) != 0 {
		t.Fatalf("an expired unavailable model is still skipped: %v", used)
	}
}

// A model that answered here within the hour and now "does not exist" is the gateway's passing failure and is recovered; one that never answered here stays the user's to fix (#5234).
func TestAssistantTransient404OnAModelThatJustAnswered(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	const gone = "There's an issue with the selected model (claude-opus-5-5). It may not exist or you may not have access to it."
	send := assistantRecoverySend
	t.Cleanup(func() { assistantRecoverySend = send })
	got := make(chan string, 1)
	assistantRecoverySend = func(_ context.Context, _ *Node, _ *nodeassistant.Process, _, _ string, execution modelExecution) error {
		got <- execution.Model
		return nil
	}
	for _, c := range []struct {
		name     string
		answered time.Duration // ago; 0: never
		want     bool
	}{
		{"answered two minutes ago", 2 * time.Minute, true},
		{"answered yesterday", 26 * time.Hour, false},
		{"never answered here", 0, false},
	} {
		synctest.Test(t, func(t *testing.T) {
			n := assistantNode(t)
			p := testProcAt(agentexec.ProcessStart{ID: id, Agent: "claude", Launcher: "claude"}, agentexec.ProcessRun{}, modelExecution{Model: "claude-opus-5-5"})
			if c.answered > 0 {
				answeredOn("claude-opus-5-5")(p)
				time.Sleep(c.answered) // sleep-ok: advances only the synctest virtual clock
			}
			n.processes.Register(id, "", p)
			if got := n.recoverAssistantResult(p, true, gone, proto.TurnErrorUser, assistantRecordKind); got != c.want {
				t.Errorf("%s: recovered %v, want %v", c.name, got, c.want)
				return
			}
			if c.want {
				select {
				case m := <-got:
					if m != "claude-opus-5-5" {
						t.Errorf("%s: retried on %q, want the same model first", c.name, m)
					}
				case <-time.After(2 * time.Second):
					t.Errorf("%s: no retry", c.name)
				}
			}
		})
	}
}

func repliedYet(p *nodeassistant.Process) bool {
	asked, _, _ := p.TurnAsked()
	return !asked.RepliedAt.IsZero()
}
