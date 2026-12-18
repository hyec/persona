package taskapp

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// RoundBasesKey is the setting RoundBases keeps its starts in.
const RoundBasesKey = "assistant.task_rounds"

// RoundStore is where RoundBases keeps its starts: the assistant's settings (nil: in memory only).
type RoundStore interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, value any) error
}

// RoundBases is where each open task's round starts on each of its links (RoundStart, NewRoundLink): the native end the
// link's last turn had closed with when the hub read it, after the round opened, on its computer's current connection,
// and when (or since when a link linked again stands on it). It is kept in the database, so that a restart forgets
// none of it; a store that cannot be read or written only leaves starts unknown, and an unknown start counts no end.
// A task's starts go as a new round of it opens (Open) and once it is closed (Keep).
//
// Its lock is held across its database reads and writes (saving) and never while a caller's lock is taken; mu guards
// the starts in memory and is held across nothing. The zero value is ready to use.
type RoundBases struct {
	saving, mu sync.Mutex
	loaded     bool
	tasks      map[string][]roundBase
}

// roundBase is where a task's round starts on one link: End ("" when none) as read at At.
type roundBase struct {
	Machine string    `json:"machine"`
	Session string    `json:"session"`
	End     string    `json:"end,omitempty"`
	At      time.Time `json:"at"`
}

// Open reads the starts from st once, and reports whether they could be; fresh (a judgment, a review or a reopening of
// task todo: a new round of it opens) first forgets the task's starts.
func (b *RoundBases) Open(ctx context.Context, st RoundStore, todo string, fresh bool) bool {
	b.saving.Lock()
	defer b.saving.Unlock()
	if !b.loadLocked(ctx, st) {
		return false
	}
	b.mu.Lock()
	_, had := b.tasks[todo]
	if fresh {
		delete(b.tasks, todo)
	}
	b.mu.Unlock()
	if fresh && had {
		b.saveLocked(ctx, st)
	}
	return true
}

// Of says where task todo's round starts on a session, as recorded now: the end and when it was read (ok false: none).
func (b *RoundBases) Of(todo string) func(proto.Session) (end string, at time.Time, ok bool) {
	b.mu.Lock()
	bases := slices.Clone(b.tasks[todo])
	b.mu.Unlock()
	return func(c proto.Session) (string, time.Time, bool) {
		if i := slices.IndexFunc(bases, func(r roundBase) bool { return r.Machine == c.MachineID && r.Session == c.SessionID }); i >= 0 {
			return bases[i].End, bases[i].At, true
		}
		return "", time.Time{}, false
	}
}

// Mark records where task todo's round starts on each of links (its active links) link knows no start of: no end for a
// session started for the task just now (started: it has no turn before), the start prev knew of a link that was
// linked then as well, when it stands for the round as it is now (prev: the task before a link was written; a link
// linked again stands on its start), or else the end read of it now, on its computer's current connection (fresh
// says whether a computer is on one; read, ok false: it cannot be read now, and none of its ends counts for the round
// until a later Mark reads it). The later of two starts of a link recorded at once stands.
func (b *RoundBases) Mark(ctx context.Context, st RoundStore, todo string, links []proto.Session, link, prev RoundLink,
	started func(proto.Session) bool, fresh func(machine string) bool, read func(proto.Session) (end string, ok bool)) {
	var marks []roundBase
	for _, c := range links {
		at := time.Now().UTC() // before the read: what it reads closed by then, or later
		_, now := link(c, "")
		if now.known {
			continue
		}
		if started != nil && started(c) {
			marks = append(marks, roundBase{Machine: c.MachineID, Session: c.SessionID, At: at})
			continue
		}
		if prev != nil {
			if _, r := prev(c, ""); now.opened && r.linked && r.known {
				marks = append(marks, roundBase{Machine: c.MachineID, Session: c.SessionID, End: r.base, At: at})
				continue
			}
		}
		if !fresh(c.MachineID) {
			continue
		}
		if end, ok := read(c); ok && fresh(c.MachineID) {
			marks = append(marks, roundBase{Machine: c.MachineID, Session: c.SessionID, End: end, At: at})
		}
	}
	if len(marks) == 0 {
		return
	}
	b.saving.Lock()
	defer b.saving.Unlock()
	if !b.loadLocked(ctx, st) {
		return
	}
	b.mu.Lock()
	bases := b.tasks[todo]
	for _, m := range marks {
		if i := slices.IndexFunc(bases, func(r roundBase) bool { return r.Machine == m.Machine && r.Session == m.Session }); i < 0 {
			bases = append(bases, m)
		} else if bases[i].At.Before(m.At) {
			bases[i] = m
		}
	}
	b.tasks[todo] = bases
	b.mu.Unlock()
	b.saveLocked(ctx, st)
}

// Keep forgets the starts of each task that open says is no longer open.
func (b *RoundBases) Keep(ctx context.Context, st RoundStore, open func(todo string) bool) {
	b.saving.Lock()
	defer b.saving.Unlock()
	if !b.loadLocked(ctx, st) {
		return
	}
	b.mu.Lock()
	todos := make([]string, 0, len(b.tasks))
	for todo := range b.tasks {
		todos = append(todos, todo)
	}
	b.mu.Unlock()
	gone := slices.DeleteFunc(todos, open)
	if len(gone) == 0 {
		return
	}
	b.mu.Lock()
	for _, todo := range gone {
		delete(b.tasks, todo)
	}
	b.mu.Unlock()
	b.saveLocked(ctx, st)
}

// loadLocked reads the starts once; b.saving is held.
func (b *RoundBases) loadLocked(ctx context.Context, st RoundStore) bool {
	if b.loaded {
		return true
	}
	tasks := map[string][]roundBase{}
	if st != nil {
		if _, err := st.Setting(ctx, RoundBasesKey, &tasks); err != nil {
			return false
		}
	}
	b.mu.Lock()
	b.tasks, b.loaded = tasks, true
	b.mu.Unlock()
	return true
}

// saveLocked writes the starts as they are now; b.saving is held, so the last write is of the latest starts. A write
// that fails leaves them in memory until the next one.
func (b *RoundBases) saveLocked(ctx context.Context, st RoundStore) {
	if st == nil {
		return
	}
	b.mu.Lock()
	doc := make(map[string][]roundBase, len(b.tasks))
	for todo, bases := range b.tasks {
		doc[todo] = slices.Clone(bases)
	}
	b.mu.Unlock()
	_ = st.PutSetting(ctx, RoundBasesKey, doc)
}
