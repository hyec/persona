//go:build !node_shard || node_assistant

package node

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/codexapptest"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestCodexPermissionModesReachThreadAndTurn(t *testing.T) {
	for _, tc := range []struct {
		mode, approval, sandbox, turnSandbox string
		network                              bool
	}{
		{"default", "untrusted", "workspace-write", "workspaceWrite", true},
		{"acceptEdits", "untrusted", "workspace-write", "workspaceWrite", true},
		{"auto", "on-request", "workspace-write", "workspaceWrite", false},
		{"plan", "never", "read-only", "readOnly", true},
		{proto.ModeBypass, "never", "danger-full-access", "dangerFullAccess", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			for _, method := range []string{"thread/start", "thread/resume"} {
				n := codexTestNode(t)
				withFakeHub(t, n)
				cwd := t.TempDir()
				n.noteModes(testThread, tc.mode, "")
				self := &exec.Cmd{Process: &os.Process{Pid: os.Getpid()}}
				p, c, f := newFakeCodexOn(t, n, cwd, agentexec.CodexLink{MemDir: filepath.Join(cwd, "memory")}, func(v *procNow) { v.Cmd, v.PIDStart = self, assistantPIDStart(self); v.Model.IsMain = true })
				f.results["config/read"] = map[string]any{"config": map[string]any{}}
				f.results[method] = map[string]any{"thread": map[string]any{"id": testThread}, "approvalPolicy": tc.approval, "sandbox": map[string]any{"type": tc.turnSandbox}}
				f.results["turn/start"] = map[string]any{"turn": map[string]any{"id": "active", "status": "inProgress"}}
				if err := n.openAssistantCodex(context.Background(), c, testThread, cwd, method == "thread/resume"); err != nil {
					t.Fatal(err)
				}
				var start struct {
					ApprovalPolicy, Sandbox, ThreadID string
					Config                            map[string]any
				}
				if err := json.Unmarshal(f.sent(method)[0].Params, &start); err != nil {
					t.Fatal(err)
				}
				if start.Config["tool_output_token_limit"] != float64(4096) || start.ApprovalPolicy != tc.approval || start.Sandbox != tc.sandbox || (method == "thread/resume" && start.ThreadID != testThread) {
					t.Fatalf("%s: %+v", method, start)
				}
				if err := n.deliverCodex(context.Background(), c, "", "policy check", nil); err != nil {
					t.Fatal(err)
				}
				if p.StartedWith().PIDStart != "" {
					n.mu.Lock()
					n.processes.Register(p.ID(), "", p)
					n.mu.Unlock()
					read := func() proto.SourcePermission {
						return n.sourcePermissionIn([]int{os.Getpid()}, p.ID(), "task_spawn", json.RawMessage(`{}`))
					}
					proof := read()
					if proof.Class != permissionClass(tc.mode) {
						t.Fatalf("thread and turn proof: %+v", proof)
					}
					n.noteModes(p.ID(), proto.ModePlan, "")
					if read().Valid() {
						t.Fatal("stale turn proof survived a mode change")
					}
					n.noteModes(p.ID(), tc.mode, "")
					confirmAgain := func(t *testing.T, turn string) { // in a thread and turn of its own
						f.mu.Lock()
						f.results["thread/resume"] = f.results[method]
						f.results["turn/start"] = map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}}
						f.mu.Unlock()
						codexEvent(t, c, "turn/completed", map[string]any{"threadId": testThread, "turn": map[string]string{"id": c.Turn(), "status": "completed"}})
						waitFor(t, "the task read that turn's end asked for", func() bool { return taskReader(p) == nil })
						if err := n.openAssistantCodex(t.Context(), c, testThread, cwd, true); err != nil {
							t.Fatal(err)
						}
						if err := n.deliverCodex(t.Context(), c, "", "policy check", nil); err != nil {
							t.Fatal(err)
						}
						if got := read(); got.Class != permissionClass(tc.mode) {
							t.Fatalf("the new turn's proof: %+v", got)
						}
					}
					for name, settings := range map[string]string{
						"approval":        `{"approvalPolicy":"unknown"}`,
						"sandboxAlias":    `{"sandbox":{"type":"readOnly"}}`,
						"sandboxConflict": `{"sandboxPolicy":{"type":"dangerFullAccess"},"sandbox":{"type":"readOnly"}}`,
					} {
						t.Run(name, func(t *testing.T) {
							confirmAgain(t, "turn-"+name)
							n.codexNotified(c, "thread/settings/updated", json.RawMessage(`{"threadId":"`+testThread+`","threadSettings":`+settings+`}`))
							if read().Valid() {
								t.Fatalf("policy change was attested: %s", settings)
							}
						})
					}
				}
				var turn struct {
					ApprovalPolicy string
					SandboxPolicy  struct {
						Type          string
						NetworkAccess bool
						WritableRoots []string
					}
				}
				if err := json.Unmarshal(f.sent("turn/start")[0].Params, &turn); err != nil {
					t.Fatal(err)
				}
				if turn.ApprovalPolicy != tc.approval || turn.SandboxPolicy.Type != tc.turnSandbox || turn.SandboxPolicy.NetworkAccess != tc.network {
					t.Fatalf("turn/start: %+v", turn)
				}
				if tc.turnSandbox == "workspaceWrite" && !reflect.DeepEqual(turn.SandboxPolicy.WritableRoots, []string{c.StartedWith().MemDir}) {
					t.Fatalf("memory root lost: %+v", turn.SandboxPolicy)
				}
			}
		})
	}
}

func TestCodexUnsetPermissionsDeferToLauncher(t *testing.T) {
	for _, method := range []string{"thread/start", "thread/resume"} {
		n := codexTestNode(t)
		withFakeHub(t, n)
		cwd := t.TempDir()
		p, c, f := newFakeCodex(t, n, cwd)
		f.results[method] = map[string]any{"thread": map[string]any{"id": testThread}}
		if err := n.openAssistantCodex(context.Background(), c, testThread, cwd, method == "thread/resume"); err != nil {
			t.Fatal(err)
		}
		if len(f.sent("config/read")) != 0 {
			t.Fatal("non-main thread read the main configuration")
		}
		assertNoPolicy := func(method string) {
			t.Helper()
			for _, call := range f.sent(method) {
				var params map[string]json.RawMessage
				if err := json.Unmarshal(call.Params, &params); err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"approvalPolicy", "sandbox", "sandboxPolicy", "permissions"} {
					if _, ok := params[key]; ok {
						t.Fatalf("%s overrides the launcher's %s: %s", method, key, call.Params)
					}
				}
			}
		}
		assertNoPolicy(method)
		// Effective policy is display metadata, not a user's selection. In particular, an inherited
		// workspace-write/on-request policy must keep its configured network access on later turns.
		rollout := filepath.Join(cwd, "history.jsonl")
		history := []byte(`{"type":"session_meta","payload":{"id":"` + testThread + `","cwd":"` + filepath.ToSlash(cwd) + `"}}` + "\n" +
			`{"type":"turn_context","payload":{"approval_policy":"on-request","sandbox_policy":{"type":"workspace-write","network_access":true}}}` + "\n")
		if err := os.WriteFile(rollout, history, 0o600); err != nil {
			t.Fatal(err)
		}
		n.localTranscripts.Paths().SetNow(testThread, rollout)
		n.state.put(testThread, sessionState{Launcher: "cx_test", Cwd: cwd})
		n.processes.Register(testThread, "", p)
		if mode, _ := n.modesOf(testThread); mode != "auto" {
			t.Fatalf("effective configured policy was not read: %q", mode)
		}
		for range 2 {
			if err := n.deliverCodex(context.Background(), c, "", "next turn", nil); err != nil {
				t.Fatal(err)
			}
		}
		assertNoPolicy("turn/start")
		if len(f.sent("turn/start")) != 2 {
			t.Fatal("later turns did not start")
		}
		if st, _ := n.state.get(testThread); st.AppMode != "" {
			t.Fatalf("effective policy became an explicit mode: %q", st.AppMode)
		}
		if got, err := os.ReadFile(rollout); err != nil || string(got) != string(history) {
			t.Fatal("history changed")
		}
	}
}

func TestCodexPersistedModeSurvivesRestartAndAppliesNextTurn(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	cwd := t.TempDir()
	rollout := filepath.Join(cwd, "history.jsonl")
	history := []byte("existing conversation history\n")
	if err := os.WriteFile(rollout, history, 0o600); err != nil {
		t.Fatal(err)
	}
	n.localTranscripts.Paths().SetNow(testThread, rollout)
	const other = "11111111-2222-3333-4444-555555555555"
	initial := sessionState{Launcher: "cx_test", Cwd: cwd, AppMode: "default", IsMain: true, StartedAt: time.Now().UTC()}
	n.state.put(testThread, initial)
	n.state.put(other, sessionState{Launcher: "cx_test", Cwd: cwd, AppMode: "plan"})
	untouched, _ := n.state.get(other)
	p, c, f := newFakeCodex(t, n, cwd)
	assistantPermissionUpdates(t, f)
	f.results["thread/start"] = map[string]any{"thread": map[string]any{"id": testThread}, "approvalPolicy": "untrusted", "approvalsReviewer": "user", "sandbox": codexSandboxPolicy(proto.ModeDefault, "")}
	if err := n.openAssistantCodex(t.Context(), c, "", cwd, false); err != nil {
		t.Fatal(err)
	}
	codexEvent(t, c, "turn/started", map[string]any{"threadId": testThread, "turn": map[string]string{"id": "active-turn"}})
	n.processes.Register(testThread, "", p)
	var saved []byte
	n.state.persist = func(id string, st sessionState) {
		if id != testThread {
			t.Errorf("persisted another session: %s", id)
		}
		var err error
		saved, err = json.Marshal(st)
		if err != nil {
			t.Error(err)
		}
	}
	if err := n.setModes(context.Background(), testThread, proto.ModeBypass, ""); err != nil {
		t.Fatal(err)
	}
	if err := n.deliverCodex(context.Background(), c, "", "while active", nil); err != nil {
		t.Fatal(err)
	}
	if len(f.sent("turn/start")) != 0 || len(f.sent("turn/steer")) != 1 {
		t.Fatal("changing a mode restarted an active turn")
	}
	var restored sessionState
	if err := json.Unmarshal(saved, &restored); err != nil {
		t.Fatal(err)
	}
	want := initial
	want.AppMode = proto.ModeBypass
	want.AppModeExplicit = true
	if !reflect.DeepEqual(restored, want) {
		t.Fatalf("session identity changed: %+v", restored)
	}
	n.state = newState()
	n.state.merge(map[string]sessionState{testThread: restored, other: untouched})
	n.modes = map[string]sessionModes{}
	if mode, _ := n.currentModes(testThread, quickMeta{mode: "untrusted", sandbox: "workspace-write", modeAt: time.Now().Add(time.Hour)}); mode != proto.ModeBypass {
		t.Fatalf("old rollout overrode persisted mode: %s", mode)
	}
	codexEvent(t, c, "turn/completed", map[string]any{"threadId": testThread, "turn": map[string]string{"id": "active-turn", "status": "completed"}})
	f.mu.Lock()
	f.results["thread/resume"] = map[string]any{"thread": map[string]any{"id": testThread, "path": rollout}, "approvalPolicy": "never", "approvalsReviewer": "user", "sandbox": codexSandboxPolicy(proto.ModeBypass, "")}
	f.mu.Unlock()
	if err := n.openAssistantCodex(context.Background(), c, testThread, cwd, true); err != nil {
		t.Fatal(err)
	}
	var resumed struct{ ApprovalPolicy, ThreadID string }
	if err := json.Unmarshal(f.sent("thread/resume")[0].Params, &resumed); err != nil {
		t.Fatal(err)
	}
	if resumed.ApprovalPolicy != "never" || resumed.ThreadID != testThread || n.transcriptPath(testThread) != rollout {
		t.Fatalf("persisted resume changed identity or policy: %+v", resumed)
	}
	for _, mode := range []string{proto.ModeBypass, "default", "auto", "plan", "acceptEdits"} {
		if err := n.setModes(context.Background(), testThread, mode, ""); err != nil {
			t.Fatal(err)
		}
		if err := n.deliverCodex(context.Background(), c, "", "next turn", nil); err != nil {
			t.Fatal(err)
		}
		sent := f.sent("turn/start")
		var turn struct{ ApprovalPolicy string }
		if err := json.Unmarshal(sent[len(sent)-1].Params, &turn); err != nil {
			t.Fatal(err)
		}
		approval, _ := codexPolicy(mode)
		if mode == proto.ModeDefault {
			approval = "on-request"
		} // Resume in full access has no workspace snapshot.
		if turn.ApprovalPolicy != approval {
			t.Fatalf("%s next turn used %s", mode, turn.ApprovalPolicy)
		}
	}
	if got, _ := n.state.get(other); !reflect.DeepEqual(got, untouched) {
		t.Fatalf("other session changed: %+v", got)
	}
	if got, err := os.ReadFile(rollout); err != nil || string(got) != string(history) {
		t.Fatalf("history changed: %q, %v", got, err)
	}
}

func TestCodexInheritedPolicyRefusalHasNoFallback(t *testing.T) {
	for _, method := range []string{"thread/start", "thread/resume", "turn/start"} {
		n := codexTestNode(t)
		withFakeHub(t, n)
		p, c, f := newFakeCodexOn(t, n, t.TempDir(), agentexec.CodexLink{Thread: testThread}, func(s *procNow) { s.ID = testThread })
		const refusal = "configured permissions are not allowed by managed requirements"
		f.mu.Lock()
		f.errors = map[string]string{method: refusal}
		f.mu.Unlock()
		var err error
		if method == "turn/start" {
			err = n.deliverCodex(context.Background(), c, "", "policy check", nil)
		} else {
			err = n.openAssistantCodex(context.Background(), c, testThread, p.StartedWith().Cwd, method == "thread/resume")
		}
		if err == nil || !strings.Contains(err.Error(), refusal) || len(f.sent(method)) != 1 {
			t.Fatalf("%s did not propagate the inherited-policy refusal: %v", method, err)
		}
	}
}

func TestCodexFullAccessKeepsConnectorProxyRules(t *testing.T) {
	api := newFakeAPI(t)
	n, _ := gateNode(t, api.URL, proto.LarkRule{Method: "DELETE", Path: "/messages/*", Action: "deny"})
	n.modes = map[string]sessionModes{}
	n.noteModes(testThread, proto.ModeBypass, "")
	base, release, err := openGate(n, "ex", testThread)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if approval, _ := codexPolicy(proto.ModeBypass); approval != "never" {
		t.Fatal("full access is not native never")
	}
	// These requests go directly to the proxy, without a command approval callback.
	if code, _ := send(t, "GET", base+"/api/v1/me", ""); code != http.StatusOK {
		t.Fatalf("connector read: %d", code)
	}
	for _, request := range []struct{ method, path string }{
		{"POST", "/api/v1/conversations/F1/messages"},
		{"DELETE", "/api/v1/messages/M1"},
	} {
		if code, _ := send(t, request.method, base+request.path, `{"text":"hi"}`); code != http.StatusForbidden {
			t.Fatalf("unconfirmed connector write: %d", code)
		}
	}
	if seen := api.requests(); len(seen) != 1 || seen[0].Method != "GET" {
		t.Fatalf("connector received an unconfirmed write: %+v", seen)
	}
}

func TestCodexFullAccessManagedRefusalIsReturned(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	n.noteModes(testThread, proto.ModeBypass, "")
	p, c, f := newFakeCodexOn(t, n, t.TempDir(), agentexec.CodexLink{Thread: testThread}, func(s *procNow) { s.ID = testThread })
	const refusal = "approval policy never is not allowed by managed requirements"
	f.errors = map[string]string{}
	for _, method := range []string{"thread/start", "thread/resume", "turn/start"} {
		f.mu.Lock()
		f.errors[method] = refusal
		f.mu.Unlock()
		var err error
		if method == "turn/start" {
			err = n.deliverCodex(context.Background(), c, "", "policy check", nil)
		} else {
			err = n.openAssistantCodex(context.Background(), c, testThread, filepath.Clean(p.StartedWith().Cwd), method == "thread/resume")
		}
		if err == nil || !strings.Contains(err.Error(), refusal) {
			t.Fatalf("%s did not return managed refusal: %v", method, err)
		}
		if len(f.sent(method)) != 1 {
			t.Fatalf("%s retried a refused policy", method)
		}
	}
}

func assistantPermissionUpdates(t *testing.T, f *fakeAppServer, kept ...map[string]any) {
	t.Helper()
	f.results["configRequirements/read"] = map[string]any{"requirements": nil}
	f.onCall = func(method string, raw json.RawMessage) (any, *nodekit.CodexError, bool) {
		if method != "thread/settings/update" {
			return nil, nil, false
		}
		var params map[string]any
		if err := json.Unmarshal(raw, &params); err != nil {
			t.Error(err)
		}
		if len(params) == 1 {
			return map[string]any{}, nil, true
		}
		params["approvalsReviewer"] = "user"
		for _, settings := range kept { // a server reports every setting, also those the update leaves out
			maps.Copy(settings, params)
			params = settings
		}
		if params["model"] == nil {
			params["model"] = "example"
		}
		if err := f.push(map[string]any{"method": "thread/settings/updated", "params": map[string]any{"threadId": testThread, "threadSettings": params}}); err != nil {
			t.Error(err)
		}
		return nil, nil, true
	}
}

func assistantSettings(t *testing.T) codexapptest.AssistantSettings {
	n := codexTestNode(t)
	withFakeHub(t, n)
	p, c, f := newFakeCodex(t, n, t.TempDir())
	var answer func()
	return codexapptest.AssistantSettings{
		ThreadID: testThread,
		Sandbox:  codexSandboxPolicy,
		Results:  f.results,
		Reject:   func(method, message string) { f.errors = map[string]string{method: message} },
		Updates:  func() { assistantPermissionUpdates(t, f) },
		Start:    func() error { return n.openAssistantCodex(t.Context(), c, "", p.StartedWith().Cwd, false) },
		Register: func(mode string) {
			n.state.put(testThread, sessionState{Launcher: "codex", Cwd: p.StartedWith().Cwd, OriginKnown: true, AppMode: mode})
			n.processes.Register(testThread, "", p)
		},
		SelectModel: func(model, effort, prior string, levels map[string][]string) {
			p, c, f = newFakeCodexOn(t, n, t.TempDir(), agentexec.CodexLink{Thread: testThread, SpeedModel: prior}, func(v *procNow) {
				v.ID, v.Model = testThread, modelExecution{Model: model, UseEffort: true, Effort: effort}
			})
			listModels(t, n, c, f, levels)
		},
		SwitchModel: func(model string) {
			execution := p.Runs()
			execution.Model = model
			p.SwitchedTo(execution)
		},
		Readonly: func() {
			n.state.update(testThread, func(st *sessionState) bool {
				st.DispatchReadonly = true
				return true
			})
		},
		AwaitApproval: func() {
			codexEvent(t, c, "turn/started", map[string]any{"turn": map[string]string{"id": "existing"}})
			answer = pendingAsk(c, "waiting")
		},
		EndApproval: func() (string, int, string) {
			waiting := func() int { _, _, asks, _ := c.Inventory(); return asks }
			_, turn, _, permissions := c.Standing()
			asks, mode := waiting(), permissions.Mode()
			answer()
			waitFor(t, "the approval to be answered", func() bool { return waiting() == 0 })
			codexEvent(t, c, "turn/completed", map[string]any{"turn": map[string]string{"id": "existing", "status": "completed"}})
			return turn, asks, mode
		},
		SetModes: n.setModes,
		Mode:     n.codexPermissionMode,
		Code:     refusalCode,
		Rows:     func() []proto.Session { return n.assistantSessionsIn(nil) },
		Deliver:  func(text string) error { return n.deliverCodex(t.Context(), c, "", text, nil) },
		Sent: func(method string) []json.RawMessage {
			var out []json.RawMessage
			for _, call := range f.sent(method) {
				out = append(out, json.RawMessage(call.Params))
			}
			return out
		},
	}
}

func TestCodexAssistantValidateEffectiveTurn(t *testing.T) {
	codexapptest.CheckAssistantValidateEffectiveTurn(t, assistantSettings)
}

func TestCodexAssistantPermissionWhileAwaitingApproval(t *testing.T) {
	codexapptest.CheckAssistantPermissionWhileAwaitingApproval(t, assistantSettings)
}

func TestCodexAssistantPermissionUnproven(t *testing.T) {
	codexapptest.CheckAssistantPermissionUnproven(t, assistantSettings)
}
