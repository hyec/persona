package channelpace

import (
	"context"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/proto"
)

// AskFlowPort is what the text-ask fan-out needs from the root: the locked ask
// book, the channel's runs for the approval reply target, the binding
// generation fence and the terminal-occurrence guard, and the send effect.
// GenerationLocked and EndedForLocked assume the caller holds the book lock.
type AskFlowPort interface {
	AskBook
	Send(ctx context.Context, id, ref, text, kind, replyTo string) error
	Runs(id string) []channel.Run
	GenerationLocked(id string) uint64
	EndedForLocked(ix proto.Interaction) bool
}

// AskInChannel sends one interaction card as a text ask to id unless that
// occurrence is already known. A send failure means the channel is not there
// yet, so the ask is not remembered (the app still has the card). An
// answerable ask is appended only when the binding generation and the
// terminal-occurrence guard still hold under the book lock.
func AskInChannel(ctx context.Context, p AskFlowPort, id string, ix proto.Interaction) {
	p.Lock()
	p.LoadState(ctx)
	known := slices.ContainsFunc(p.Asks(), func(a *channel.Ask) bool {
		return a.Channel == id && SameAskOccurrence(a, ix)
	})
	generation := p.GenerationLocked(id)
	now := p.Now()
	p.Unlock()
	if known {
		return
	}
	a := channel.NewAsk(id, ix, now)
	text, answerable := channel.AskText(p.BotLang(ctx), ix, a)
	reply := channel.ApprovalReplyTo(p.Runs(id), ix.MachineID, ix.SessionID)
	if err := p.Send(ctx, id, "ask:"+ix.ID, text, channel.OutAsk, reply); err != nil {
		return // not asked there (nowhere to send to yet): the app has it
	}
	if !answerable {
		return
	}
	p.Lock()
	if !p.EndedForLocked(ix) && p.GenerationLocked(id) == generation &&
		!slices.ContainsFunc(p.Asks(), func(x *channel.Ask) bool {
			return x.Channel == id && SameAskOccurrence(x, ix)
		}) {
		// The card asks anew: what is left of the time before it was put away is past.
		p.SetAsks(append(slices.DeleteFunc(p.Asks(), func(x *channel.Ask) bool {
			return x.Channel == id && x.ID == ix.ID && !x.AwayAt.IsZero()
		}), a))
		_ = p.SaveStateLocked(ctx)
	}
	p.Unlock()
}

// awayAskFor is how long an ask waits for its put-away card (screencard reads such a terminal on for as long).
const awayAskFor = 24 * time.Hour

// InteractionAway keeps the channel asks naming ix while its card is put away: what was sent as text cannot be taken back,
// and the card may ask again.
func InteractionAway(ctx context.Context, b AskBook, ix proto.Interaction) {
	updateAsks(ctx, b, func(a *channel.Ask) bool {
		if !SameAskOccurrence(a, ix) {
			return false
		}
		a.AwayAt = b.Now()
		return true
	})
}

// InteractionBack has the asks of a card that went and is back as the same question (ix) wait for its answer again,
// without sending it a second time.
func InteractionBack(ctx context.Context, b AskBook, ix proto.Interaction) {
	updateAsks(ctx, b, func(a *channel.Ask) bool {
		if a.ID != ix.ID || a.AwayAt.IsZero() {
			return false
		}
		a.AwayAt, a.CreatedAt = time.Time{}, ix.CreatedAt
		return true
	})
}

func updateAsks(ctx context.Context, b AskBook, change func(*channel.Ask) bool) {
	b.Lock()
	defer b.Unlock()
	changed := false
	if b.StateLoaded() {
		for _, a := range b.Asks() {
			changed = change(a) || changed
		}
	}
	if changed {
		_ = b.SaveStateLocked(ctx)
	}
}

// InteractionEnded drops the channel asks naming ix and remembers each as a
// late-answer marker unless inChat (the owner wrote into the conversation, so
// their next words are not a late answer). The book is loaded only when the
// root has loaded its state; a process that never loaded asks has nothing to
// drop.
func InteractionEnded(ctx context.Context, b AskBook, ix proto.Interaction, inChat bool) {
	b.Lock()
	defer b.Unlock()
	if !b.StateLoaded() {
		return
	}
	n := len(b.Asks())
	b.SetAsks(slices.DeleteFunc(b.Asks(), func(a *channel.Ask) bool {
		if !SameAskOccurrence(a, ix) {
			return false
		}
		if !inChat {
			b.NoteEndedLocked(a)
		}
		return true
	}))
	if len(b.Asks()) != n {
		_ = b.SaveStateLocked(ctx)
	}
}
