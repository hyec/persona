package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/convtags/grouptest"
	"github.com/nwverse/persona/server/internal/assistant/mcpdedup"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/ports"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

const (
	hooksReview  = "  Hooks need review\n  8 hooks are new or changed.\n  Hooks can run outside the sandbox after you trust them.\n\n› 1. Review hooks\n  2. Trust all and continue\n  3. Continue without trusting (hooks won't run)\n\n  enter confirm · esc skip\n"
	pickModel    = "  Pick a model\n\n› 1. gpt-6\n  2. gpt-6-mini\n\n  Press enter to confirm or esc to go back\n"
	pickEffort   = "  Pick a reasoning level\n\n› 1. low\n  2. high\n\n  Press enter to confirm or esc to go back\n"
	scrolledList = "  14. gpt-6-nano\n  15. gpt-6-old\n\n  Press enter to confirm or esc to cancel\n"
	shellPrompt  = "Goodbye.\n\nuser@computer project % \n"
	noScreen     = "(cannot be read)"
)

// terminal is a computer with one Agent in a terminal: its row, which goes on saying "blocked" as a stopped terminal
// host leaves it, and what its screen shows; and what the owner gets of it (terminalOwner).
type terminal struct {
	ports.Devices
	mu     sync.Mutex
	row    proto.Session
	away   bool // the computer's connection is down
	screen string
	reads  int
	keys   int
	up     map[string]proto.Interaction
	pushes int
	ends   []string // why the cards went
	said   []string // to the chat that gets questions as text
	over   atomic.Bool
}

func (d *terminal) rows() []proto.Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	row := d.row
	if d.away {
		row.Status = proto.StatusUnknown
	}
	return []proto.Session{row}
}
func (d *terminal) Sessions(string) ([]proto.Session, bool) { return d.rows(), true }
func (d *terminal) AppendSessions(dst []proto.Session, _ string) ([]proto.Session, bool) {
	return append(dst, d.rows()...), true
}
func (d *terminal) SessionsWhere(_ string, keep func(*proto.Session) bool) ([]proto.Session, bool) {
	rows := d.rows()
	if !keep(&rows[0]) {
		return nil, true
	}
	return rows, true
}
func (d *terminal) Session(_, id string) (proto.Session, bool) {
	row := d.rows()[0]
	return row, row.SessionID == id
}
func (d *terminal) CallNode(ctx context.Context, machine, method string, raw json.RawMessage) (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch method {
	case "session.keys":
		d.keys++
	case "session.screen":
		d.reads++
		if d.screen == noScreen || d.away {
			return nil, errors.New("the terminal host does not answer")
		}
		var in struct {
			Lines int `json:"lines"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		rows := strings.SplitAfter(strings.TrimSuffix(d.screen, "\n"), "\n")
		out := map[string]string{"text": strings.Join(rows[max(0, len(rows)-in.Lines):], "")} // the last rows of a taller pane
		if dialog := screen.ParseDialog(d.screen); dialog != nil {
			out["dialog_rev"] = dialog.Rev
		}
		return json.Marshal(out)
	}
	return json.RawMessage(`{}`), nil
}

// terminalStore keeps chat messages, how the terminal's cards ended, and the receipts of tool calls that the manager looks
// through every hour.
type terminalStore struct {
	platformtest.ChannelStore
	*mcpdedup.MemStore
	cardHistory // nil: the rest of it answers as a database that fails
	d           *terminal
}

type cardHistory interface {
	InsertInteraction(context.Context, proto.Interaction) error
	FinishInteraction(context.Context, string, string, *proto.Resolution) error
	InteractionOutcome(context.Context, string) (string, *proto.Resolution, error)
	Interactions(context.Context, string, string, int) ([]db.InteractionRecord, error)
	AllowAlways(context.Context, string, string, []string) error
	AlwaysAllowed(context.Context, string, []string) (bool, error)
	MarkSeen(context.Context, string, string, time.Time) error
	SeenTimes(context.Context) (map[[2]string]time.Time, error)
}

func (st *terminalStore) FinishInteractionOccurrence(_ context.Context, ix proto.Interaction, _ string, r *proto.Resolution) (matched, terminal bool, err error) {
	if ix.Kind == proto.IxScreen {
		st.d.mu.Lock()
		st.d.ends = append(st.d.ends, r.Reason)
		st.d.mu.Unlock()
	}
	return true, false, nil
}

// terminalOwner is the hub of the terminal's manager: it keeps the cards that are up, counts the pushes and has one chat.
type terminalOwner struct {
	*grouptest.Node
	d *terminal
}

func (o terminalOwner) Tell(event string, payload any) error {
	d := o.d
	d.mu.Lock()
	defer d.mu.Unlock()
	switch event {
	case assistantwire.EventFleetInteraction:
		if ix := payload.(assistantwire.FleetInteraction).Interaction; ix.Kind == proto.IxScreen {
			d.up[ix.ID] = ix
		}
	case assistantwire.EventFleetResolved:
		delete(d.up, string(payload.(assistantwire.FleetResolved).ID))
	}
	return nil
}
func (o terminalOwner) NotifyRequest(_ context.Context, r assistantwire.NotifyRequest) (assistantwire.NotifyResult, error) {
	d := o.d
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.Notification.Kind == assistantwire.NotifyInput {
		d.pushes++
	}
	return assistantwire.NotifyResult{OK: true}, nil
}

func (o terminalOwner) AppCall(ctx context.Context, call assistantwire.AppCall) (json.RawMessage, error) {
	switch {
	case call.AppID != assistantwire.AppChannels:
	case call.Method == assistantwire.ChannelsList:
		return json.Marshal(map[string]any{"channels": []channel.View{{ID: "examplechat", Name: "Example Chat", Kind: channel.KindIM, Source: channel.SourcePlugin,
			Installed: true, State: channel.StateConnected, Capabilities: channel.Capabilities{Asks: channel.AsksText}}}})
	case call.Method == assistantwire.ChannelsSend:
		var in struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(call.Params, &in); err != nil {
			return nil, err
		}
		o.d.mu.Lock()
		o.d.said = append(o.d.said, in.Text)
		o.d.mu.Unlock()
	}
	return o.Node.AppCall(ctx, call)
}

// heard is what the chat was sent after the first n messages.
func (d *terminal) heard(n int) []string {
	synctest.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.said[n:])
}

func (d *terminal) show(screen string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.screen = screen
}

// cards are the questions of the cards up now, in one string.
func (d *terminal) cards() string {
	synctest.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, ix := range d.up {
		if ix.Dialog == nil {
			out = append(out, "(no question)")
		} else {
			out = append(out, ix.Dialog.Question)
		}
	}
	return strings.Join(out, ", ")
}

func (d *terminal) count(n *int) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return *n
}

func (d *terminal) ended() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.ends, ", ")
}

const (
	hooksQuestion  = "Hooks need review"
	modelQuestion  = "Pick a model"
	effortQuestion = "Pick a reasoning level"
)

// onTerminal runs the assistant on the bubble's clock over one waiting terminal that shows screen.
func onTerminal(t *testing.T, agent, screen string, test func(t *testing.T, d *terminal, svc *assistant.Service)) {
	t.Helper()
	// The manager reads reference prices as it runs, and a name lookup crashes a bubble: a closed port refuses it at once.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")
	synctest.Test(t, func(t *testing.T) {
		node := grouptest.Inventory("computer")
		d := &terminal{Devices: node.Fleet(), screen: screen, up: map[string]proto.Interaction{},
			row: proto.Session{MachineID: "computer", SessionID: "session", Agent: agent, PaneID: "pane", Status: proto.StatusBlocked}}
		st := &terminalStore{MemStore: mcpdedup.NewMemStore(nil, 0), d: d}
		if err := st.PutSetting(t.Context(), "channels", map[string]any{"examplechat": map[string]any{"features": map[string]bool{channel.FeatureAsks: true, channel.FeatureAllAsks: true}}}); err != nil {
			t.Fatal(err)
		}
		svc := assistant.New(assistant.Options{ID: "assistant", Hub: terminalOwner{node, d}, Devices: d, Modules: []modapi.Module{}, Logf: t.Logf,
			Store: func() assistant.Store {
				d.leaveQueue()
				return st
			}})
		ctx, stop := context.WithCancel(context.Background()) // not the test's, which ends before the cleanup
		ended := make(chan struct{})
		go func() { defer close(ended); svc.Run(ctx) }()
		t.Cleanup(func() { // nothing pending, then nothing running: a bubble's goroutines must all end with it
			d.mu.Lock()
			d.row.PaneID, d.away = "", false
			d.mu.Unlock()
			d.status(svc, proto.StatusOffline)
			after(time.Minute)
			stop()
			<-ended
			synctest.Wait()
			d.over.Store(true)
			svc.NodeEvent("computer", "sessions.changed", json.RawMessage(`{}`))
			synctest.Wait()
		})
		synctest.Wait()
		svc.FleetUp(ctx)
		svc.NodeEvent("computer", "sessions.changed", json.RawMessage(`{}`))
		after(10 * time.Second)
		test(t, d, svc)
	})
}

// leaveQueue ends the manager's queue of session lists from within, once the test is over: the queue lives as long as
// the manager, which has no other end.
func (d *terminal) leaveQueue() {
	if d.over.Load() && bytes.Contains(debug.Stack(), []byte("created by github.com/nwverse/persona/server/internal/assistant.(*Service).inOrder")) {
		runtime.Goexit()
	}
}

// events are what happens to the computer in a step, beside what its screen shows.
var events = map[string]func(d *terminal, svc *assistant.Service){
	"one odd list": func(d *terminal, svc *assistant.Service) {
		d.status(svc, proto.StatusWorking)
		after(5 * time.Second)
		d.status(svc, proto.StatusBlocked)
	},
	"it works": func(d *terminal, svc *assistant.Service) { d.status(svc, proto.StatusWorking) },
	"it waits": func(d *terminal, svc *assistant.Service) { d.status(svc, proto.StatusBlocked) },
	"it goes away": func(d *terminal, svc *assistant.Service) {
		d.connected(false)
		svc.NodeDetached("computer")
	},
	"it is back": func(d *terminal, svc *assistant.Service) {
		d.connected(true)
		svc.NodeEvent("computer", "sessions.changed", json.RawMessage(`{}`))
	},
}

func (d *terminal) connected(up bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.away = !up
}

func (d *terminal) status(svc *assistant.Service, status string) {
	d.mu.Lock()
	d.row.Status = status
	d.row.Rev++
	d.mu.Unlock()
	svc.NodeEvent("computer", "sessions.changed", json.RawMessage(`{}`))
}

func after(d time.Duration) {
	time.Sleep(d) // sleep-ok: the bubble's clock
	synctest.Wait()
}

// The row goes on saying that the terminal waits; the card goes by what the terminal shows.
func TestScreenCardFollowsItsTerminal(t *testing.T) {
	recorded := func(name string) string {
		raw, err := os.ReadFile("../../../screen/testdata/codex-" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	transcript, inputBox := recorded("0.153.4-transcript-pending-approval-120"), recorded("0.163.0-empty-120")
	heading, rest, _ := strings.Cut(transcript, "\n")
	tallTranscript := heading + strings.Repeat("\n", 20) + rest
	type step struct {
		show string        // the screen from now on, or one of events
		wait time.Duration // then
		want string        // the questions of the cards up
	}
	for _, c := range []struct {
		name, agent, first string
		steps              []step
		pushes             int
		ends               string // why its cards went
	}{
		{"the terminal cannot be read any more", "codex", pickModel, []step{{noScreen, 90 * time.Second, modelQuestion}, {noScreen, 90 * time.Second, ""}, {noScreen, 5 * time.Minute, ""}}, 1, "unreadable"},
		{"and then it can, and still asks", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {pickModel, time.Minute, modelQuestion}, {pickModel, 5 * time.Minute, modelQuestion}}, 1, "unreadable"},
		{"it was only busy", "codex", pickModel, []step{{noScreen, 100 * time.Second, modelQuestion}, {pickModel, 5 * time.Minute, modelQuestion}}, 1, ""},
		{"back on another question", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {pickEffort, time.Minute, effortQuestion}}, 2, "unreadable"},
		{"a blank screen is no answer", "codex", pickModel, []step{{"\n\n", 90 * time.Second, modelQuestion}, {pickModel, 5 * time.Minute, modelQuestion}}, 1, ""},
		{"the question is gone", "codex", pickModel, []step{{shellPrompt, 20 * time.Second, modelQuestion}, {shellPrompt, time.Minute, ""}, {shellPrompt, 5 * time.Minute, ""}}, 1, "cleared"},
		{"and one comes that cannot be read whole", "codex", pickModel, []step{{shellPrompt, 5 * time.Minute, ""}, {scrolledList, 2 * time.Minute, "(no question)"}}, 2, "cleared"},
		{"it cannot be read, and then only in part", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {scrolledList, 2 * time.Minute, "(no question)"}}, 1, "unreadable"},
		{"and a new one comes", "codex", pickModel, []step{{shellPrompt, 5 * time.Minute, ""}, {pickEffort, time.Minute, effortQuestion}}, 2, "cleared"},
		{"and the same one comes again", "codex", pickModel, []step{{shellPrompt, 5 * time.Minute, ""}, {pickModel, time.Minute, modelQuestion}}, 2, "cleared"},
		{"the screen was caught half drawn", "codex", pickModel, []step{{"  Pick a model\n\n", 5 * time.Minute, modelQuestion}}, 1, ""},
		{"the owner looks at the transcript", "codex", pickModel, []step{{transcript, 5 * time.Minute, modelQuestion}, {pickModel, 5 * time.Minute, modelQuestion}}, 1, ""},
		{"the owner looks at the transcript in a tall pane", "codex", pickModel, []step{{tallTranscript, 5 * time.Minute, modelQuestion}, {pickModel, 5 * time.Minute, modelQuestion}}, 1, ""},
		{"answered at the computer: Codex takes input again", "codex", pickModel, []step{{inputBox, time.Minute, ""}, {inputBox, 5 * time.Minute, ""}}, 1, "cleared"},
		{"it cannot be read, and then the question is gone", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {shellPrompt, 5 * time.Minute, ""}, {transcript, 5 * time.Minute, ""}, {pickEffort, time.Minute, effortQuestion}}, 2, "unreadable"},
		{"and then it was gone, and the same one comes again", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {shellPrompt, 5 * time.Minute, ""}, {pickModel, time.Minute, modelQuestion}}, 2, "unreadable"},
		{"it cannot be read, Codex takes input, and asks the same again", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {inputBox, time.Minute, ""}, {pickModel, time.Second, ""}, {"it waits", time.Minute, modelQuestion}}, 2, "unreadable"},
		{"another question in between, and the first one again", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {pickEffort, time.Minute, effortQuestion}, {pickModel, time.Minute, modelQuestion}}, 3, "unreadable, cleared"},
		{"one odd list while it cannot be read", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {"one odd list", 5 * time.Minute, ""}, {pickModel, time.Minute, modelQuestion}}, 1, "unreadable"},
		{"the computer goes away meanwhile", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {"it goes away", 5 * time.Minute, ""}, {pickModel, time.Minute, ""}, {"it is back", time.Minute, modelQuestion}}, 1, "unreadable"},
		{"it was answered there meanwhile, and asks the same again", "codex", pickModel, []step{{noScreen, 5 * time.Minute, ""}, {"it works", time.Minute, ""}, {pickModel, time.Second, ""}, {"it waits", time.Minute, modelQuestion}}, 2, "unreadable"},
		{"hook review: cannot be read", "codex", hooksReview, []step{{noScreen, 3 * time.Minute, ""}, {hooksReview, time.Minute, hooksQuestion}}, 0, "unreadable"},
		{"hook review: gone", "codex", hooksReview, []step{{shellPrompt, 2 * time.Minute, ""}}, 0, "cleared"},
		{"Claude: cannot be read", "claude", pickModel, []step{{noScreen, 3 * time.Minute, ""}, {pickModel, time.Minute, modelQuestion}}, 1, "unreadable"},
		{"Claude: a screen without a known dialog says nothing", "claude", pickModel, []step{{shellPrompt, 5 * time.Minute, modelQuestion}}, 1, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			onTerminal(t, c.agent, c.first, func(t *testing.T, d *terminal, svc *assistant.Service) {
				if d.cards() == "" {
					t.Fatal("no card to begin with")
				}
				for i, s := range c.steps {
					if happens, ok := events[s.show]; ok {
						happens(d, svc)
					} else {
						d.show(s.show)
					}
					after(s.wait)
					if got := d.cards(); got != s.want {
						t.Fatalf("step %d: cards %q, want %q", i+1, got, s.want)
					}
				}
				if pushes, ends := d.count(&d.pushes), d.ended(); pushes != c.pushes || ends != c.ends {
					t.Fatalf("%d pushes and cards that went as %q, want %d and %q", pushes, ends, c.pushes, c.ends)
				}
			})
		})
	}
}

// chatReply answers in the chat and is what it hears back.
func chatReply(t *testing.T, d *terminal, svc *assistant.Service, id, text string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"id": id, "text": text})
	if err != nil {
		t.Fatal(err)
	}
	before := len(d.heard(0))
	if err := svc.ChannelReceive(t.Context(), assistantwire.ChannelReceive{Channel: "examplechat", Message: raw, Action: "action"}); err != nil {
		t.Fatal(err)
	}
	after(5 * time.Second)
	return strings.Join(d.heard(before), "\n")
}

// A chat that got the question as text hears that it is put away, not that somebody handled it; it is not asked twice, and
// its reply answers the question once that is back. A question that is back and then answered elsewhere was handled.
func TestTextChatAnswersAQuestionThatCameBack(t *testing.T) {
	inputBox, err := os.ReadFile("../../../screen/testdata/codex-0.163.0-empty-120.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, elsewhere := range []bool{false, true} {
		t.Run(map[bool]string{false: "in the chat", true: "at the computer"}[elsewhere], func(t *testing.T) {
			onTerminal(t, "codex", pickModel, func(t *testing.T, d *terminal, svc *assistant.Service) {
				if got := d.heard(0); len(got) != 1 || !strings.Contains(got[0], modelQuestion) {
					t.Fatalf("asked in the chat: %q", got)
				}
				d.show(noScreen)
				after(5 * time.Minute)
				if got := chatReply(t, d, svc, "m1", "2"); !strings.Contains(got, "can't be read") || d.count(&d.keys) != 0 {
					t.Fatalf("a reply meanwhile got %q; %d keys pressed", got, d.count(&d.keys))
				}
				d.show(pickModel)
				after(time.Minute)
				if got := d.heard(2); d.cards() != modelQuestion || len(got) != 0 {
					t.Fatalf("back: cards %q, and the chat was sent %q", d.cards(), got)
				}
				keys, says := 1, ""
				if elsewhere {
					d.show(string(inputBox))
					after(time.Minute)
					keys, says = 0, "already handled elsewhere"
				}
				if got := chatReply(t, d, svc, "m2", "2"); d.count(&d.keys) != keys || d.cards() != "" || !strings.Contains(got, says) {
					t.Fatalf("a reply once it is back got %q; %d keys pressed, cards %q", got, d.count(&d.keys), d.cards())
				}
			})
		})
	}
}

// One read that shows something else between two that show the dialog never takes the card down.
func TestOneOddReadKeepsTheScreenCard(t *testing.T) {
	onTerminal(t, "codex", pickModel, func(t *testing.T, d *terminal, _ *assistant.Service) {
		for range 20 {
			d.show(shellPrompt)
			after(30 * time.Second)
			d.show(pickModel)
			after(30 * time.Second)
		}
		if got, ends := d.cards(), d.ended(); got != modelQuestion || ends != "" {
			t.Fatalf("cards %q after some went as %q", got, ends)
		}
	})
}

// The extra reads are for terminals with a card alone, one a sweep.
func TestOnlyATerminalWithACardIsReadAgain(t *testing.T) {
	inputBox, err := os.ReadFile("../../../screen/testdata/codex-0.163.0-empty-120.txt")
	if err != nil {
		t.Fatal(err)
	}
	onTerminal(t, "codex", pickModel, func(t *testing.T, d *terminal, _ *assistant.Service) {
		before := d.count(&d.reads)
		after(10 * time.Minute)
		if n := d.count(&d.reads) - before; n < 19 || n > 21 {
			t.Fatalf("%d reads in 10 minutes with a card up, want one every 30 s", n)
		}
		d.show(string(inputBox)) // its row still says that it waits
		after(time.Minute)
		if got := d.cards(); got != "" {
			t.Fatalf("still up: %q", got)
		}
		before = d.count(&d.reads)
		after(10 * time.Minute)
		if n := d.count(&d.reads) - before; n != 0 {
			t.Fatalf("%d reads in 10 minutes of a terminal without a card", n)
		}
	})
}
