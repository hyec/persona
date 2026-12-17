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

// roundProofsOf reads the sessions named in spawned as sub-agents a task's link says were spawned, the round as begun
// at round (a review closed the one before), and each session's last turn as closed cleanly at the time in clean, or
// interrupted when in interrupted.
func roundProofsOf(listed []proto.Session, round time.Time, spawned []string, clean map[string]time.Time, interrupted ...string) RoundProofs {
	return NewRoundProofs(listed, func(c proto.Session) (bool, RoundStart) {
		return c.IsSubagent || slices.Contains(spawned, c.SessionID), RoundStart{closed: round}
	}, func(c proto.Session) (bool, bool, time.Time) {
		end, ok := clean[c.SessionID]
		return ok, slices.Contains(interrupted, c.SessionID), end
	})
}

func TestRoundProofsRelease(t *testing.T) {
	round := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	before, within := round.Add(-time.Minute), round.Add(time.Minute)
	child, parent := historyRow("child", true, within), historyRow("parent", false, within)
	spawned := historyRow("spawned", false, within) // a spawned session whose row does not say it is a sub-agent
	sendable := child
	sendable.SourceKind, sendable.Capabilities = "", &proto.SessionCapabilities{Read: true, Send: true, Terminal: true}
	for _, tc := range []struct {
		name               string
		c                  proto.Session
		listed             []proto.Session
		clean              map[string]time.Time
		released, holdable bool
	}{
		{"sub-agent with no peer", child, []proto.Session{child}, nil, false, true},
		{"sub-agent next to a live main session", child, []proto.Session{child, liveRow("main", false, within)}, nil, true, true},
		{"sub-agent next to a live sub-agent", child, []proto.Session{child, liveRow("sib", true, within)}, nil, true, true},
		{"sub-agent next to a parent that closed within the round", child, []proto.Session{child, parent}, map[string]time.Time{"parent": within}, true, true},
		{"sub-agent next to a parent that closed before the round", child, []proto.Session{child, parent}, map[string]time.Time{"parent": before}, false, true},
		{"spawned link next to a parent that closed within the round", spawned, []proto.Session{spawned, parent}, map[string]time.Time{"parent": within}, true, true},
		{"main session next to a live sub-agent", parent, []proto.Session{parent, liveRow("sib", true, within)}, nil, false, false},
		{"main session next to a sub-agent that closed within the round", parent, []proto.Session{parent, historyRow("sib", true, within)}, map[string]time.Time{"sib": within}, false, false},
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
	if !p.Saw(child, true, round.Add(time.Hour)) {
		t.Fatal("an interrupted child with nothing standing for the round must hold it")
	}
	if p.Saw(parent, false, round.Add(RoundClockSkew)) || p.Clean() || p.Released(child) {
		t.Fatal("a clean end no later than the round's start and the clock skew must not release the child")
	}
	if p.Saw(parent, false, round.Add(time.Minute)) || !p.Clean() || !p.Released(child) || !p.Proven(child) {
		t.Fatalf("a clean end within the round releases the child: clean=%v released=%v", p.Clean(), p.Released(child))
	}
	if p.Saw(child, true, round.Add(time.Hour)) {
		t.Fatal("a released child no longer holds the round")
	}
}

// TestRoundStartCounts: which turn ends count for a round when the computer's clock that stamps them is off the hub's,
// in both directions and at the boundaries.
func TestRoundStartCounts(t *testing.T) {
	open := time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)
	closed := open.Add(time.Hour) // the round before was judged or reviewed, or this one first started, then
	skew, ns := RoundClockSkew, time.Nanosecond
	first, next := RoundStart{opened: open}, RoundStart{opened: open, closed: closed}
	heard := RoundStart{opened: open, closed: closed, heard: closed}                         // the session started the round's turn
	heardLate := RoundStart{opened: open, closed: closed, heard: closed.Add(time.Minute)}    // ... or a later one in the round
	heardBefore := RoundStart{opened: open, closed: closed, heard: closed.Add(-time.Minute)} // its last start was the round before's
	for _, tc := range []struct {
		name string
		r    RoundStart
		end  time.Time
		want bool
	}{
		{"first round: after the link", first, open.Add(time.Second), true},
		{"first round: a clock behind, within the skew", first, open.Add(-skew + ns), true},
		{"first round: a clock behind, at the skew", first, open.Add(-skew), false},
		{"first round: before the link", first, open.Add(-time.Minute), false},
		{"unheard: earlier round's end, a clock 5s ahead", next, closed.Add(5 * time.Second), false},
		{"unheard: at the round's start and the skew", next, closed.Add(skew), false},
		{"unheard: past the round's start and the skew", next, closed.Add(skew + ns), true},
		{"unheard: before the round's start", next, closed.Add(-time.Second), false},
		{"heard: a clock 500ms behind the hub", heard, closed.Add(-500 * time.Millisecond), true},
		{"heard: exactly at the round's start", heard, closed, true},
		{"heard: right after the start", heard, closed.Add(20 * time.Millisecond), true},
		{"heard: at the start less the skew", heard, closed.Add(-skew), false},
		{"heard: within the start less the skew", heard, closed.Add(-skew + ns), true},
		{"heard later in the round: an end before that start", heardLate, closed.Add(time.Second), false},
		{"heard later in the round: its own end", heardLate, closed.Add(2 * time.Minute), true},
		{"heard only the round before: a clock 5s ahead", heardBefore, closed.Add(5 * time.Second), false},
		{"heard only the round before: clearly within the round", heardBefore, closed.Add(time.Minute), true},
		{"heard, but before its link", RoundStart{opened: closed, heard: closed}, closed.Add(-time.Minute), false},
	} {
		if got := tc.r.Counts(tc.end); got != tc.want {
			t.Errorf("%s: Counts = %v, want %v", tc.name, got, tc.want)
		}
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
	clean := map[string]time.Time{"in-round": round.Add(time.Minute), "stale": round.Add(-time.Hour)}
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
