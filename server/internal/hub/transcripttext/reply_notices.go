package transcripttext

import (
	"context"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// keptNotices bounds how many answers Notices keeps; an answer is four short strings.
const keptNotices = 1024

// noticeMissTTL is how long Notices trusts that a conversation has no recovery notice yet when no notice event
// reached the Hub in between, for example across a reconnect that lost the event.
const noticeMissTTL = 10 * time.Second

// Notices remembers what the owning manager's feed said about a placeholder's recovery notice. Without it every read of
// a conversation's latest page that ends on a placeholder asked the manager for 500 feed items again, on the request
// path, for as long as the placeholder stayed on that page. A notice, once there, stays there. Its absence holds until
// Changed reports a recovery notice in any conversation (they are rare), or for noticeMissTTL. The zero value is ready
// to use.
type Notices struct {
	mu      sync.Mutex
	answers map[noticeKey]noticeAnswer
	order   []noticeKey      // oldest first
	changes uint64           // the recovery notices reported so far (Changed)
	now     func() time.Time // time.Now when nil (tests set it)
}

type noticeKey struct{ machine, session, owner, clientMsg string }

type noticeAnswer struct {
	settled bool
	at      time.Time
	change  uint64 // Notices.changes when the feed was read
}

// MarkPage is the package's MarkPage with the answers n keeps.
func (n *Notices) MarkPage(ctx context.Context, machineID, sessionID string, items []proto.Item, nodeCall NodeCall, call ManagerCall) []proto.Item {
	if call == nil {
		return items
	}
	return markPage(ctx, machineID, sessionID, items, nodeCall, n.ask(call))
}

// Changed forgets every conversation's missing notice: a manager just reported a recovery notice.
func (n *Notices) Changed() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.changes++
}

// ask returns hasRecoveryNotice for call, answered from n when it can be.
func (n *Notices) ask(call ManagerCall) noticeProbe {
	return func(ctx context.Context, machineID, sessionID string, owner proto.Item) (bool, error) {
		key := noticeKey{machineID, sessionID, owner.ID, owner.ClientMsgID}
		change, settled, known := n.lookup(key)
		if known {
			return settled, nil
		}
		settled, err := hasRecoveryNotice(ctx, machineID, sessionID, owner, call)
		if err == nil {
			n.keep(key, noticeAnswer{settled: settled, at: n.clock(), change: change})
		}
		return settled, err
	}
}

func (n *Notices) clock() time.Time {
	if n.now != nil {
		return n.now()
	}
	return time.Now()
}

func (n *Notices) lookup(key noticeKey) (change uint64, settled, known bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	change = n.changes
	a, ok := n.answers[key]
	switch {
	case !ok:
		return change, false, false
	case a.settled:
		return change, true, true
	}
	return change, false, a.change == change && n.clock().Sub(a.at) < noticeMissTTL
}

func (n *Notices) keep(key noticeKey, a noticeAnswer) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.answers == nil {
		n.answers = make(map[noticeKey]noticeAnswer, keptNotices)
	}
	if _, ok := n.answers[key]; !ok {
		if len(n.order) == keptNotices {
			delete(n.answers, n.order[0])
			n.order = n.order[1:]
		}
		n.order = append(n.order, key)
	}
	n.answers[key] = a
}
