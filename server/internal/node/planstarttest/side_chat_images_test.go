//go:build !windows

package planstarttest_test

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/runtimeextras"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
)

func dialSideMockRuntime(t *testing.T, sockDir string, hello map[string]any, onReq func(context.Context, string, json.RawMessage) (any, error)) *rpc.Peer {
	t.Helper()
	conn, err := net.DialTimeout("unix", filepath.Join(sockDir, "r.sock"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	peer := rpc.New("mock-side-rt", conn)
	peer.OnRequest = onReq
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() { _ = peer.Serve(ctx, conn) }()
	if err := peer.Call(ctx, "runtime.hello", hello, nil); err != nil {
		t.Fatal(err)
	}
	return peer
}

func pushSideRuntimeSessions(t *testing.T, h *visitorNodeHarness, peer *rpc.Peer, rows []proto.Session) {
	t.Helper()
	if err := peer.Notify("runtime.sessions", map[string]any{"sessions": rows}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		raw, err := h.call("sessions.list", map[string]any{"refresh": false})
		if err == nil {
			var listed struct {
				Sessions []proto.Session `json:"sessions"`
			}
			if json.Unmarshal(raw, &listed) == nil {
				for _, s := range listed.Sessions {
					if len(rows) > 0 && s.SessionID == rows[0].SessionID {
						return
					}
				}
			}
		}
		if time.Now().After(deadline) {
			break
		}
		<-tick.C
	}
	t.Fatalf("runtime session %q was not listed in time", rows[0].SessionID)
}

func TestSideChatForwardsFirstTurnImages(t *testing.T) {
	img := proto.Image{Mime: "image/png", Data: "iVBORw0KGgo="}

	t.Run("native fork forwards images through session.send (text+image and image-only)", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			text string
		}{
			{"text_and_image", "Explain this error"},
			{"image_only", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newVisitorNodeHarness(t, "", nil)
				if _, err := h.call("engine.use", map[string]any{"hosts": []string{"herdr", "paseo"}, "default": "herdr"}); err != nil {
					t.Fatal(err)
				}
				var gotSend struct {
					SessionID string        `json:"session_id"`
					Text      string        `json:"text"`
					Images    []proto.Image `json:"images"`
				}
				hello := map[string]any{
					"runtime": "paseo", "agent": "claude", "name": "Paseo", "version": "1.0.0", "protocol": 1,
					"launcher": "paseo-claude", "kind": "engine", "engine": proto.EnginePaseo,
					"launchers": []map[string]any{{"name": "paseo-claude", "agent": "claude"}},
					"caps":      map[string]bool{"start": true, "send": true, "fork": true},
				}
				peer := dialSideMockRuntime(t, h.sockDir, hello, func(_ context.Context, method string, raw json.RawMessage) (any, error) {
					switch method {
					case "session.fork":
						return map[string]any{"session_id": "paseo-fork-1"}, nil
					case "session.send":
						_ = json.Unmarshal(raw, &gotSend)
						return map[string]any{"ok": true}, nil
					default:
						return map[string]any{"ok": true}, nil
					}
				})
				pushSideRuntimeSessions(t, h, peer, []proto.Session{{
					SessionID: "paseo-parent",
					Agent:     "claude",
					Host:      proto.EnginePaseo,
					Status:    proto.StatusIdle,
					Cwd:       h.cwd,
					Title:     "Parent chat",
				}})

				raw, err := h.call("session.fork", map[string]any{
					"session_id":    "paseo-parent",
					"side":          true,
					"text":          tc.text,
					"lang":          "en",
					"client_msg_id": "msg-fork",
					"images":        []proto.Image{img},
				})
				if err != nil {
					t.Fatalf("session.fork side failed: %v", err)
				}
				var res struct {
					SessionID string `json:"session_id"`
					SendError string `json:"send_error"`
				}
				if err := json.Unmarshal(raw, &res); err != nil || res.SessionID != "paseo-fork-1" || res.SendError != "" {
					t.Fatalf("side result = %s (err=%v)", raw, err)
				}
				if gotSend.SessionID != "paseo-fork-1" || len(gotSend.Images) != 1 || gotSend.Images[0] != img {
					t.Fatalf("session.send params = %+v, want image %+v", gotSend, img)
				}
				if !strings.Contains(gotSend.Text, `<persona-context kind="context" title="Side chat">`) {
					t.Fatalf("session.send missing side-chat context block: %q", gotSend.Text)
				}
				if tc.text == "" {
					if !strings.HasSuffix(gotSend.Text, "</persona-context>") {
						t.Fatalf("image-only prompt should end cleanly after </persona-context>, got %q", gotSend.Text)
					}
				} else if !strings.HasSuffix(gotSend.Text, tc.text) {
					t.Fatalf("text+image prompt should end with %q, got %q", tc.text, gotSend.Text)
				}
			})
		}
	})

	t.Run("record-based fallback forwards images through session.start (text+image and image-only)", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			text string
		}{
			{"text_and_image", "Look at this screenshot"},
			{"image_only", "   "},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newVisitorNodeHarness(t, "", nil)
				if _, err := h.call("engine.use", map[string]any{"hosts": []string{"herdr", "paseo"}, "default": "herdr"}); err != nil {
					t.Fatal(err)
				}
				var gotStart struct {
					Prompt string        `json:"prompt"`
					Images []proto.Image `json:"images"`
				}
				hello := map[string]any{
					"runtime": "paseo", "agent": "claude", "name": "Paseo", "version": "1.0.0", "protocol": 1,
					"launcher": "paseo-claude", "kind": "engine", "engine": proto.EnginePaseo,
					"launchers": []map[string]any{{"name": "paseo-claude", "agent": "claude"}},
					"caps":      map[string]bool{"start": true, "send": true, "fork": false},
				}
				peer := dialSideMockRuntime(t, h.sockDir, hello, func(_ context.Context, method string, raw json.RawMessage) (any, error) {
					if method == "session.start" {
						_ = json.Unmarshal(raw, &gotStart)
						return map[string]any{"session": map[string]any{
							"session_id": "paseo-side-start-1",
							"agent":      "claude",
							"status":     "working",
							"cwd":        h.cwd,
						}}, nil
					}
					return map[string]any{"ok": true}, nil
				})
				pushSideRuntimeSessions(t, h, peer, []proto.Session{{
					SessionID: "paseo-running",
					Agent:     "claude",
					Host:      proto.EnginePaseo,
					Status:    proto.StatusWorking,
					Cwd:       h.cwd,
					Title:     "Parent chat",
				}})

				raw, err := h.call("session.fork", map[string]any{
					"session_id":    "paseo-running",
					"side":          true,
					"text":          tc.text,
					"lang":          "en",
					"client_msg_id": "msg-start",
					"images":        []proto.Image{img},
				})
				if err != nil {
					t.Fatalf("session.fork fallback failed: %v", err)
				}
				var res struct {
					SessionID string `json:"session_id"`
				}
				if err := json.Unmarshal(raw, &res); err != nil || res.SessionID != "paseo-side-start-1" {
					t.Fatalf("side result = %s (err=%v)", raw, err)
				}
				// Engine/terminal session.start persists images under uploads/ and injects <attached_images> into Prompt.
				if !strings.Contains(gotStart.Prompt, "<attached_images>") || !strings.Contains(gotStart.Prompt, "</attached_images>") {
					t.Fatalf("session.start prompt missing <attached_images> block: %q", gotStart.Prompt)
				}
				if !strings.Contains(gotStart.Prompt, `<persona-context kind="context" title="Side chat">`) {
					t.Fatalf("session.start prompt missing side-chat context block: %q", gotStart.Prompt)
				}
				if trimmed := strings.TrimSpace(tc.text); trimmed != "" && !strings.Contains(gotStart.Prompt, trimmed) {
					t.Fatalf("text+image start prompt missing %q: %q", trimmed, gotStart.Prompt)
				}
			})
		}
	})

	t.Run("record-based fallback forwards native images slice to Antigravity session.start", func(t *testing.T) {
		h := newVisitorNodeHarness(t, "", nil)
		const agyID = runtimeextras.AgyDesktopRuntimeID
		var gotStart struct {
			Prompt string        `json:"prompt"`
			Images []proto.Image `json:"images"`
		}
		hello := map[string]any{
			"runtime": agyID, "agent": agyID, "name": "Antigravity", "version": "1.0.0", "protocol": 1,
			"launcher":  agyID,
			"launchers": []map[string]any{{"name": agyID, "agent": agyID}},
			"caps":      map[string]bool{"start": true, "send": true, "fork": false},
		}
		peer := dialSideMockRuntime(t, h.sockDir, hello, func(_ context.Context, method string, raw json.RawMessage) (any, error) {
			if method == "session.start" {
				_ = json.Unmarshal(raw, &gotStart)
				return map[string]any{"session": map[string]any{
					"session_id": "agy-side-start-1",
					"agent":      agyID,
					"status":     "working",
					"cwd":        h.cwd,
				}}, nil
			}
			return map[string]any{"ok": true}, nil
		})
		pushSideRuntimeSessions(t, h, peer, []proto.Session{{
			SessionID: "agy-running",
			Agent:     agyID,
			Launcher:  agyID,
			Status:    proto.StatusWorking,
			Cwd:       h.cwd,
			Title:     "Parent agy",
		}})

		raw, err := h.call("session.fork", map[string]any{
			"session_id":    "agy-running",
			"side":          true,
			"text":          "",
			"lang":          "en",
			"client_msg_id": "msg-agy",
			"images":        []proto.Image{img},
		})
		if err != nil {
			t.Fatalf("session.fork agy fallback failed: %v", err)
		}
		var res struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(raw, &res); err != nil || res.SessionID != "agy-side-start-1" {
			t.Fatalf("side result = %s (err=%v)", raw, err)
		}
		if len(gotStart.Images) != 1 || gotStart.Images[0] != img {
			t.Fatalf("agy session.start images = %+v, want [%+v]", gotStart.Images, img)
		}
		if !strings.HasSuffix(gotStart.Prompt, "</persona-context>") {
			t.Fatalf("image-only agy start prompt should end after </persona-context>, got %q", gotStart.Prompt)
		}
	})
}
