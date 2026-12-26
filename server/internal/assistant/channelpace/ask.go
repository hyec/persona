package channelpace

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/fleetview"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// ErrAdmissionChanged reports that the channel binding generation moved while a reply was being handled. The root maps
// it back to its own sentinel so the delivery loop's errors.Is classification is unchanged.
var ErrAdmissionChanged = errors.New("the channel admission changed")

// Retry asks the root delivery loop to retry the admission after a transient read failure.
type Retry struct{ err error }

// NewRetry wraps a transient cause for the root delivery retry classification.
func NewRetry(err error) *Retry { return &Retry{err: err} }

func (e *Retry) Error() string { return e.err.Error() }
func (e *Retry) Unwrap() error { return e.err }

// Cause returns the transient error the root wraps in its delivery retry type.
func (e *Retry) Cause() error { return e.err }

// EndedAskFor is how long a reply to a text ask that ended elsewhere is still read as a late answer to it.
const EndedAskFor = 10 * time.Minute

// AskBook is the locked channel ask state plus the hub and reply effects AnswerAsk needs. Lock/Unlock bracket the
// sections that touch the book; the other methods named Locked assume the caller holds the lock. Hub calls are never
// made between Lock and Unlock.
type AskBook interface {
	Lock()
	Unlock()
	LoadState(ctx context.Context)
	// StateLoaded reports whether the root has loaded its persisted channel
	// state. Callers that mutate the book hold Lock.
	StateLoaded() bool
	Asks() []*channel.Ask
	SetAsks([]*channel.Ask)
	NoteEndedLocked(*channel.Ask)
	SaveStateLocked(ctx context.Context) error
	BindingCurrent(Binding) bool
	LastEnded(id string) (ask *channel.Ask, at time.Time, ok bool)
	DeleteLastEnded(id string)
	Now() time.Time
	PendingIDs(ctx context.Context) map[string]time.Time
	ResolveAt(ctx context.Context, ch, askID string, r proto.Resolution, action string, expected *time.Time) (assistantwire.InteractionResolveReceipt, error)
	BotLang(ctx context.Context) i18n.Lang
	// PutAwayIDs are the cards put away while their terminals cannot be read, a map of the caller's own. Not called under Lock.
	PutAwayIDs() map[string]bool
}

// notOpen says that nothing took an answer, without a word on who ended the question.
const notOpen = "assistant-codex_delivery.gone"

// AnswerAsk takes the owner's message as the answer to the latest thing asked in the channel; false when nothing waits
// (or what waited was answered elsewhere), so the message is then ordinary. singleUseCheckpoint is nil when there is
// no delivery in flight; reply delivers the localized text to the caller's note sink or delivery notice.
func AnswerAsk(ctx context.Context, b AskBook, binding Binding, m channel.Message, text, action string, reply func(string), singleUseCheckpoint func() error) (bool, error) {
	if text == "" {
		return false, nil
	}
	id := binding.Channel()
	b.Lock()
	b.LoadState(ctx)
	waits := slices.ContainsFunc(b.Asks(), func(a *channel.Ask) bool { return a.Channel == id })
	b.Unlock()
	if !waits {
		return AnsweredElsewhere(ctx, b, id, m, text, reply), nil
	}
	putAway := b.PutAwayIDs()
	pending := b.PendingIDs(ctx)       // before the book lock: a hub call is never made under it
	maps.Copy(putAway, b.PutAwayIDs()) // a card can go or come back in between
	l := b.BotLang(ctx)
	if pending == nil {
		if singleUseCheckpoint != nil {
			return true, NewRetry(errors.New("the pending channel questions could not be read"))
		}
		return false, nil
	}
	b.Lock()
	if !b.BindingCurrent(binding) {
		b.Unlock()
		return true, ErrAdmissionChanged
	}
	n, changed := len(b.Asks()), false
	asks := slices.DeleteFunc(b.Asks(), func(a *channel.Ask) bool {
		at, ok := pending[a.ID]
		if !ok && putAway[a.ID] && a.AwayAt.IsZero() { // InteractionAway has not said so yet
			a.AwayAt, changed = b.Now(), true
		}
		if !a.AwayAt.IsZero() {
			if ok && at.After(a.CreatedAt) { // its card is back, though InteractionBack has not said so yet
				a.AwayAt, a.CreatedAt, changed = time.Time{}, at, true
			}
			return !ok && b.Now().Sub(a.AwayAt) >= awayAskFor
		}
		if ok && (a.CreatedAt.IsZero() || a.CreatedAt.Equal(at)) {
			return false // a timestamp-less persisted ask retains its legacy ID-only cleanup
		}
		b.NoteEndedLocked(a) // its interaction.ended was missed, or this ID now names a different occurrence
		return true
	})
	b.SetAsks(asks)
	var a *channel.Ask
	for _, x := range b.Asks() {
		away := !x.AwayAt.IsZero()
		if x.Channel == id && (!x.Later && !away || channel.ReadsAsAnswer(x, text)) && !(away && len(m.Images)+len(m.Files) > 0) {
			a = x // the latest one asked that this reply may answer
		}
	}
	if len(b.Asks()) != n || changed {
		_ = b.SaveStateLocked(ctx)
	}
	if a == nil {
		b.Unlock()
		return AnsweredElsewhere(ctx, b, id, m, text, reply), nil
	}
	if !a.AwayAt.IsZero() { // nothing takes this answer now, and it must not reach an earlier question
		why := fleetview.EndedText(l, proto.DismissedUnreadable, "")
		if !putAway[a.ID] { // the terminal went on, or this manager started again since: nobody waits for the card any more
			why = i18n.T(l, notOpen)
			b.SetAsks(slices.DeleteFunc(b.Asks(), func(x *channel.Ask) bool { return x == a }))
			_ = b.SaveStateLocked(ctx)
		}
		b.Unlock()
		reply(channel.AskHead(l, a) + why)
		return true, nil
	}
	if singleUseCheckpoint != nil {
		if err := singleUseCheckpoint(); err != nil {
			b.Unlock()
			return true, err
		}
	}
	b.DeleteLastEnded(id) // this reply answers one still waiting: an ask that ended before it is past
	// A question ask can sit at its final step while it is otherwise still pending: after a crash between ReadAnswer
	// and its resolve, or while the final resolve is still in flight. ReadAnswer only says "answer it in the app"
	// there, so step its last question back first, letting this reply finish it.
	if a.Kind == proto.IxQuestion && a.Step == len(a.Questions) {
		RewindLastAnswer(a)
	}
	r, done, again := channel.ReadAnswer(l, a, text)
	if done && r.Answers != nil {
		// ReadAnswer returns the ask's own Answers map by reference. The resolve runs without the channel lock and
		// marshals this map for the hub call, while another reply could meanwhile heal or rewind the same ask; detach
		// the resolution's copy here under the lock so the two never touch the same map concurrently.
		r.Answers = maps.Clone(r.Answers)
	}
	var nextQuestion string
	if !done && again == "" {
		nextQuestion = channel.QuestionText(l, a, a.Step)
	}
	_ = b.SaveStateLocked(ctx)
	b.Unlock()
	switch {
	case again != "":
		reply(again)
		return true, nil
	case !done:
		reply(nextQuestion)
		return true, nil
	}
	var expected *time.Time
	if !a.CreatedAt.IsZero() {
		expected = &a.CreatedAt
	}
	receipt, err := b.ResolveAt(ctx, id, a.ID, r, action, expected)
	sameOccurrence := func(x *channel.Ask) bool {
		return x.ID == a.ID && x.CreatedAt.Equal(a.CreatedAt)
	}
	b.Lock()
	// Its card went while the reply was on its way, put away or not said yet (pending): it may come back, and if it ended
	// for good, InteractionEnded drops the ask.
	left := !receipt.OK && (receipt.Reason == assistantwire.InteractionResolveReasonUnreadable || receipt.Status == "pending")
	if err == nil {
		b.SetAsks(slices.DeleteFunc(b.Asks(), func(x *channel.Ask) bool { return sameOccurrence(x) && !left }))
		if e, _, ok := b.LastEnded(id); ok && e.ID == a.ID && e.CreatedAt.Equal(a.CreatedAt) {
			b.DeleteLastEnded(id) // answered here: interaction.ended came before the resolve returned
		}
	} else {
		// The answer never reached the hub: keep the ask so the owner can send it again, instead of losing a
		// multi-question ask's answers so far. ReadAnswer took its last question's answer and moved Step on; step back
		// so the re-sent reply answers that same question again.
		RewindLastAnswer(a)
	}
	more := 0
	for _, x := range b.Asks() {
		// On a failed resolve this ask is still in the list and is the one the note is about: it is not "more".
		if x.Channel == id && x.AwayAt.IsZero() && !sameOccurrence(x) {
			more++
		}
	}
	_ = b.SaveStateLocked(ctx)
	b.Unlock()
	switch {
	case err != nil:
		reply(i18n.T(l, "assistant-channels_plugin.answer_not_sent", i18n.Args{"error": textfmt.Clip(textfmt.OneLine(err.Error()), 200)}))
	case left && receipt.Reason == "":
		reply(i18n.T(l, notOpen))
	case !receipt.OK:
		reply(fleetview.EndedText(l, receipt.EndedKey(), "assistant-channels_plugin.answered_elsewhere"))
	default:
		reply(channel.Answered(l, r))
	}
	if more > 0 {
		reply(i18n.T(l, "assistant-channels_plugin.more_waiting", i18n.Args{"count": more}))
	}
	return true, err
}

// AnsweredElsewhere reports whether text reads as a late reply to the channel's latest ask that ended elsewhere. When
// it does, the owner is told so and the words do not go into the conversation as a new message; any other message
// forgets that ask.
func AnsweredElsewhere(ctx context.Context, b AskBook, id string, m channel.Message, text string, reply func(string)) bool {
	b.Lock()
	e, at, ok := b.LastEnded(id)
	b.DeleteLastEnded(id)
	fresh := ok && b.Now().Sub(at) < EndedAskFor
	b.Unlock()
	if !fresh || len(m.Images) > 0 || len(m.Files) > 0 || !channel.ReadsAsAnswer(e, text) {
		return false
	}
	reply(i18n.T(b.BotLang(ctx), "assistant-channels_plugin.answered_elsewhere"))
	return true
}
