package integration_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/admissionline"
	"github.com/nwverse/persona/server/internal/assistant/loadadmit"
	"github.com/nwverse/persona/server/internal/assistant/settings"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

const memGiB = int64(1 << 30)

func setMemoryAvailable(devs *diskTestDevices, machine string, available int64) {
	devs.mu.Lock()
	defer devs.mu.Unlock()
	sample := healthySample()
	sample.MemTotal = 32 * memGiB
	sample.MemUsed = sample.MemTotal - available
	devs.samples[machine] = sample
}

func memoryAdmission(sessionBytes int64) map[string]any {
	cfg := map[string]any{
		"enabled":              true,
		"min_memory_bytes":     2 * memGiB,
		"hub_min_memory_bytes": 2 * memGiB,
		"max_claude_procs":     20,
	}
	if sessionBytes > 0 {
		cfg["session_memory_bytes"] = sessionBytes
	}
	return cfg
}

func startToolArgs(machine string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{
		"machine": machine, "cwd": "/tmp/work", "prompt": "Check status",
	})
	return raw
}

func assistantToolCall(machine, session, name string, args json.RawMessage) assistant.ToolCall {
	return assistant.ToolCall{MachineID: machine, SessionID: session, Name: name, Arguments: args}
}

func resultText(result proto.ToolResult) string {
	if len(result.Content) == 0 {
		return ""
	}
	return result.Content[0].Text
}

func admissionToolText(t *testing.T, result proto.ToolResult) string {
	t.Helper()
	if len(result.Content) == 0 {
		t.Fatalf("tool returned no content: %+v", result)
	}
	return resultText(result)
}

func reserveRefusalText(available, reserved, budget int64) string {
	return i18n.T(i18n.En, loadadmit.MemoryReserveKey, i18n.Args{
		"available": admissionline.HumanBytes(available),
		"limit":     admissionline.HumanBytes(2 * memGiB),
		"reserved":  admissionline.HumanBytes(reserved),
		"budget":    admissionline.HumanBytes(budget),
	})
}

func TestSessionMemoryUnconfiguredAndDirectStartRefusal(t *testing.T) {
	ctx := context.Background()
	t.Run("unset keeps legacy hard line", func(t *testing.T) {
		svc, hub, devs, _ := newDiskService(t, settings.OrchestrationAutonomous, memoryAdmission(0))
		setMemoryAvailable(devs, "busy", 4*memGiB)
		res := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "agent_start", startToolArgs("busy")))
		if res.IsError {
			t.Fatalf("unset session budget changed admission: %s", admissionToolText(t, res))
		}
		select {
		case machine := <-hub.starts:
			if machine != "busy" {
				t.Fatalf("started on %q, want busy", machine)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("expected legacy start on busy")
		}
	})

	t.Run("configured direct start refuses and recommends another machine", func(t *testing.T) {
		svc, _, devs, _ := newDiskService(t, settings.OrchestrationAutonomous, memoryAdmission(4*memGiB))
		setMemoryAvailable(devs, "busy", 5*memGiB)
		res := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "agent_start", startToolArgs("busy")))
		text := admissionToolText(t, res)
		if !res.IsError || !strings.Contains(text, reserveRefusalText(5*memGiB, 0, 4*memGiB)) {
			t.Fatalf("direct start result = %+v, want reserve refusal", res)
		}
		if !strings.Contains(text, "Idle") {
			t.Fatalf("direct start refusal did not recommend the eligible machine: %q", text)
		}
	})
}

func TestSessionMemoryConcurrentClaimsCannotSpendSameHeadroom(t *testing.T) {
	ctx := context.Background()
	svc, hub, devs, _ := newDiskService(t, settings.OrchestrationAutonomous, memoryAdmission(4*memGiB))
	setMemoryAvailable(devs, "busy", 6*memGiB)
	const callers = 6
	var wg sync.WaitGroup
	results := make([]bool, callers)
	texts := make([]string, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "agent_start", startToolArgs("busy")))
			results[i] = !res.IsError
			texts[i] = resultText(res)
		}(i)
	}
	wg.Wait()
	admitted := 0
	for i, ok := range results {
		if ok {
			admitted++
			continue
		}
		if !strings.Contains(texts[i], loadadmit.MemoryReserveKey) && !strings.Contains(texts[i], "not enough room for this session") {
			t.Errorf("loser %d returned unrelated error: %s", i, texts[i])
		}
	}
	if admitted != 1 {
		t.Fatalf("admitted %d concurrent starts, want exactly one", admitted)
	}
	select {
	case machine := <-hub.starts:
		if machine != "busy" {
			t.Fatalf("started on %q, want busy", machine)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected the admitted start")
	}
	// The first Tool call has returned and released its machine claim. The warm-up ledger must still stop the next
	// start without waiting for the resource sample to change.
	second := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "agent_start", startToolArgs("busy")))
	if !second.IsError || !strings.Contains(resultText(second), reserveRefusalText(6*memGiB, 4*memGiB, 4*memGiB)) {
		t.Fatalf("start after claim release was not stopped by the 120s ledger: %+v", second)
	}
}

type memoryQueue struct {
	Reason string    `json:"reason"`
	Key    string    `json:"key"`
	Retry  bool      `json:"retry"`
	NextAt time.Time `json:"next_at"`
}

func planArgs(policy string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"tasks": []any{map[string]any{
		"title": "Memory check", "prompt": "Run memory check", "role": "worker", "goal": "Check",
		"done_when": []string{"Done"}, "machine": "busy", "machine_policy": policy, "cwd": "/tmp/work",
	}}})
	return raw
}

func waitForMemoryQueue(t *testing.T, st *diskMemStore) memoryQueue {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case update := <-st.planUpdated:
			var tasks []struct {
				Queue *memoryQueue `json:"queue"`
			}
			if json.Unmarshal(update.Tasks, &tasks) != nil || len(tasks) == 0 || tasks[0].Queue == nil {
				continue
			}
			if tasks[0].Queue.Key == loadadmit.MemoryReserveKey {
				return *tasks[0].Queue
			}
		case <-deadline:
			t.Fatal("timed out waiting for the memory-reserve queue entry")
		}
	}
}

func TestSessionMemoryFlexibleReroutesAndFixedQueues(t *testing.T) {
	ctx := context.Background()
	t.Run("flexible reroutes", func(t *testing.T) {
		svc, hub, devs, _ := newDiskService(t, settings.OrchestrationAutonomous, memoryAdmission(4*memGiB))
		setMemoryAvailable(devs, "busy", 5*memGiB)
		res := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "task_plan", planArgs("flexible")))
		if res.IsError {
			t.Fatalf("flexible plan failed: %s", admissionToolText(t, res))
		}
		select {
		case machine := <-hub.starts:
			if machine != "idle" {
				t.Fatalf("flexible task started on %q, want idle", machine)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for rerouted start on idle")
		}
	})

	t.Run("fixed waits with retry", func(t *testing.T) {
		svc, hub, devs, st := newDiskService(t, settings.OrchestrationAutonomous, memoryAdmission(4*memGiB))
		setMemoryAvailable(devs, "busy", 5*memGiB)
		res := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "task_plan", planArgs("fixed")))
		if res.IsError {
			t.Fatalf("fixed plan failed: %s", admissionToolText(t, res))
		}
		queue := waitForMemoryQueue(t, st)
		if queue.NextAt.IsZero() || !queue.NextAt.After(time.Now()) {
			t.Fatalf("memory queue has no future retry: %+v", queue)
		}
		if !strings.Contains(queue.Reason, reserveRefusalText(5*memGiB, 0, 4*memGiB)) {
			t.Fatalf("queue reason = %q", queue.Reason)
		}
		select {
		case machine := <-hub.starts:
			t.Fatalf("refused fixed task started on %q", machine)
		default:
		}
	})
}

func installStoppedResumeWorker(hub *diskTestHub) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	hub.sessions["busy"] = append(hub.sessions["busy"], proto.Session{
		SessionID: "stopped-worker", Cwd: "/tmp/work", Status: proto.StatusOffline,
	})
}

func stoppedResumeArgs() json.RawMessage {
	args, _ := json.Marshal(map[string]any{
		"machine": "busy", "session_id": "stopped-worker", "text": "Continue",
		"resume": true, "resume_why": "Continue the existing investigation", "todo_id": "missing-todo",
	})
	return args
}

func TestAgentSendResumeWithoutSessionOverrideStillRunsExistingGate(t *testing.T) {
	ctx := context.Background()
	t.Run("existing memory line refuses", func(t *testing.T) {
		svc, hub, devs, _ := newDiskService(t, settings.OrchestrationAutonomous, memoryAdmission(0))
		installStoppedResumeWorker(hub)
		setMemoryAvailable(devs, "busy", memGiB)
		res := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "agent_send", stoppedResumeArgs()))
		want := i18n.T(i18n.En, "assistant-tasks.admission_memory", i18n.Args{
			"available": admissionline.HumanBytes(memGiB), "limit": admissionline.HumanBytes(2 * memGiB),
		})
		if !res.IsError || !strings.Contains(resultText(res), want) {
			t.Fatalf("resume bypassed the existing memory gate: %+v", res)
		}
		if strings.Contains(resultText(res), loadadmit.MemoryReserveKey) {
			t.Fatalf("unset session override must not enable the reserve refusal: %s", resultText(res))
		}
	})

	t.Run("green gate passes resume admission", func(t *testing.T) {
		svc, hub, devs, _ := newDiskService(t, settings.OrchestrationAutonomous, memoryAdmission(0))
		installStoppedResumeWorker(hub)
		setMemoryAvailable(devs, "busy", 28*memGiB)
		res := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "agent_send", stoppedResumeArgs()))
		if !res.IsError || !strings.Contains(resultText(res), "todo_id missing-todo: there is no such to-do") {
			t.Fatalf("green existing gate did not pass resume to to-do validation: %+v", res)
		}
	})
}

func TestAgentSendResumeConcurrentClaimsPreventDoubleSpend(t *testing.T) {
	ctx := context.Background()
	svc, hub, devs, _ := newDiskService(t, settings.OrchestrationAutonomous, memoryAdmission(4*memGiB))
	installStoppedResumeWorker(hub)
	setMemoryAvailable(devs, "busy", 6*memGiB)
	const callers = 3
	var wg sync.WaitGroup
	texts := make([]string, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "agent_send", stoppedResumeArgs()))
			texts[i] = resultText(res)
		}(i)
	}
	wg.Wait()
	passed, refused := 0, 0
	for _, text := range texts {
		switch {
		case strings.Contains(text, "todo_id missing-todo: there is no such to-do"):
			passed++
		case strings.Contains(text, reserveRefusalText(6*memGiB, 4*memGiB, 4*memGiB)):
			refused++
		default:
			t.Errorf("unexpected resume result: %s", text)
		}
	}
	if passed != 1 || refused != callers-1 {
		t.Fatalf("resume admission passed=%d refused=%d, want 1 and %d", passed, refused, callers-1)
	}
}

func TestAgentSendResumePlacementPreflight(t *testing.T) {
	ctx := context.Background()
	svc, hub, devs, _ := newDiskService(t, settings.OrchestrationAutonomous, memoryAdmission(4*memGiB))
	hub.mu.Lock()
	hub.sessions["busy"] = append(hub.sessions["busy"], proto.Session{
		SessionID: "stopped-worker", Cwd: "/tmp/work", Status: proto.StatusOffline,
	})
	hub.mu.Unlock()
	setMemoryAvailable(devs, "busy", 5*memGiB)
	args, _ := json.Marshal(map[string]any{
		"machine": "busy", "session_id": "stopped-worker", "text": "Continue",
		"resume": true, "resume_why": "Continue the existing investigation", "todo_id": "missing-todo",
	})
	call := assistantToolCall("busy", "main-sess", "agent_send", args)
	res := svc.Tool(ctx, call)
	text := admissionToolText(t, res)
	if !res.IsError || !strings.Contains(text, reserveRefusalText(5*memGiB, 0, 4*memGiB)) {
		t.Fatalf("resume admission result = %+v, want reserve refusal", res)
	}
	if strings.Contains(text, "Recommended computer:") {
		t.Fatalf("a session fixed to its computer was offered a machine transfer: %s", text)
	}

	setMemoryAvailable(devs, "busy", 28*memGiB)
	res = svc.Tool(ctx, call)
	text = admissionToolText(t, res)
	if strings.Contains(text, "not enough room for this session") {
		t.Fatalf("adequate memory still rejected by preflight: %s", text)
	}
	if !res.IsError || !strings.Contains(text, "todo_id missing-todo: there is no such to-do") {
		t.Fatalf("expected the resume to pass admission and reach the exact missing-to-do check, got %+v", res)
	}

	// The failed to-do validation returns through the same defer that releases the claim; its startup reservation
	// remains, so an immediately following start cannot spend the same headroom.
	setMemoryAvailable(devs, "busy", 6*memGiB)
	start := svc.Tool(ctx, assistantToolCall("busy", "main-sess", "agent_start", startToolArgs("busy")))
	if !start.IsError || !strings.Contains(resultText(start), reserveRefusalText(6*memGiB, 4*memGiB, 4*memGiB)) {
		t.Fatalf("start immediately after resume was not stopped by the ledger: %+v", start)
	}
}
