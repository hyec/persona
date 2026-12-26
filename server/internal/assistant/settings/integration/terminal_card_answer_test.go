package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/ports"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

const (
	reviewHooks = "  Hooks need review\n  8 hooks are new or changed.\n\n› 1. Review hooks\n  2. Trust all and continue\n  3. Continue without trusting (hooks won't run)\n\n  enter confirm · esc skip\n"
	chooseModel = "  Pick a model\n\n› 1. gpt-6\n  2. gpt-6-mini\n\n  Press enter to confirm or esc to go back\n"
)

// waitingTerminal is a computer whose one Agent waits in a terminal.
type waitingTerminal struct {
	ports.Devices
	screen atomic.Pointer[string]
	keys   atomic.Int32
	reads  atomic.Int32
}

func (d *waitingTerminal) row() proto.Session {
	return proto.Session{MachineID: "server", SessionID: "codex-terminal", Agent: "codex", PaneID: "pane", Status: proto.StatusBlocked}
}
func (d *waitingTerminal) Sessions(string) ([]proto.Session, bool) {
	return []proto.Session{d.row()}, true
}
func (d *waitingTerminal) AppendSessions(dst []proto.Session, _ string) ([]proto.Session, bool) {
	return append(dst, d.row()), true
}
func (d *waitingTerminal) SessionsWhere(_ string, keep func(*proto.Session) bool) ([]proto.Session, bool) {
	if row := d.row(); keep(&row) {
		return []proto.Session{row}, true
	}
	return nil, true
}
func (d *waitingTerminal) Session(_, id string) (proto.Session, bool) {
	return d.row(), id == d.row().SessionID
}
func (d *waitingTerminal) ConnectedAt(string) time.Time { return time.Unix(1000, 0) }
func (d *waitingTerminal) CallNode(ctx context.Context, machine, method string, raw json.RawMessage) (json.RawMessage, error) {
	switch method {
	case "session.keys":
		d.keys.Add(1)
		return json.RawMessage(`{}`), nil
	case "session.screen":
		d.reads.Add(1)
		text := *d.screen.Load()
		return json.Marshal(map[string]string{"text": text, "dialog_rev": screen.ParseDialog(text).Rev})
	}
	return d.Devices.CallNode(ctx, machine, method, raw)
}

// The owner can leave a hook review to its computer from an app: no key is pressed, that review does not come back, and
// the next question does. Its choices stay the terminal's.
func TestAHookReviewIsLeftToTheComputerFromAnApp(t *testing.T) {
	d := &waitingTerminal{}
	show := func(text string) { d.screen.Store(&text) }
	show(reviewHooks)
	env := newStale410BusEnvOn(t, newStale410Store(t), func(base stale410Devices) ports.Devices {
		d.Devices = base
		return d
	})
	listed := func() { env.svc.NodeEvent("server", "sessions.changed", json.RawMessage(`{}`)) }
	next := func(question string) proto.Interaction {
		t.Helper()
		select {
		case card := <-env.cards:
			if card.Dialog == nil || card.Dialog.Question != question {
				t.Fatalf("the card is %+v, want %q", card.Dialog, question)
			}
			return card
		case <-time.After(20 * time.Second):
			t.Fatalf("no card for %q", question)
			return proto.Interaction{}
		}
	}
	listed()
	card := next("Hooks need review")
	if code, body := env.httpResolve(t, card.ID, "en", `{"option":"2"}`); code != http.StatusConflict || body["code"] != "terminal_only" {
		t.Fatalf("a choice: %d %v", code, body)
	}
	if code, body := env.httpResolve(t, card.ID, "en", `{"dismiss":true}`); code != http.StatusOK {
		t.Fatalf("left to the computer: %d %v", code, body)
	}
	before := d.reads.Load()
	listed()
	for deadline := time.Now().Add(20 * time.Second); d.reads.Load() == before; time.Sleep(20 * time.Millisecond) { // sleep-ok: poll interval of a deadline loop
		if time.Now().After(deadline) {
			t.Fatal("the same review is not read again")
		}
	}
	show(chooseModel)
	listed()
	next("Pick a model") // the review would have come first
	if n := d.keys.Load(); n != 0 {
		t.Fatalf("%d keys pressed", n)
	}
}

// Whoever answers a card that is put away, an app or the assistant, hears that its terminal cannot be read: nobody ended it.
func TestAnAnswerToAPutAwayCardIsToldWhy(t *testing.T) {
	st := newStale410Store(t)
	env := newStale410BusEnv(t, st)
	st.saveOutcome("scr_server_codex_rev", "cancelled", &proto.Resolution{Dismiss: true, Reason: proto.DismissedUnreadable})
	code, body := env.httpResolve(t, "scr_server_codex_rev", "en", `{"option":"2"}`)
	assertGone410Body(t, "from an app", code, body, "terminal_unreadable", proto.DismissedUnreadable,
		"Put away for now: this computer's terminal can't be read. It comes back if it is still being asked")
	args, err := json.Marshal(map[string]any{"machine": "server", "session_id": "codex-terminal", "interaction_id": "scr_server_codex_rev", "answers": map[string]string{"Pick a model": "2"}, "reason": "the faster one"})
	if err != nil {
		t.Fatal(err)
	}
	res := env.svc.Tool(t.Context(), assistant.ToolCall{Name: "interaction_answer", MachineID: "server", SessionID: "conv1", Arguments: args})
	if got := labResultText(res); !strings.Contains(got, "is put away for now") || strings.Contains(got, "cancelled") {
		t.Fatalf("the assistant hears %q", got)
	}
}
