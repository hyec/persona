package node

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/proto"
)

func findListedSession(t *testing.T, label string, rows []proto.Session, id string) proto.Session {
	t.Helper()
	for _, s := range rows {
		if s.SessionID == id {
			return s
		}
	}
	t.Fatalf("%s did not list %s", label, id)
	return proto.Session{}
}

func goalPlanLoopTranscript(cwd, prompt, condition, activeForm string, nextFire time.Time) string {
	return strings.Join([]string{
		`{"type":"user","uuid":"u1","cwd":"` + cwd + `","timestamp":"2026-12-24T08:00:00Z","message":{"role":"user","content":"` + prompt + `"}}`,
		`{"type":"attachment","uuid":"g1","timestamp":"2026-12-24T08:00:01Z","attachment":{"type":"goal_status","met":false,"sentinel":true,"condition":"` + condition + `"}}`,
		`{"type":"assistant","uuid":"p1","timestamp":"2026-12-24T08:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-plan","name":"TodoWrite","input":{"todos":[{"content":"Step 1","status":"completed","activeForm":"Done 1"},{"content":"Step 2","status":"in_progress","activeForm":"` + activeForm + `"}]}}]}}`,
		`{"type":"user","uuid":"p2","timestamp":"2026-12-24T08:00:01Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-plan","content":"ok"}]}}`,
		`{"type":"assistant","uuid":"l1","timestamp":"2026-12-24T08:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-cron","name":"CronCreate","input":{"cron":"*/15 * * * *","prompt":"recheck","recurring":false}}]}}`,
		fmt.Sprintf(`{"type":"user","uuid":"l2","timestamp":"2026-12-24T08:00:02Z","toolUseResult":{"id":"tu-cron","nextFireAt":%d,"recurring":false},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-cron","content":"ok"}]}}`, nextFire.UnixMilli()),
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-24T08:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"Working on it."}]}}`,
	}, "\n") + "\n"
}

func TestAssistantSessionsReportsGoal(t *testing.T) {
	t.Setenv("PERSONA_HOME", "")
	n, proj := claudeHome(t)
	n.metas, n.bgScans, n.state = map[string]quickMeta{}, map[string]*bgScan{}, newState()

	const id = "11111111-1111-4111-8111-111111111111"
	cwd := identity.AssistantDir(n.home)
	nextFire := time.Now().UTC().Add(time.Hour)
	transcriptPath := filepath.Join(proj, id+".jsonl")
	writeFile(t, transcriptPath, goalPlanLoopTranscript(cwd, "keep checking until tests pass", "all tests pass", "Running tests", nextFire))
	n.localTranscripts.Paths().SetNow(id, transcriptPath)
	n.processes.Register(id, "", testProc(agentexec.ProcessStart{ID: id, Cwd: cwd, Launcher: "claude", Agent: "claude", LastActive: time.Now()}))

	found := findListedSession(t, "assistantSessionsIn", n.assistantSessionsIn(nil), id)
	if found.Goal == nil || found.Goal.Objective != "all tests pass" || found.Goal.Status != proto.GoalActive {
		t.Fatalf("assistantSessionsIn Goal = %+v, want active goal %q", found.Goal, "all tests pass")
	}
	if found.Plan == nil || found.Plan.Done != 1 || found.Plan.Total != 2 || found.Plan.Current != "Running tests" {
		t.Fatalf("assistantSessionsIn Plan = %+v, want 1/2 %q", found.Plan, "Running tests")
	}
	if found.Loop == nil || found.Loop.Kind != "wakeup" || found.Loop.Cron != "*/15 * * * *" || found.Loop.NextAt.UnixMilli() != nextFire.UnixMilli() {
		t.Fatalf("assistantSessionsIn Loop = %+v, want wakeup loop at %v", found.Loop, nextFire)
	}
}

func TestScanOfflineReportsGoal(t *testing.T) {
	t.Setenv("PERSONA_HOME", "")
	n, _ := claudeHome(t)
	n.metas, n.bgScans, n.state = map[string]quickMeta{}, map[string]*bgScan{}, newState()

	const id = "22222222-2222-4222-8222-222222222222"
	cwd := identity.AssistantDir(n.home)
	proj := filepath.Join(n.home, ".claude", "projects", n.assistantProject())
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	nextFire := time.Now().UTC().Add(time.Hour)
	// Pad past scanOffline's 2 KB small-file probe threshold.
	writeFile(t, filepath.Join(proj, id+".jsonl"), goalPlanLoopTranscript(cwd, strings.Repeat("x", 2200), "deploy succeeds", "Verifying deploy", nextFire))
	n.state.Sessions[id] = sessionState{Cwd: cwd, Launcher: "claude", StartedAt: time.Now()}

	found := findListedSession(t, "scanOffline", n.scanOffline(), id)
	if found.Goal == nil || found.Goal.Objective != "deploy succeeds" || found.Goal.Status != proto.GoalActive {
		t.Fatalf("scanOffline Goal = %+v, want active goal %q", found.Goal, "deploy succeeds")
	}
	if found.Plan == nil || found.Plan.Done != 1 || found.Plan.Total != 2 || found.Plan.Current != "Verifying deploy" {
		t.Fatalf("scanOffline Plan = %+v, want 1/2 %q", found.Plan, "Verifying deploy")
	}
	if found.Loop != nil {
		t.Fatalf("scanOffline Loop = %+v, want nil on offline row", found.Loop)
	}
}

func TestCodexAssistantsAtRestReportsGoal(t *testing.T) {
	n := remoteTestNode(t)
	dir := filepath.Join(n.codexHome(), "sessions", "2026", "12", "24")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cwd := identity.AssistantDir(n.home)
	const id = "33333333-3333-4333-8333-333333333333"
	rollout := filepath.Join(dir, "rollout-2026-12-24T08-00-00-"+id+".jsonl")
	body := strings.Join([]string{
		`{"timestamp":"2026-12-24T08:00:00Z","type":"session_meta","payload":{"originator":"codex_sdk_ts","cwd":"` + cwd + `"}}`,
		`{"timestamp":"2026-12-24T08:00:01Z","type":"event_msg","payload":{"type":"thread_goal_updated","goal":{"objective":"Keep CI green","status":"active","tokensUsed":150,"tokenBudget":1000,"timeUsedSeconds":20}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(rollout, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	n.state.mu.Lock()
	n.state.Sessions[id] = sessionState{Cwd: cwd, Launcher: "codex", StartedAt: time.Now()}
	n.state.mu.Unlock()

	found := findListedSession(t, "codexAssistantsAtRest", n.codexAssistantsAtRestIn(nil, nil), id)
	if found.Goal == nil || found.Goal.Objective != "Keep CI green" || found.Goal.Status != proto.GoalActive {
		t.Fatalf("codexAssistantsAtRest Goal = %+v, want active goal %q", found.Goal, "Keep CI green")
	}
}
