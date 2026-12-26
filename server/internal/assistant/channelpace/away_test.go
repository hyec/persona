package channelpace_test

import (
	"context"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/channelpace"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/screen"
)

// askChat is one text channel with the hub's queue behind it.
type askChat struct {
	sync.Mutex
	now      time.Time
	asks     []*channel.Ask
	ended    *channel.Ask
	endedAt  time.Time
	pending  map[string]time.Time // the cards up, by when they were made
	away     map[string]bool      // the cards put away
	sent     int
	answered []string
	// meanwhile happens while an answer is on its way.
	meanwhile func()
	looked    func() // happens once the cards up have been read
}

func (c *askChat) LoadState(context.Context)               {}
func (c *askChat) StateLoaded() bool                       { return true }
func (c *askChat) Asks() []*channel.Ask                    { return c.asks }
func (c *askChat) SetAsks(asks []*channel.Ask)             { c.asks = asks }
func (c *askChat) NoteEndedLocked(a *channel.Ask)          { c.ended, c.endedAt = a, c.now }
func (c *askChat) SaveStateLocked(context.Context) error   { return nil }
func (c *askChat) BindingCurrent(channelpace.Binding) bool { return true }
func (c *askChat) DeleteLastEnded(string)                  { c.ended = nil }
func (c *askChat) Now() time.Time                          { return c.now }
func (c *askChat) PutAwayIDs() map[string]bool             { return maps.Clone(c.away) }
func (c *askChat) BotLang(context.Context) i18n.Lang       { return i18n.En }
func (c *askChat) Runs(string) []channel.Run               { return nil }
func (c *askChat) GenerationLocked(string) uint64          { return 1 }
func (c *askChat) EndedForLocked(proto.Interaction) bool   { return false }
func (c *askChat) PendingIDs(context.Context) map[string]time.Time {
	up := maps.Clone(c.pending)
	if c.looked != nil {
		c.looked()
		c.looked = nil
	}
	return up
}
func (c *askChat) LastEnded(string) (*channel.Ask, time.Time, bool) {
	return c.ended, c.endedAt, c.ended != nil
}
func (c *askChat) Send(context.Context, string, string, string, string, string) error {
	c.sent++
	return nil
}
func (c *askChat) ResolveAt(_ context.Context, _, id string, r proto.Resolution, _ string, expected *time.Time) (assistantwire.InteractionResolveReceipt, error) {
	if c.meanwhile != nil {
		c.meanwhile()
		c.meanwhile = nil
	}
	if at, up := c.pending[id]; !up || expected == nil || !at.Equal(*expected) {
		if c.away[id] {
			return assistantwire.InteractionResolveReceipt{Status: "cancelled", Reason: assistantwire.InteractionResolveReasonUnreadable}, nil
		}
		return assistantwire.InteractionResolveReceipt{Status: "pending"}, nil
	}
	delete(c.pending, id)
	c.answered = append(c.answered, id+" "+r.Option)
	return assistantwire.InteractionResolveReceipt{OK: true}, nil
}

// A terminal's question sent to a chat as text, while its card is put away and after: nobody is told that it was
// handled, it is not sent twice, its answer reaches no other question, and it takes that answer once the card is back.
func TestTextAskWhileItsCardIsPutAway(t *testing.T) {
	const ordinary, elsewhere = "(an ordinary message)", "This was already handled elsewhere."
	unreadable, notOpen := i18n.T(i18n.En, "assistant-answered.ended_unreadable"), i18n.T(i18n.En, "assistant-codex_delivery.gone")
	if unreadable == "" || unreadable == elsewhere || notOpen == "" || notOpen == elsewhere {
		t.Fatal("no words of their own")
	}
	for _, c := range []struct {
		name  string
		steps []string // what happens to the card; a duration passes; anything else is a reply, followed by what it gets
		sent  int
		asks  int
	}{
		{"a reply meanwhile", []string{"away", "2", unreadable, "2", unreadable}, 1, 1},
		{"other words meanwhile", []string{"away", "how is the build?", ordinary}, 1, 1},
		{"a reply hours after", []string{"away", "11h", "2", unreadable}, 1, 1},
		{"a reply after its card is given up", []string{"away", "25h", "2", ordinary, "2", ordinary}, 1, 0},
		{"a reply once it is back", []string{"away", "3h", "back", "2", "answered"}, 1, 0},
		{"a reply in the moment it comes back", []string{"away", "up", "2", "answered", "noted"}, 1, 0},
		{"a reply in the moment it goes", []string{"goes", "2", unreadable, "2", unreadable, "back", "2", "answered"}, 1, 0},
		{"a reply before the chat is told", []string{"untold", "2", unreadable, "told", "back", "2", "answered"}, 1, 0},
		{"it goes as the reply looks", []string{"looks: goes", "2", unreadable, "back", "2", "answered"}, 1, 0},
		{"it comes back as the reply looks", []string{"away", "looks: up", "2", unreadable, "noted", "2", "answered"}, 1, 0},
		{"a reply before its end is kept", []string{"goes unsaid", "2", notOpen, "away", "back", "2", "answered"}, 1, 0},
		{"a reply before its real end is kept", []string{"goes unsaid", "2", notOpen, "end", "2", elsewhere}, 1, 0},
		{"away twice", []string{"away", "1h", "back", "1m", "away", "2", unreadable, "back", "2", "answered"}, 1, 0},
		{"the terminal went on", []string{"away", "1h", "over", "2", notOpen, "2", ordinary}, 1, 0},
		{"asked anew", []string{"away", "1h", "over", "anew", "2", "answered"}, 2, 0},
		{"the hub is back", []string{"away", "hub", "2", unreadable, "back", "hub", "2", "answered"}, 1, 0},
		{"it ended", []string{"end", "2", elsewhere}, 1, 0},
		{"it ended, and the hub is back", []string{"end unsaid", "hub", "2", elsewhere}, 1, 0},
		{"it ended once it was back", []string{"away", "back", "end", "2", elsewhere}, 1, 0},
		{"another question waits", []string{"earlier", "away", "2", unreadable, "back", "2", "answered", "1", "answered the other"}, 2, 0},
		{"another question came after it", []string{"away", "later", "1", "answered the other", "2", unreadable}, 2, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			chat := &askChat{now: time.Unix(1000, 0), pending: map[string]time.Time{}, away: map[string]bool{}}
			dialog := &screen.Dialog{Rev: "rev", Question: "Pick a model", Options: []screen.Option{{Key: "1", Label: "gpt-6"}, {Key: "2", Label: "gpt-6-mini"}}}
			ix := proto.Interaction{ID: "scr_m_s_rev", MachineID: "m", SessionID: "s", Kind: proto.IxScreen, Dialog: dialog}
			other := proto.Interaction{ID: "scr_m_t_rev", MachineID: "m", SessionID: "t", Kind: proto.IxScreen, Dialog: dialog}
			ask := func(ix *proto.Interaction) {
				ix.CreatedAt = chat.now
				chat.pending[ix.ID] = ix.CreatedAt
				delete(chat.away, ix.ID)
			}
			end := func(ix proto.Interaction) { channelpace.InteractionEnded(ctx, chat, ix, false) }
			away := func() {
				delete(chat.pending, ix.ID)
				chat.away[ix.ID] = true
			}
			if c.steps[0] == "earlier" {
				ask(&other)
				channelpace.AskInChannel(ctx, chat, "chat", other)
			}
			ask(&ix)
			channelpace.AskInChannel(ctx, chat, "chat", ix)
			for i := 0; i < len(c.steps); i++ {
				chat.now = chat.now.Add(time.Second)
				step := c.steps[i]
				if d, err := time.ParseDuration(step); err == nil {
					chat.now = chat.now.Add(d)
					continue
				}
				switch step {
				case "earlier":
				case "later":
					ask(&other)
					channelpace.AskInChannel(ctx, chat, "chat", other)
				case "away":
					away()
					channelpace.InteractionAway(ctx, chat, ix)
				case "untold":
					away()
				case "told":
					channelpace.InteractionAway(ctx, chat, ix)
				case "looks: goes": // just after the next reply looked at what is up
					chat.looked = func() {
						away()
						channelpace.InteractionAway(ctx, chat, ix)
					}
				case "looks: up":
					chat.looked = func() { ask(&ix) }
				case "goes": // while the next reply is on its way
					chat.meanwhile = func() {
						away()
						channelpace.InteractionAway(ctx, chat, ix)
					}
				case "goes unsaid": // and neither the history nor the chat knows of it yet
					chat.meanwhile = func() { delete(chat.pending, ix.ID) }
				case "up":
					ask(&ix)
				case "noted":
					channelpace.InteractionBack(ctx, chat, ix)
				case "back":
					ask(&ix)
					channelpace.InteractionBack(ctx, chat, ix)
				case "over":
					delete(chat.away, ix.ID)
				case "anew":
					ask(&ix)
					channelpace.AskInChannel(ctx, chat, "chat", ix)
				case "end", "end unsaid":
					if delete(chat.pending, ix.ID); step == "end" {
						end(ix)
					}
				case "hub":
					var up []proto.Interaction
					for id, at := range chat.pending {
						up = append(up, proto.Interaction{ID: id, CreatedAt: at})
					}
					gone := channelpace.ReconcileCatchUp(false, up, chat.asks, map[string]bool{}, map[string]time.Time{}, map[string]time.Time{}).Gone()
					channelpace.CatchUpDispatch(ctx, nil, gone, nil, nil, end)
				default:
					var heard []string
					before := len(chat.answered)
					handled, err := channelpace.AnswerAsk(ctx, chat, channelpace.NewBinding("chat", "", 0, 0, 0), channel.Message{Text: step}, step, "", func(text string) { heard = append(heard, text) }, nil)
					got := ordinary
					if len(heard) > 0 {
						got = heard[0]
					}
					if len(chat.answered) > before {
						got = map[string]string{ix.ID + " " + step: "answered", other.ID + " " + step: "answered the other"}[chat.answered[before]]
					}
					if i++; err != nil || got != c.steps[i] || handled != (got != ordinary) {
						t.Fatalf("step %d, reply %q: %q (handled %v, %v), want %q", i, step, heard, handled, err, c.steps[i])
					}
					if more := len(heard) == 2; len(heard) > 2 || more != (got == "answered" && chat.pending[other.ID] != time.Time{}) {
						t.Fatalf("step %d, reply %q: heard %q", i, step, heard)
					}
				}
			}
			if chat.sent != c.sent || len(chat.asks) != c.asks {
				t.Fatalf("sent %d times, %d still asked; want %d and %d", chat.sent, len(chat.asks), c.sent, c.asks)
			}
		})
	}
}

// What a channel's status counts as waiting is what can be answered.
func TestAwayAskIsNotCountedAsWaiting(t *testing.T) {
	asks := []*channel.Ask{{Channel: "chat"}, {Channel: "chat", AwayAt: time.Unix(1000, 0)}, {Channel: "other"}}
	if got := channelpace.WaitingFor(nil, asks, "chat").Asks; got != 1 {
		t.Fatalf("%d asks wait, want 1", got)
	}
}
