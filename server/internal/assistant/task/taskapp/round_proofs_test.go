package taskapp

import (
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func historyRow(sid string, subagent bool, at time.Time) proto.Session {
	return proto.Session{MachineID: "box", SessionID: sid, Title: sid, Agent: "codex", SourceKind: "codex_history",
		Status: proto.StatusOffline, State: proto.StateOffline, IsSubagent: subagent,
		Capabilities: &proto.SessionCapabilities{Read: true}, UpdatedAt: at}
}

func liveRow(sid string, subagent bool, at time.Time) proto.Session {
	return proto.Session{MachineID: "box", SessionID: sid, Agent: "codex", Status: proto.StatusDone, IsSubagent: subagent, UpdatedAt: at}
}

// roundProofsOf reads the sessions named in spawned as sub-agents a task's link says were spawned, and each session's
// last turn as closed cleanly with the end in clean, or interrupted when in interrupted. Of the round begun at round,
// the hub read an end named "within" after a start of its session within the round; any other end, in the round before.
func roundProofsOf(listed []proto.Session, round time.Time, spawned []string, clean map[string]string, interrupted ...string) RoundProofs {
	return NewRoundProofs(listed, func(c proto.Session, end string) (bool, RoundStart) {
		r := RoundStart{closed: round, first: round.Add(-time.Minute), start: round.Add(-2 * time.Minute)}
		if end == "within" {
			r.first, r.start = round.Add(2*time.Minute), round.Add(time.Minute)
		}
		return c.IsSubagent || slices.Contains(spawned, c.SessionID), r
	}, func(c proto.Session) (bool, bool, string) {
		end, ok := clean[c.SessionID]
		return ok, slices.Contains(interrupted, c.SessionID), end
	})
}

func TestRoundProofsRelease(t *testing.T) {
	round := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	within := round.Add(time.Minute)
	child, parent := historyRow("child", true, within), historyRow("parent", false, within)
	spawned := historyRow("spawned", false, within) // a spawned session whose row does not say it is a sub-agent
	sendable := child
	sendable.SourceKind, sendable.Capabilities = "", &proto.SessionCapabilities{Read: true, Send: true, Terminal: true}
	for _, tc := range []struct {
		name               string
		c                  proto.Session
		listed             []proto.Session
		clean              map[string]string
		released, holdable bool
	}{
		{"sub-agent with no peer", child, []proto.Session{child}, nil, false, true},
		{"sub-agent next to a live main session", child, []proto.Session{child, liveRow("main", false, within)}, nil, true, true},
		{"sub-agent next to a live sub-agent", child, []proto.Session{child, liveRow("sib", true, within)}, nil, true, true},
		{"sub-agent next to a parent that closed within the round", child, []proto.Session{child, parent}, map[string]string{"parent": "within"}, true, true},
		{"sub-agent next to a parent that closed before the round", child, []proto.Session{child, parent}, map[string]string{"parent": "before"}, false, true},
		{"spawned link next to a parent that closed within the round", spawned, []proto.Session{spawned, parent}, map[string]string{"parent": "within"}, true, true},
		{"main session next to a live sub-agent", parent, []proto.Session{parent, liveRow("sib", true, within)}, nil, false, false},
		{"main session next to a sub-agent that closed within the round", parent, []proto.Session{parent, historyRow("sib", true, within)}, map[string]string{"sib": "within"}, false, false},
		{"main session next to a live main session", parent, []proto.Session{parent, liveRow("main", false, within)}, nil, true, true},
		{"a row that can run again", sendable, []proto.Session{sendable, liveRow("main", false, within)}, nil, false, false},
	} {
		p := roundProofsOf(tc.listed, round, []string{"spawned"}, tc.clean, tc.c.SessionID)
		if got := p.Released(tc.c); got != tc.released {
			t.Errorf("%s: Released = %v, want %v", tc.name, got, tc.released)
		}
		if got := p.Releasable(tc.c); got != tc.holdable {
			t.Errorf("%s: Releasable = %v, want %v", tc.name, got, tc.holdable)
		}
		if got := p.Proven(tc.c); got != tc.released {
			t.Errorf("%s: Proven = %v, want %v", tc.name, got, tc.released)
		}
	}
}

func TestRoundProofsSawCountsOnlyTheRound(t *testing.T) {
	round := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	child, parent := historyRow("child", true, round.Add(time.Hour)), historyRow("parent", false, round.Add(time.Minute))
	p := roundProofsOf([]proto.Session{child, parent}, round, nil, nil, "child")
	if p.Released(child) || !p.Releasable(child) || p.Clean() || !p.Aborted(child) || p.Aborted(parent) {
		t.Fatalf("no clean end yet: released=%v releasable=%v clean=%v", p.Released(child), p.Releasable(child), p.Clean())
	}
	if !p.Saw(child, true, "abort") {
		t.Fatal("an interrupted child with nothing standing for the round must hold it")
	}
	if p.Saw(parent, false, "before") || p.Clean() || p.Released(child) {
		t.Fatal("a clean end the hub read in the round before must not release the child")
	}
	if p.Saw(parent, false, "within") || !p.Clean() || !p.Released(child) || !p.Proven(child) {
		t.Fatalf("a clean end that counts for the round releases the child: clean=%v released=%v", p.Clean(), p.Released(child))
	}
	if p.Saw(child, true, "abort") {
		t.Fatal("a released child no longer holds the round")
	}
}

// TestRoundStartCounts: which turn ends count for a round, by what the hub itself saw of them (never by the clock of
// the computer that stamped them): when it first read the end, and what it saw of the session before.
func TestRoundStartCounts(t *testing.T) {
	linked := time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)
	closed := linked.Add(time.Hour) // the round before was judged, waited out, reviewed or reopened then
	m := time.Minute
	next := func(first, read, start time.Time) RoundStart {
		return RoundStart{opened: linked, closed: closed, first: first, read: read, start: start}
	}
	for _, tc := range []struct {
		name string
		r    RoundStart
		want bool
	}{
		{"first round: read after a start the task took", RoundStart{opened: linked, first: linked.Add(2 * m), start: linked.Add(m)}, true},
		{"first round: read with nothing seen of the session before (another task's end, or one before a restart)",
			RoundStart{opened: linked, first: linked.Add(2 * m)}, false},
		{"first round: a different end read only before the link", RoundStart{opened: linked, first: linked.Add(2 * m), read: linked.Add(-m)}, false},
		{"read after a start within the round", next(closed.Add(2*m), time.Time{}, closed.Add(m)), true},
		{"a start at the round's mark", next(closed.Add(2*m), time.Time{}, closed), true},
		{"read before the start it would answer", next(closed.Add(m), time.Time{}, closed.Add(2*m)), false},
		{"a start only in the round before", next(closed.Add(2*m), time.Time{}, closed.Add(-m)), false},
		{"read in the round before (an earlier round's judgment read it)", next(closed.Add(-m), time.Time{}, closed.Add(-2*m)), false},
		{"read at the round's mark", next(closed, time.Time{}, closed.Add(-2*m)), false},
		{"an unheard turn: a new end after one read in the round before", next(closed.Add(2*m), closed.Add(-m), time.Time{}), true},
		{"an unheard turn: a new end after one read at the link", next(closed.Add(2*m), linked, time.Time{}), true},
		{"a new end after one read only before the link", next(closed.Add(2*m), linked.Add(-m), time.Time{}), false},
		{"never read", next(time.Time{}, closed.Add(m), closed.Add(m)), false},
		{"the end the ledger judged", RoundStart{opened: linked, closed: closed, first: closed.Add(2 * m), start: closed.Add(m), judged: true}, false},
	} {
		if got := tc.r.Counts(); got != tc.want {
			t.Errorf("%s: Counts = %v, want %v", tc.name, got, tc.want)
		}
	}
	for _, tc := range []struct {
		name string
		r    RoundStart
		want bool
	}{
		{"read in the round before", next(closed.Add(-m), time.Time{}, time.Time{}), true},
		{"judged", RoundStart{closed: closed, first: closed.Add(m), judged: true}, true},
		{"read in the round, nothing seen before it", next(closed.Add(m), time.Time{}, time.Time{}), false},
		{"never read", next(time.Time{}, time.Time{}, time.Time{}), false},
	} {
		if got := tc.r.Earlier(); got != tc.want {
			t.Errorf("%s: Earlier = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestNewRoundLinkMarks: a round opens at the latest of the marks that closed the one before, the reopening among them;
// a different end read before the session's link or the task's reopening says nothing of the round.
func TestNewRoundLinkMarks(t *testing.T) {
	created := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	m := time.Minute
	linked, review, reopened := created.Add(30*m), created.Add(60*m), created.Add(120*m)
	for _, tc := range []struct {
		name                string
		c                   string
		reopened            *time.Time
		linked, read, first time.Time
		want, sub           bool
	}{
		{"reopened: a different end read after the reopening", "parent", &reopened, linked, reopened.Add(m), reopened.Add(2 * m), true, false},
		{"reopened: a different end read only before the reopening", "parent", &reopened, linked, linked.Add(m), reopened.Add(2 * m), false, false},
		{"reopened: read before the reopening", "parent", &reopened, linked, linked.Add(m), reopened.Add(-m), false, false},
		{"read after the review", "spawned", nil, linked, linked.Add(m), review.Add(m), true, true},
		{"read before the review", "parent", nil, linked, linked.Add(m), review.Add(-m), false, false},
		{"a different end read before a later link", "parent", nil, review.Add(30 * m), review.Add(10 * m), review.Add(40 * m), false, false},
	} {
		link := func(c proto.Session) (bool, time.Time, bool) { return true, tc.linked, c.SessionID == "spawned" }
		r := NewRoundLink(created, tc.reopened, []*time.Time{nil, &review}, link, func(proto.Session, string) (time.Time, time.Time, time.Time, bool) {
			return tc.first, tc.read, time.Time{}, false
		})
		sub, round := r(proto.Session{MachineID: "box", SessionID: tc.c}, "end")
		if got := round.Counts(); got != tc.want || sub != tc.sub {
			t.Errorf("%s: Counts = %v (sub %v), want %v (sub %v)", tc.name, got, sub, tc.want, tc.sub)
		}
	}
}

// TestSightingsRound: what the hub read and accepted, as a task's round sees it. A task's start counts for that task
// only; an end read again keeps the time it was first read; a session's ends read before an end are what it came after.
func TestSightingsRound(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	end := func(key string) []proto.Item {
		return []proto.Item{{ID: "end-" + key, Kind: "turn_duration", TS: t0, TurnDuration: &proto.TurnDuration{TurnID: key}}}
	}
	link := func(proto.Session) (bool, time.Time, bool) { return true, t0, false }
	notJudged := func(proto.Session, string) bool { return false }
	var s Sightings
	parent := proto.Session{MachineID: "box", SessionID: "parent"}
	s.Read("box", "parent", end("k1"), t0.Add(time.Minute))
	s.Judged("todo", t0.Add(2*time.Minute))                                      // round 1 judged on k1
	s.Read("box", "parent", end("k1"), t0.Add(3*time.Minute))                    // read again in round 2
	s.Read("box", "parent", []proto.Item{{Role: "user"}}, t0.Add(4*time.Minute)) // an open turn records nothing
	round := func(todo, key string) bool {
		_, r := s.Round(todo, t0, nil, nil, link, notJudged)(parent, key)
		return r.Counts()
	}
	if round("todo", "k1") {
		t.Fatal("an end first read before the round's judgment counted")
	}
	s.Read("box", "parent", end("k2"), t0.Add(5*time.Minute))
	if !round("todo", "k2") {
		t.Fatal("a new end read after one read since the link did not count")
	}
	s.Read("box", "parent", end("k1"), t0.Add(6*time.Minute)) // a stale read of an end read before
	if round("todo", "k1") {
		t.Fatal("an end read before counted when read again")
	}
	s.Started("other", "box", "parent", t0.Add(7*time.Minute))
	s.Read("box", "parent", end("k3"), t0.Add(8*time.Minute))
	_, r := s.Round("todo", t0, nil, nil, link, notJudged)(parent, "k3")
	if !r.start.IsZero() || r.first != t0.Add(8*time.Minute) || r.read != t0.Add(6*time.Minute) {
		t.Fatalf("another task's start or the wrong reads: %+v", r)
	}
	s.Started("todo", "box", "parent", t0.Add(9*time.Minute))
	if _, r := s.Round("todo", t0, nil, nil, link, notJudged)(parent, "k3"); r.start != t0.Add(9*time.Minute) ||
		(RoundStart{opened: r.opened, closed: r.closed, first: r.first, start: r.start}).Counts() {
		t.Fatalf("a start after the end was read stands for it: %+v", r)
	}
	if _, r := s.Round("todo", t0, nil, nil, link, func(proto.Session, string) bool { return true })(parent, "k2"); r.Counts() {
		t.Fatal("the end the ledger judged counted")
	}
}

func TestRoundProofsRankAndLabels(t *testing.T) {
	round := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	inRound := historyRow("in-round", true, round.Add(time.Minute))
	stale := historyRow("stale", false, round.Add(time.Hour)) // exited late, but its last turn closed before the round
	aborted := historyRow("aborted", true, round.Add(2*time.Hour))
	abortedMain := historyRow("aborted-main", false, round.Add(3*time.Hour))
	unread := historyRow("unread", false, round)
	live := liveRow("live", false, round.Add(-time.Hour))
	clean := map[string]string{"in-round": "within", "stale": "before"}
	all := []proto.Session{inRound, stale, aborted, abortedMain, unread, live}
	p := roundProofsOf(all, round, nil, clean, "aborted", "aborted-main")
	for sid, want := range map[string]int{"live": 0, "in-round": 1, "unread": 1, "stale": 2, "aborted": 3, "aborted-main": 3} {
		if got := p.Rank(proto.Session{MachineID: "box", SessionID: sid}); got != want {
			t.Errorf("Rank(%s) = %d, want %d", sid, got, want)
		}
	}
	pick := func(sessions ...proto.Session) string {
		rep, _ := SelectRankedSession(sessions, p.Rank)
		return rep.SessionID
	}
	if got := pick(all...); got != "live" {
		t.Errorf("representative = %s, want the live session", got)
	}
	if got := pick(stale, aborted, inRound); got != "in-round" {
		t.Errorf("representative = %s, want the session that closed within the round over a newer stale one", got)
	}
	if got := pick(stale, aborted); got != "stale" {
		t.Errorf("representative = %s, want a stopped session over an aborted child", got)
	}
	if got := pick(inRound, unread); got != "in-round" {
		t.Errorf("representative = %s, want the newest of the same rank", got)
	}
	if got := p.AbortedLabels(live); len(got) != 1 || got[0] != "box / aborted" {
		t.Errorf("AbortedLabels = %v, want only the aborted sub-agent (never a main session)", got)
	}
	if got := p.AbortedLabels(aborted); len(got) != 0 {
		t.Errorf("AbortedLabels must leave out the representative: %v", got)
	}
}
