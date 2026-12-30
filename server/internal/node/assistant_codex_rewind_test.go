//go:build !node_shard || node_assistant

package node

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/modelhttp"
	"github.com/nwverse/persona/server/internal/node/agentexec"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func newDynamicFakeCodex(t *testing.T, n *Node, id, cwd string, source codexSource, handler func(method string, params map[string]any) (any, *nodekit.CodexError)) (*nodeassistant.Process, *nodeassistant.CodexConn) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := testProc(agentexec.ProcessStart{ID: agentexec.SessionID(id), Agent: "codex", Launcher: "codex", Cwd: cwd, Stdin: inW, Born: time.Now(), LastActive: time.Now()})
	n.seat().Connects(p)
	c := nodeassistant.NewCodexConn(p, agentexec.CodexLink{Key: "proc-rewind", Thread: id, ResumeHome: source.home, ResumeThread: source.thread, ResumePath: source.path}, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(inR)
		sc.Buffer(make([]byte, 64*1024), 4<<20)
		for sc.Scan() {
			var m agentexec.CodexMessage
			if json.Unmarshal(sc.Bytes(), &m) != nil || m.Method == "" || len(m.ID) == 0 {
				continue
			}
			var params map[string]any
			_ = json.Unmarshal(m.Params, &params)
			res, cerr := handler(m.Method, params)
			var frame map[string]any
			if cerr != nil {
				frame = map[string]any{"id": m.ID, "error": cerr}
			} else {
				if res == nil {
					res = map[string]any{}
				}
				frame = map[string]any{"id": m.ID, "result": res}
			}
			b, _ := json.Marshal(frame)
			_, _ = outW.Write(append(b, '\n'))
		}
	}()
	go n.readAssistant(p, outR)
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outW.Close()
		<-done
	})
	return p, c
}

func writeAssistantCodexRollout(t *testing.T, path, threadID, cwd string, userPrompts [][2]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var lines []string
	meta, _ := json.Marshal(map[string]any{
		"type":    "session_meta",
		"payload": map[string]any{"id": threadID, "cwd": cwd},
	})
	lines = append(lines, string(meta))
	for i, pair := range userPrompts {
		uLine, _ := json.Marshal(map[string]any{
			"type": "event_msg",
			"payload": map[string]any{
				"type":    "item_completed",
				"turn_id": pair[0],
				"item": map[string]any{
					"type": "UserMessage",
					"id":   "u-" + pair[0],
					"content": []map[string]any{
						{"type": "text", "text": "<persona-context>live snapshot</persona-context>"},
						{"type": "text", "text": pair[1]},
					},
				},
			},
		})
		aLine, _ := json.Marshal(map[string]any{
			"type": "event_msg",
			"payload": map[string]any{
				"type":    "item_completed",
				"turn_id": pair[0],
				"item": map[string]any{
					"type": "AgentMessage",
					"id":   "a-" + pair[0],
					"content": []map[string]any{
						{"type": "text", "text": "Reply " + pair[0]},
					},
				},
			},
		})
		_ = i
		lines = append(lines, string(uLine), string(aLine))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCodexAssistantRewindRevertAndRollbackFallback(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "thread_revert"
		if legacy {
			name = "thread_rollback_fallback"
		}
		t.Run(name, func(t *testing.T) {
			n := codexTestNode(t)
			n.codices = newCodexRegistry()
			home := sessionScopePathIn(t.TempDir(), nil)
			n.configureCodex(proto.CodexConfig{Homes: []string{home}})
			asstDir := identity.AssistantDir(n.home)
			if err := os.MkdirAll(asstDir, 0o700); err != nil {
				t.Fatal(err)
			}
			const rawID = "11111111-2222-4333-8444-555555555501"
			rollout := filepath.Join(home, "sessions", "2026", "11", "30", "rollout-2026-11-30T00-00-00-"+rawID+".jsonl")
			pairs := [][2]string{{"t1", "first ask"}, {"t2", "second ask"}, {"t3", "third ask"}}
			writeAssistantCodexRollout(t, rollout, rawID, asstDir, pairs)
			sid := n.registerCodex(home, rawID, rollout)
			if sid == "" || sid == rawID {
				t.Fatalf("alternate home session ID = %q", sid)
			}
			source, ok := n.codexAssistantResumeSource(sid, nil)
			if !ok || source.home != home || source.thread != rawID {
				t.Fatalf("resolved alternate source = %+v, present=%t", source, ok)
			}

			var mu sync.Mutex
			turns := []codexRewindTurn{
				rewindTurn("t1", "<persona-context>live snapshot</persona-context>\nfirst ask"),
				rewindTurn("t2", "<persona-context>live snapshot</persona-context>\nsecond ask"),
				rewindTurn("t3", "<persona-context>live snapshot</persona-context>\nthird ask"),
			}
			methods := map[string]int{}
			var fullReads int
			p, cx := newDynamicFakeCodex(t, n, sid, asstDir, source, func(method string, params map[string]any) (any, *nodekit.CodexError) {
				mu.Lock()
				defer mu.Unlock()
				methods[method]++
				switch method {
				case "thread/resume", "thread/read", "thread/turns/list", "thread/revert", "thread/rollback":
					if params["threadId"] != rawID {
						t.Errorf("%s used thread ID %v, want %q", method, params["threadId"], rawID)
						return nil, &nodekit.CodexError{Code: -32602, Message: "wrong thread ID"}
					}
				}
				switch method {
				case "initialize":
					return map[string]any{"codexHome": home}, nil
				case "thread/resume":
					return map[string]any{"thread": map[string]any{"id": rawID, "path": rollout}}, nil
				case "thread/read":
					thread := map[string]any{"id": rawID, "status": map[string]any{"type": "idle"}}
					if params["includeTurns"] == true {
						fullReads++
						thread["turns"] = turns
					}
					return map[string]any{"thread": thread}, nil
				case "thread/turns/list":
					if legacy {
						return nil, &nodekit.CodexError{Code: -32601, Message: "method not found"}
					}
					return map[string]any{"data": turns}, nil
				case "thread/revert":
					if legacy {
						return nil, &nodekit.CodexError{Code: -32601, Message: "method not found"}
					}
					beforeID, _ := params["beforeTurnId"].(string)
					for i, tr := range turns {
						if tr.ID == beforeID {
							turns = turns[:i]
							pairs = pairs[:i]
							break
						}
					}
					writeAssistantCodexRollout(t, rollout, rawID, asstDir, pairs)
					return map[string]any{"thread": map[string]any{"id": rawID, "path": rollout}}, nil
				case "thread/rollback":
					num := int(params["numTurns"].(float64))
					keep := max(0, len(turns)-num)
					turns = turns[:keep]
					pairs = pairs[:keep]
					writeAssistantCodexRollout(t, rollout, rawID, asstDir, pairs)
					return map[string]any{"thread": map[string]any{"id": rawID, "path": rollout}}, nil
				}
				return map[string]any{}, nil
			})
			if err := n.openAssistantCodex(t.Context(), cx, sid, asstDir, true); err != nil {
				t.Fatal(err)
			}
			n.mu.Lock()
			if p.ID() != sid || n.localTranscripts.Paths().Path(sid) != rollout || n.localTranscripts.Paths().Path(rawID) != "" {
				n.mu.Unlock()
				t.Fatal("resuming an alternate home lost the public session ID")
			}
			n.processes.Register(sid, "", p)
			if n.ctxSent == nil {
				n.ctxSent = map[string]map[string]string{}
			}
			n.ctxSent[sid] = map[string]string{"k": "v"}
			n.mu.Unlock()
			n.state.put(sid, sessionState{Cwd: asstDir, Launcher: "codex"})
			f, err := n.file(sid)
			if err != nil {
				t.Fatal(err)
			}
			_, _, _ = f.RefreshSpan()
			itemsBefore, _, spanBefore := f.Page(0, 100)
			var targetID string
			for _, it := range itemsBefore {
				if it.Role == "user" && strings.Contains(it.Text, "second ask") {
					targetID = it.ID
					break
				}
			}
			if targetID == "" {
				t.Fatalf("missing second ask item in rollout: %+v", itemsBefore)
			}
			// Rewind by target_item_id + expected_history.
			res, err := n.rewind(context.Background(), sid, rewindOpts{
				TargetItemID:    targetID,
				ExpectedHistory: spanBefore.History,
				Restore:         RestoreConversation,
				Reason:          proto.RewindReasonEdit,
			})
			if err != nil {
				t.Fatalf("codex assistant rewind failed: %v", err)
			}
			if res["prompt"] != "second ask" || res["code_restored"] != false || res["input_cleared"] != true || res["first_message"] != false {
				t.Fatalf("unexpected rewind result: %+v", res)
			}
			n.mu.Lock()
			ctxStillSent := len(n.ctxSent[sid]) > 0
			publicPath, rawPath := n.localTranscripts.Paths().Path(sid), n.localTranscripts.Paths().Path(rawID)
			n.mu.Unlock()
			if ctxStillSent {
				t.Fatal("expected n.ctxSent cleared after codex assistant rewind")
			}
			if publicPath != rollout || rawPath != "" {
				t.Fatalf("rewind cached public path %q, raw path %q", publicPath, rawPath)
			}
			// Rewind first message too -> first_message=true.
			itemsMid, _, _ := f.Page(0, 100)
			if len(itemsMid) == 0 || strings.Contains(historyText(itemsMid), "second ask") {
				t.Fatalf("expected second ask removed, got %+v", itemsMid)
			}
			resFirst, err := n.rewind(context.Background(), sid, rewindOpts{
				TargetItemID: itemsMid[0].ID,
				Restore:      RestoreConversation,
			})
			if err != nil {
				t.Fatalf("first-message codex assistant rewind failed: %v", err)
			}
			if resFirst["first_message"] != true {
				t.Fatalf("expected first_message=true, got %+v", resFirst)
			}
			mu.Lock()
			defer mu.Unlock()
			wantRollback, wantFullReads := 0, 0
			if legacy {
				wantRollback, wantFullReads = 2, 4
			}
			for method, want := range map[string]int{
				"thread/resume": 1, "thread/read": 2 + wantFullReads, "thread/turns/list": 4,
				"thread/revert": 2, "thread/rollback": wantRollback,
			} {
				if methods[method] != want {
					t.Errorf("%s called %d times, want %d (methods=%v)", method, methods[method], want, methods)
				}
			}
			if fullReads != wantFullReads {
				t.Errorf("full read fallbacks = %d, want %d", fullReads, wantFullReads)
			}
		})
	}
}

func TestCodexAssistantRewindRefusalsAndLauncherCapabilities(t *testing.T) {
	n := codexTestNode(t)
	asstDir := identity.AssistantDir(n.home)
	if err := os.MkdirAll(asstDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const codexSID = "11111111-2222-4333-8444-555555555502"
	const traexSID = "11111111-2222-4333-8444-555555555503"
	n.state.put(codexSID, sessionState{Cwd: asstDir, Launcher: "codex"})
	n.state.put(traexSID, sessionState{Cwd: asstDir, Launcher: "traex"})

	// Codex assistant row advertises rewind=true, rewind_code=false, edit_in_place=true.
	codexRow := proto.Session{SessionID: codexSID, Cwd: asstDir, Agent: "codex"}
	n.decorateIn(&codexRow, nil)
	if codexRow.Capabilities == nil || codexRow.Capabilities.Rewind == nil || !*codexRow.Capabilities.Rewind ||
		codexRow.Capabilities.RewindCode == nil || *codexRow.Capabilities.RewindCode || !codexRow.Capabilities.EditInPlace {
		t.Fatalf("expected codex assistant rewind=true edit_in_place=true, got %+v", codexRow.Capabilities)
	}

	// TRAE CLI assistant row advertises rewind=false, edit_in_place=false and refuses rewind.
	traexRow := proto.Session{SessionID: traexSID, Cwd: asstDir, Agent: traexAgent}
	n.decorateIn(&traexRow, nil)
	if traexRow.Capabilities == nil || traexRow.Capabilities.Rewind == nil || *traexRow.Capabilities.Rewind || traexRow.Capabilities.EditInPlace {
		t.Fatalf("expected traex assistant rewind=false edit_in_place=false, got %+v", traexRow.Capabilities)
	}
	n.mu.Lock()
	n.processes.Register(traexSID, "", testProc(agentexec.ProcessStart{ID: traexSID, Agent: traexAgent, Cwd: asstDir, Born: time.Now()}))
	n.mu.Unlock()
	_, err := n.rewind(context.Background(), traexSID, rewindOpts{Prompt: "hi", Occurrence: 1, Restore: RestoreConversation})
	if code := rewindRPCErrorCode(t, err); code != rewindUnsupported {
		t.Fatalf("expected %s for traex assistant, got %q (%v)", rewindUnsupported, code, err)
	}

	// Busy Codex assistant is refused with rewind_busy.
	busyCodex := testProcAt(agentexec.ProcessStart{ID: codexSID, Agent: "codex", Cwd: asstDir, Born: time.Now()}, agentexec.ProcessRun{Busy: true}, modelExecution{})
	n.mu.Lock()
	n.processes.Register(codexSID, "", busyCodex)
	n.mu.Unlock()
	_, err = n.rewind(context.Background(), codexSID, rewindOpts{Prompt: "hi", Occurrence: 1, Restore: RestoreConversation})
	if code := rewindRPCErrorCode(t, err); code != rewindBusy {
		t.Fatalf("expected %s for busy codex assistant, got %q (%v)", rewindBusy, code, err)
	}

	// code_and_conversation is refused on Codex assistant.
	_, err = n.rewind(context.Background(), codexSID, rewindOpts{Prompt: "hi", Occurrence: 1, Restore: RestoreCodeAndConv})
	if code := rewindRPCErrorCode(t, err); code != rewindUnsupported {
		t.Fatalf("expected %s for code_and_conversation, got %q (%v)", rewindUnsupported, code, err)
	}
}

func TestRuntimeAssistantRewindRoutingAndUnsupportedRuntimeCaps(t *testing.T) {
	n := codexTestNode(t)
	if n.runtimes == nil {
		n.runtimes = newRuntimeRegistry()
	}
	asstDir := identity.AssistantDir(n.home)
	if err := os.MkdirAll(asstDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Supported runtime (Antigravity with caps.rewind=true).
	const agySID = "agy-11111111-2222-4333-8444-555555555510"
	var gotParams map[string]any
	agyConn, closeAgy := fakeRuntimePeer(t, func(method string, raw json.RawMessage) (any, error) {
		if method == "session.rewind" {
			_ = json.Unmarshal(raw, &gotParams)
			return map[string]any{
				"prompt":        "edited prompt",
				"restore":       "conversation",
				"code_restored": false,
				"input_cleared": true,
				"history":       "new-hist",
			}, nil
		}
		return map[string]any{}, nil
	})
	defer closeAgy()
	hAgy := n.runtimes.add(agyConn)
	var agyHello runtimeHello
	agyHello.Runtime, agyHello.Agent, agyHello.Name = "agy", agyAgent, "Antigravity"
	agyHello.Caps.Assistant, agyHello.Caps.Send, agyHello.Caps.Interrupt, agyHello.Caps.Rewind = true, true, true, true
	hAgy.mu.Lock()
	hAgy.acceptHello(agyHello)
	hAgy.mu.Unlock()
	n.runtimes.setSessions(hAgy, normalizeRuntimeSessions(hAgy, []proto.Session{
		{SessionID: agySID, Cwd: asstDir, Agent: agyAgent, Status: proto.StatusIdle},
	}))
	n.state.put(agySID, sessionState{Cwd: asstDir, Launcher: "agy", RuntimeAssistant: true})
	n.mu.Lock()
	if n.ctxSent == nil {
		n.ctxSent = map[string]map[string]string{}
	}
	n.ctxSent[agySID] = map[string]string{"k": "v"}
	n.mu.Unlock()
	rawReq, _ := json.Marshal(map[string]any{
		"session_id":       agySID,
		"target_item_id":   "2#0",
		"expected_history": "h1",
		"restore":          "conversation",
		"reason":           "edit",
	})
	out, err := n.handle(context.Background(), "session.rewind", rawReq)
	if err != nil {
		t.Fatalf("runtime assistant session.rewind failed: %v", err)
	}
	res := out.(map[string]any)
	if res["prompt"] != "edited prompt" || res["history"] != "new-hist" {
		t.Fatalf("unexpected runtime assistant rewind result: %+v", res)
	}
	if gotParams["assistant"] != true || gotParams["target_item_id"] != "2#0" || gotParams["expected_history"] != "h1" || gotParams["reason"] != "edit" {
		t.Fatalf("runtime did not receive assistant rewind params: %+v", gotParams)
	}
	n.mu.Lock()
	stillSent := len(n.ctxSent[agySID]) > 0
	n.mu.Unlock()
	if stillSent {
		t.Fatal("expected n.ctxSent cleared after runtime assistant rewind")
	}

	// Verify listed capabilities on both supported (agy) and unsupported (customrt) runtime assistants.
	const otherSID = "other-11111111-2222-4333-8444-555555555511"
	otherConn, closeOther := fakeRuntimePeer(t, func(string, json.RawMessage) (any, error) { return map[string]any{}, nil })
	defer closeOther()
	hOther := n.runtimes.add(otherConn)
	var otherHello runtimeHello
	otherHello.Runtime, otherHello.Agent, otherHello.Name = "customrt", "custom", "Custom"
	otherHello.Caps.Assistant, otherHello.Caps.Send, otherHello.Caps.Rewind = true, true, false
	hOther.mu.Lock()
	hOther.acceptHello(otherHello)
	hOther.mu.Unlock()
	n.runtimes.setSessions(hOther, normalizeRuntimeSessions(hOther, []proto.Session{
		{SessionID: otherSID, Cwd: asstDir, Agent: "custom", Status: proto.StatusIdle},
	}))
	n.state.put(otherSID, sessionState{Cwd: asstDir, Launcher: "customrt", RuntimeAssistant: true})

	if row, _, ok := n.runtimes.rowOf(agySID); !ok || row.Capabilities == nil || row.Capabilities.Rewind == nil || !*row.Capabilities.Rewind || !row.Capabilities.EditInPlace {
		t.Fatalf("expected agy runtime assistant rewind=true edit_in_place=true, got %+v", row.Capabilities)
	}
	if row, _, ok := n.runtimes.rowOf(otherSID); !ok || row.Capabilities == nil || row.Capabilities.Rewind == nil || *row.Capabilities.Rewind || row.Capabilities.EditInPlace {
		t.Fatalf("expected unsupported runtime assistant rewind=false edit_in_place=false, got %+v", row.Capabilities)
	}
	badReq, _ := json.Marshal(map[string]any{
		"session_id": otherSID,
		"prompt":     "hi",
		"occurrence": 1,
		"restore":    "conversation",
	})
	_, err = n.handle(context.Background(), "session.rewind", badReq)
	if code := rewindRPCErrorCode(t, err); code != rewindUnsupported {
		t.Fatalf("expected %s for unsupported runtime assistant, got %q (%v)", rewindUnsupported, code, err)
	}
}

func TestRuntimeAssistantOfflineRowCanRewindWhenConnected(t *testing.T) {
	n := codexTestNode(t)
	if n.runtimes == nil {
		n.runtimes = newRuntimeRegistry()
	}
	asstDir := identity.AssistantDir(n.home)
	if err := os.MkdirAll(asstDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const agySID = "agy-11111111-2222-4333-8444-555555555599"
	var calls int
	agyConn, closeAgy := fakeRuntimePeer(t, func(method string, _ json.RawMessage) (any, error) {
		if method == "session.rewind" {
			calls++
			return map[string]any{
				"prompt":        "edited prompt",
				"restore":       "conversation",
				"code_restored": false,
				"input_cleared": true,
				"history":       "new-hist",
			}, nil
		}
		return map[string]any{}, nil
	})
	defer closeAgy()
	hAgy := n.runtimes.add(agyConn)
	var agyHello runtimeHello
	agyHello.Runtime, agyHello.Agent, agyHello.Name = "agy", agyAgent, "Antigravity"
	agyHello.Caps.Assistant, agyHello.Caps.Send, agyHello.Caps.Interrupt, agyHello.Caps.Rewind = true, true, true, true
	hAgy.mu.Lock()
	hAgy.acceptHello(agyHello)
	hAgy.mu.Unlock()
	n.state.put(agySID, sessionState{Cwd: asstDir, Launcher: "agy", RuntimeAssistant: true})

	// An idle/offline-listed runtime assistant row can still rewind when its runtime is connected (#22457).
	n.runtimes.setSessions(hAgy, normalizeRuntimeSessions(hAgy, []proto.Session{
		{SessionID: agySID, Cwd: asstDir, Agent: agyAgent, Status: proto.StatusOffline},
	}))
	rawReq, _ := json.Marshal(map[string]any{
		"session_id":     agySID,
		"target_item_id": "2#0",
		"restore":        "conversation",
		"reason":         "edit",
	})
	out, err := n.handle(context.Background(), "session.rewind", rawReq)
	if err != nil {
		t.Fatalf("offline runtime assistant session.rewind failed: %v", err)
	}
	if calls != 1 || out.(map[string]any)["history"] != "new-hist" {
		t.Fatalf("unexpected runtime assistant offline rewind result: calls=%d out=%+v", calls, out)
	}

	// Working and blocked runtime assistants remain refused with rewind_busy.
	for _, st := range []string{proto.StatusWorking, proto.StatusBlocked} {
		n.runtimes.setSessions(hAgy, normalizeRuntimeSessions(hAgy, []proto.Session{
			{SessionID: agySID, Cwd: asstDir, Agent: agyAgent, Status: st},
		}))
		_, err := n.handle(context.Background(), "session.rewind", rawReq)
		if code := rewindRPCErrorCode(t, err); code != rewindBusy {
			t.Fatalf("status=%s: expected %s, got %q (%v)", st, rewindBusy, code, err)
		}
	}
}

func fakeRuntimePeer(t *testing.T, onCall func(method string, params json.RawMessage) (any, error)) (*rpc.Peer, func()) {
	t.Helper()
	aR, bW := io.Pipe()
	bR, aW := io.Pipe()
	client := rpc.New("node", aW)
	server := rpc.New("runtime", bW)
	server.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
		return onCall(method, params)
	}
	go func() { _ = client.Serve(context.Background(), aR) }()
	go func() { _ = server.Serve(context.Background(), bR) }()
	return client, func() {
		_ = aW.Close()
		_ = bW.Close()
		_ = aR.Close()
		_ = bR.Close()
	}
}

func TestCodexRewindAfterNonAuthoredInputs(t *testing.T) {
	heartbeat := "<heartbeat><automation_id>auto-1</automation_id><current_time_iso>2026-12-08T09:00:00Z</current_time_iso><instructions>first ask</instructions></heartbeat>"
	peerRelay := "<paseo-system version=\"1\" kind=\"agent-message\" source-agent-id=\"peer-1\" message-id=\"m1\">\nfirst ask\n</paseo-system>"
	wakeNotice := "<paseo-system version=\"1\" kind=\"agent-notification\" source-agent-id=\"child-1\" message-id=\"m2\" event=\"finished\">\nAgent child-1 (helper) finished.\n</paseo-system>"
	superviseRound := prompts.RenderSupervise(prompts.Supervise{
		Fresh:   true,
		Entries: []prompts.SuperviseEntry{{ID: "todo_1", Title: "deploy", Kind: "review"}},
	})
	if !prompts.IsSuperviseRound(superviseRound) {
		t.Fatalf("expected RenderSupervise(Fresh:true) to satisfy IsSuperviseRound")
	}

	type rolloutTurn struct {
		turnID string
		users  [][2]string // (itemID, text)
	}
	writeRollout := func(t *testing.T, path, threadID, cwd string, spec []rolloutTurn) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		var lines []string
		meta, _ := json.Marshal(map[string]any{
			"type":    "session_meta",
			"payload": map[string]any{"id": threadID, "cwd": cwd},
		})
		lines = append(lines, string(meta))
		for _, tr := range spec {
			started, _ := json.Marshal(map[string]any{
				"type":    "event_msg",
				"payload": map[string]any{"type": "task_started", "turn_id": tr.turnID},
			})
			lines = append(lines, string(started))
			for _, u := range tr.users {
				uLine, _ := json.Marshal(map[string]any{
					"type": "event_msg",
					"payload": map[string]any{
						"type":    "item_completed",
						"turn_id": tr.turnID,
						"item": map[string]any{
							"type":    "UserMessage",
							"id":      u[0],
							"content": []map[string]any{{"type": "text", "text": u[1]}},
						},
					},
				})
				lines = append(lines, string(uLine))
			}
			aLine, _ := json.Marshal(map[string]any{
				"type": "event_msg",
				"payload": map[string]any{
					"type":    "item_completed",
					"turn_id": tr.turnID,
					"item": map[string]any{
						"type":    "AgentMessage",
						"id":      "a-" + tr.turnID,
						"content": []map[string]any{{"type": "text", "text": "Reply " + tr.turnID}},
					},
				},
			})
			done, _ := json.Marshal(map[string]any{
				"type":    "event_msg",
				"payload": map[string]any{"type": "task_complete", "turn_id": tr.turnID},
			})
			lines = append(lines, string(aLine), string(done))
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	rawSpec := []rolloutTurn{
		{turnID: "t1", users: [][2]string{{"u-t1", "<persona-context>live snapshot</persona-context>\nfirst ask"}, {"u-t1-steer", "first ask"}}},
		{turnID: "t2", users: [][2]string{{"u-t2", heartbeat}}},
		{turnID: "t3", users: [][2]string{{"u-t3", peerRelay}}},
		{turnID: "t4", users: [][2]string{{"u-t4", wakeNotice}}},
		{turnID: "t5", users: [][2]string{{"u-t5", superviseRound}}},
		{turnID: "t6", users: [][2]string{{"u-t6", "<persona-context>live snapshot</persona-context>\nsecond ask"}}},
	}

	t.Run("end-to-end rewindCodexAssistant succeeds after trailing non-authored turns", func(t *testing.T) {
		n := codexTestNode(t)
		n.codices = newCodexRegistry()
		home := sessionScopePathIn(t.TempDir(), nil)
		n.configureCodex(proto.CodexConfig{Homes: []string{home}})
		asstDir := identity.AssistantDir(n.home)
		if err := os.MkdirAll(asstDir, 0o700); err != nil {
			t.Fatal(err)
		}
		const rawID = "11111111-2222-4333-8444-555555555599"
		rollout := filepath.Join(home, "sessions", "2026", "12", "08", "rollout-2026-12-08T00-00-00-"+rawID+".jsonl")
		spec := append([]rolloutTurn(nil), rawSpec...)
		writeRollout(t, rollout, rawID, asstDir, spec)
		sid := n.registerCodex(home, rawID, rollout)

		var mu sync.Mutex
		turns := []codexRewindTurn{
			rewindTurn("t1", "<persona-context>live snapshot</persona-context>\nfirst ask", "first ask"),
			rewindTurn("t2", heartbeat),
			rewindTurn("t3", peerRelay),
			rewindTurn("t4", wakeNotice),
			rewindTurn("t5", superviseRound),
			rewindTurn("t6", "<persona-context>live snapshot</persona-context>\nsecond ask"),
		}
		source, _ := n.codexAssistantResumeSource(sid, nil)
		p, cx := newDynamicFakeCodex(t, n, sid, asstDir, source, func(method string, params map[string]any) (any, *nodekit.CodexError) {
			mu.Lock()
			defer mu.Unlock()
			switch method {
			case "initialize":
				return map[string]any{"codexHome": home}, nil
			case "thread/resume":
				return map[string]any{"thread": map[string]any{"id": rawID, "path": rollout}}, nil
			case "thread/read":
				return map[string]any{"thread": map[string]any{"id": rawID, "status": map[string]any{"type": "idle"}}}, nil
			case "thread/turns/list":
				return map[string]any{"data": turns}, nil
			case "thread/revert":
				beforeID, _ := params["beforeTurnId"].(string)
				for i, tr := range turns {
					if tr.ID == beforeID {
						turns = turns[:i]
						spec = spec[:i]
						break
					}
				}
				writeRollout(t, rollout, rawID, asstDir, spec)
				return map[string]any{"thread": map[string]any{"id": rawID, "path": rollout}}, nil
			}
			return map[string]any{}, nil
		})
		if err := n.openAssistantCodex(t.Context(), cx, sid, asstDir, true); err != nil {
			t.Fatal(err)
		}
		n.mu.Lock()
		n.processes.Register(sid, "", p)
		n.mu.Unlock()
		n.state.put(sid, sessionState{Cwd: asstDir, Launcher: "codex"})

		out, err := n.rewind(t.Context(), sid, rewindOpts{TargetItemID: "u-t1#0", Restore: RestoreConversation})
		if err != nil {
			t.Fatalf("rewindCodexAssistant(u-t1#0) after non-authored turns failed: %v", err)
		}
		if out["prompt"] != "first ask" || out["first_message"] != true {
			t.Fatalf("unexpected rewind result: %+v", out)
		}
	})
}

// TestFakeCodexRewindAppServer is a helper process invoked via PATH=bin/codex for TestCodexAssistantRewindResumesIdleWithPersistedExecution.
func TestFakeCodexRewindAppServer(t *testing.T) {
	thread := os.Getenv("PERSONA_FAKE_CODEX_REWIND_THREAD")
	if thread == "" {
		return
	}
	home := firstNonEmpty(os.Getenv("CODEX_HOME"), filepath.Join(os.Getenv("HOME"), ".codex"))
	rollout := os.Getenv("PERSONA_FAKE_CODEX_REWIND_PATH")
	resumeOut := os.Getenv("PERSONA_FAKE_CODEX_REWIND_RESUME")
	envOut := os.Getenv("PERSONA_FAKE_CODEX_REWIND_ENV")
	reverted := false
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || len(m.ID) == 0 || m.Method == "" {
			continue
		}
		var result any = map[string]any{}
		switch m.Method {
		case "initialize":
			result = map[string]any{"codexHome": home}
		case "thread/resume":
			if resumeOut != "" {
				_ = os.WriteFile(resumeOut, append([]byte(nil), sc.Bytes()...), 0o600)
			}
			if envOut != "" {
				_ = os.WriteFile(envOut, []byte(os.Getenv("OPENAI_API_KEY")), 0o600)
			}
			result = map[string]any{"thread": map[string]any{"id": thread, "path": rollout}}
		case "thread/read":
			result = map[string]any{"thread": map[string]any{"id": thread, "status": map[string]any{"type": "idle"}}}
		case "thread/turns/list":
			turns := []codexRewindTurn{rewindTurn("t1", "first ask")}
			if !reverted {
				turns = append(turns, rewindTurn("t2", "second ask"))
			}
			result = map[string]any{"data": turns}
		case "thread/revert":
			reverted = true
			if rollout != "" {
				if raw, err := os.ReadFile(rollout); err == nil {
					var kept []string
					for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
						if !strings.Contains(line, `"t2"`) {
							kept = append(kept, line)
						}
					}
					_ = os.WriteFile(rollout, []byte(strings.Join(kept, "\n")+"\n"), 0o600)
				}
			}
			result = map[string]any{"thread": map[string]any{"id": thread, "path": rollout}}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
		fmt.Println(string(b))
	}
	exitNodeTest(0)
}

func setupFakeCodexRewindBin(t *testing.T, thread, rollout, resumeOut, envOut string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the launcher is a POSIX shell script")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := shortTempDir(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexec " + shellQuote(exe) + " -test.run='^TestFakeCodexRewindAppServer$'\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(home, ".zshrc"), nil, 0o600)
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("PERSONA_FAKE_CODEX_REWIND_THREAD", thread)
	t.Setenv("PERSONA_FAKE_CODEX_REWIND_PATH", rollout)
	t.Setenv("PERSONA_FAKE_CODEX_REWIND_RESUME", resumeOut)
	t.Setenv("PERSONA_FAKE_CODEX_REWIND_ENV", envOut)
}

func TestCodexAssistantRewindResumesIdleWithPersistedExecution(t *testing.T) {
	t.Run("preserves_execution_and_pulls_withheld_managed_secrets", func(t *testing.T) {
		const rawID = "11111111-2222-4333-8444-555555555521"
		codexHome := sessionScopePathIn(t.TempDir(), nil)
		rollout := filepath.Join(codexHome, "sessions", "2026", "12", "09", "rollout-2026-12-09T00-00-00-"+rawID+".jsonl")
		traceDir := t.TempDir()
		resumeFile := filepath.Join(traceDir, "resume.json")
		envFile := filepath.Join(traceDir, "api_key.txt")
		setupFakeCodexRewindBin(t, rawID, rollout, resumeFile, envFile)

		n := codexTestNode(t)
		n.codices = newCodexRegistry()
		n.configureCodex(proto.CodexConfig{Homes: []string{codexHome}})
		asstDir := identity.AssistantDir(n.home)
		if err := os.MkdirAll(asstDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeAssistantCodexRollout(t, rollout, rawID, asstDir, [][2]string{{"t1", "first ask"}, {"t2", "second ask"}})

		entry := proto.ManagedLauncher{
			Name:     "codex-gw",
			Agent:    "codex",
			BaseURL:  "https://gw.example.com",
			APIKey:   "sk-rewind-pulled-secret",
			Delivery: proto.DeliveryOnDemand,
			Rev:      "r1",
		}
		h := &pullHub{answer: func(name string) (any, error) {
			pulled := entry
			pulled.Name = name
			return map[string]any{"launcher": pulled}, nil
		}}
		withPullHub(t, n, h)
		n.setCatalog([]proto.ManagedLauncher{entry.Public()})

		sid := n.registerCodex(codexHome, rawID, rollout)
		src := modelhttp.Source{Role: "main"}
		n.state.put(sid, sessionState{
			Cwd:                     asstDir,
			Launcher:                "codex-gw",
			ModelSource:             src,
			Model:                   "gpt-5.4",
			ModelEffort:             "ultra",
			ModelFingerprint:        "fp-codex-rewind",
			IsMain:                  true,
			MainCompactWindow:       200000,
			ConfigDir:               "profile-a",
			SupervisionInstructions: "Preserve rewind supervision policy.",
			SupervisionRole:         assistantwire.SupervisionRoleMain,
			Origin:                  "user",
			OriginKnown:             true,
			FollowsSetting:          true,
		})

		after := 0
		out, err := n.rewind(t.Context(), sid, rewindOpts{Prompt: "second ask", Occurrence: 1, PromptsAfter: &after, Restore: RestoreConversation})
		if err != nil {
			t.Fatalf("rewind idle Codex assistant failed: %v", err)
		}
		n.mu.Lock()
		p := n.processes.Session(sid)
		n.mu.Unlock()
		if p != nil {
			t.Cleanup(p.Stop)
		}
		if out["prompt"] != "second ask" {
			t.Fatalf("unexpected rewind result: %+v", out)
		}
		if h.count() != 1 {
			t.Fatalf("launchers.pull count = %d, want 1", h.count())
		}
		gotKey, err := os.ReadFile(envFile)
		if err != nil || string(gotKey) != "sk-rewind-pulled-secret" {
			t.Fatalf("child OPENAI_API_KEY = %q (%v), want sk-rewind-pulled-secret", string(gotKey), err)
		}
		rawResume, err := os.ReadFile(resumeFile)
		if err != nil {
			t.Fatalf("read thread/resume payload: %v", err)
		}
		var resumeMsg struct {
			Params struct {
				Model                 string `json:"model"`
				DeveloperInstructions string `json:"developerInstructions"`
			} `json:"params"`
		}
		if err := json.Unmarshal(rawResume, &resumeMsg); err != nil {
			t.Fatalf("unmarshal thread/resume: %v", err)
		}
		if resumeMsg.Params.Model != "gpt-5.4" {
			t.Fatalf("thread/resume model = %q, want gpt-5.4", resumeMsg.Params.Model)
		}
		if !strings.Contains(resumeMsg.Params.DeveloperInstructions, "Preserve rewind supervision policy.") {
			t.Fatalf("thread/resume developerInstructions missing supervision policy: %q", resumeMsg.Params.DeveloperInstructions)
		}
		if p == nil {
			t.Fatal("expected resumed process to be registered in the process directory")
		}
		if nowOf(p).Model.Model != "gpt-5.4" || nowOf(p).Model.Effort != "ultra" || !nowOf(p).Model.UseEffort || nowOf(p).Model.Fingerprint != "fp-codex-rewind" ||
			!nowOf(p).Model.IsMain || nowOf(p).Model.MainCompactWindow != 200000 || nowOf(p).Model.ConfigDir != "profile-a" ||
			nowOf(p).Model.SupervisionInstructions != "Preserve rewind supervision policy." ||
			nowOf(p).Model.SupervisionRole != assistantwire.SupervisionRoleMain ||
			nowOf(p).Model.Origin != "user" || !nowOf(p).Model.OriginKnown || !nowOf(p).Model.FollowsSetting || !nowOf(p).Model.PersistedModel ||
			nowOf(p).Model.Source != src {
			t.Fatalf("resumed p.model lost persisted execution: %+v", nowOf(p).Model)
		}
		if wantFP := n.executionFingerprint("codex-gw", nowOf(p).Model); nowOf(p).Fingerprint != wantFP {
			t.Fatalf("p.fingerprint = %q, want %q", nowOf(p).Fingerprint, wantFP)
		}
		if wantKey := n.processKey("codex-gw", nowOf(p).Model); p.StartedWith().ProcKey != wantKey {
			t.Fatalf("p.procKey = %q, want %q", p.StartedWith().ProcKey, wantKey)
		}
	})

	t.Run("sanitizes_malformed_legacy_model_and_effort", func(t *testing.T) {
		const rawID = "11111111-2222-4333-8444-555555555522"
		codexHome := sessionScopePathIn(t.TempDir(), nil)
		rollout := filepath.Join(codexHome, "sessions", "2026", "12", "09", "rollout-2026-12-09T00-00-00-"+rawID+".jsonl")
		traceDir := t.TempDir()
		setupFakeCodexRewindBin(t, rawID, rollout, filepath.Join(traceDir, "resume.json"), filepath.Join(traceDir, "api_key.txt"))

		n := codexTestNode(t)
		n.codices = newCodexRegistry()
		n.configureCodex(proto.CodexConfig{Homes: []string{codexHome}})
		asstDir := identity.AssistantDir(n.home)
		if err := os.MkdirAll(asstDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeAssistantCodexRollout(t, rollout, rawID, asstDir, [][2]string{{"t1", "first ask"}, {"t2", "second ask"}})

		sid := n.registerCodex(codexHome, rawID, rollout)
		n.state.put(sid, sessionState{
			Cwd:              asstDir,
			Launcher:         "codex",
			Model:            "not a valid model",
			ModelEffort:      "bogus-effort",
			ModelFingerprint: "fp-legacy-bad",
		})

		after := 0
		if _, err := n.rewind(t.Context(), sid, rewindOpts{Prompt: "second ask", Occurrence: 1, PromptsAfter: &after, Restore: RestoreConversation}); err != nil {
			t.Fatalf("rewind with malformed legacy model/effort should succeed after sanitization: %v", err)
		}
		n.mu.Lock()
		p := n.processes.Session(sid)
		n.mu.Unlock()
		if p != nil {
			t.Cleanup(p.Stop)
		}
		if p == nil || nowOf(p).Model.Model != "" || nowOf(p).Model.Effort != "" || nowOf(p).Model.PersistedModel {
			t.Fatalf("expected sanitized execution on resumed process, got %+v", p)
		}
	})
}
