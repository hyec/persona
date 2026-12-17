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

func TestAbortedChildReleased(t *testing.T) {
	child, parent := historyRow("child", true, time.Time{}), historyRow("parent", false, time.Time{})
	sendable := child
	sendable.SourceKind, sendable.Capabilities = "", &proto.SessionCapabilities{Read: true, Send: true, Terminal: true}
	for _, tc := range []struct {
		name        string
		c           proto.Session
		live, clean bool
		want        bool
	}{
		{"no peer", child, false, false, false},
		{"live peer", child, true, false, true},
		{"clean stopped peer", child, false, true, true},
		{"main session next to a clean child", parent, false, true, false},
		{"main session next to a live peer", parent, true, false, true},
		{"a row that can run again", sendable, true, true, false},
	} {
		if got := AbortedChildReleased(tc.c, tc.live, tc.clean); got != tc.want {
			t.Errorf("%s: AbortedChildReleased = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRoundProofsRankAndRelease(t *testing.T) {
	at := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	parent, child := historyRow("parent", false, at), historyRow("child", true, at.Add(time.Second))
	live := proto.Session{MachineID: "box", SessionID: "live", Agent: "codex", Status: proto.StatusDone, UpdatedAt: at.Add(-time.Hour)}
	proofs := func(clean, interrupted []string) func(proto.Session) (bool, bool) {
		return func(c proto.Session) (bool, bool) {
			return slices.Contains(clean, c.SessionID), slices.Contains(interrupted, c.SessionID)
		}
	}

	p := NewRoundProofs([]proto.Session{child, parent}, proofs(nil, []string{"child"}))
	if p.Released(child) || !p.Releasable(child) || p.Clean() {
		t.Fatalf("no clean end yet: released=%v releasable=%v clean=%v", p.Released(child), p.Releasable(child), p.Clean())
	}
	if rep, _ := SelectRankedSession([]proto.Session{child, parent}, p.Rank); rep.SessionID != "parent" {
		t.Fatalf("representative = %s, want the parent over the newer aborted child", rep.SessionID)
	}
	if got := p.AbortedLabels(parent); len(got) != 1 || got[0] != "box / child" {
		t.Fatalf("AbortedLabels = %v", got)
	}
	if got := p.AbortedLabels(child); len(got) != 0 {
		t.Fatalf("AbortedLabels must leave out the representative: %v", got)
	}
	if p.Proven(child) || p.Proven(parent) {
		t.Fatalf("nothing is proven before a clean end: child=%v parent=%v", p.Proven(child), p.Proven(parent))
	}
	p.SawClean()
	if !p.Released(child) || p.Released(parent) || !p.Proven(child) {
		t.Fatalf("after a clean end: child released=%v proven=%v, parent released=%v", p.Released(child), p.Proven(child), p.Released(parent))
	}

	p = NewRoundProofs([]proto.Session{child, parent}, proofs([]string{"parent"}, []string{"child"}))
	if !p.Clean() || !p.Released(child) || !p.Proven(child) || !p.Proven(parent) {
		t.Fatalf("a cached clean end must release the child: clean=%v released=%v proven=%v/%v",
			p.Clean(), p.Released(child), p.Proven(child), p.Proven(parent))
	}

	p = NewRoundProofs([]proto.Session{child, parent}, proofs([]string{"child"}, []string{"parent"}))
	if p.Proven(parent) || !p.Proven(child) {
		t.Fatalf("an interrupted main session stays unproven next to a clean child: parent=%v child=%v", p.Proven(parent), p.Proven(child))
	}

	p = NewRoundProofs([]proto.Session{child, parent, live}, proofs(nil, []string{"child"}))
	if rep, _ := SelectRankedSession([]proto.Session{child, parent, live}, p.Rank); rep.SessionID != "live" {
		t.Fatalf("representative = %s, want the live session first", rep.SessionID)
	}
	if !p.Released(child) {
		t.Fatal("a live peer must release the aborted child")
	}

	p = NewRoundProofs([]proto.Session{child, parent}, proofs(nil, nil))
	if rep, _ := SelectRankedSession([]proto.Session{child, parent}, p.Rank); rep.SessionID != "child" {
		t.Fatalf("with nothing proven the newest row stands: got %s", rep.SessionID)
	}
}
