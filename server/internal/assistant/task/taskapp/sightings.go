package taskapp

import (
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/transcript"
)

// sightedEnds is how many of a session's latest turn ends Sightings keeps; sightedSessions, for how many sessions. A
// session it forgets has no earlier end to have come after: its next end stands for no round until it is seen again.
const (
	sightedEnds     = 4
	sightedSessions = 4096
)

// Sightings is what the hub itself saw of its sessions' turns, in its own time and in memory only (RoundStart): the
// ends of their last turns it read (Read), the starts of turns a task accepted (Started), and when a task's work was
// last judged (Judged). A restart forgets all of it, so that no end stands for a round until the hub sees one come after
// something else again: the round holds meanwhile, as it does without any of this. The zero value is ready to use.
type Sightings struct {
	mu     sync.Mutex
	ends   map[[2]string][]endSight
	starts map[string]map[[2]string]time.Time
	judged map[string]time.Time
}

// endSight is an end the hub read: when first and last, and when it last read a different end of the session before.
type endSight struct {
	key               string
	first, last, read time.Time
}

// Read records a read, at now, of the last turn of machine/session: the end its items close with (an item read with no
// native end of a turn records nothing).
func (s *Sightings) Read(machine, session string, items []proto.Item, now time.Time) {
	key, _ := transcript.LastTurnEnd(items)
	if key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ref := [2]string{machine, session}
	ends := s.ends[ref]
	var read time.Time
	for i := range ends {
		if ends[i].key == key {
			ends[i].last = now
			return
		}
		read = maxTime(read, ends[i].last)
	}
	if s.ends == nil {
		s.ends = map[[2]string][]endSight{}
	}
	for k := range s.ends {
		if len(ends) == 0 && len(s.ends) >= sightedSessions {
			delete(s.ends, k) // a session it forgets
		}
		break
	}
	s.ends[ref] = append(ends[max(0, len(ends)-sightedEnds+1):], endSight{key: key, first: now, last: now, read: read})
}

// Started records that task todo accepted, at now, the start of a turn of machine/session.
func (s *Sightings) Started(todo, machine, session string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.starts == nil {
		s.starts = map[string]map[[2]string]time.Time{}
	}
	if s.starts[todo] == nil {
		s.starts[todo] = map[[2]string]time.Time{}
	}
	s.starts[todo][[2]string{machine, session}] = now
}

// Judged records that task todo's work was judged at at.
func (s *Sightings) Judged(todo string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.judged == nil {
		s.judged = map[string]time.Time{}
	}
	s.judged[todo] = maxTime(s.judged[todo], at)
}

// Round is the RoundLink of task todo (NewRoundLink), its latest judgment (Judged) among the marks that its earlier
// rounds closed.
func (s *Sightings) Round(todo string, created time.Time, reopened *time.Time, closes []*time.Time,
	link func(proto.Session) (linked bool, at time.Time, spawned bool), judged func(c proto.Session, end string) bool) RoundLink {
	s.mu.Lock()
	at := s.judged[todo]
	s.mu.Unlock()
	return NewRoundLink(created, reopened, append(closes, &at), link, func(c proto.Session, end string) (first, read, start time.Time, j bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, e := range s.ends[[2]string{c.MachineID, c.SessionID}] {
			if e.key == end && end != "" {
				first, read = e.first, e.read
			}
		}
		return first, read, s.starts[todo][[2]string{c.MachineID, c.SessionID}], judged(c, end)
	})
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
