package taskapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// memoryRoundStore is a RoundStore that keeps the setting as JSON, as the database does; down fails every call.
type memoryRoundStore struct {
	raw  json.RawMessage
	down bool
}

func (m *memoryRoundStore) Setting(_ context.Context, _ string, out any) (bool, error) {
	if m.down {
		return false, errors.New("store down")
	}
	if m.raw == nil {
		return false, nil
	}
	return true, json.Unmarshal(m.raw, out)
}

func (m *memoryRoundStore) PutSetting(_ context.Context, _ string, v any) error {
	if m.down {
		return errors.New("store down")
	}
	raw, err := json.Marshal(v)
	m.raw = raw
	return err
}

// roundOf is the RoundLink of a task whose round opened at opened, with links linked at linked, over b's starts.
func roundOf(b *RoundBases, todo string, opened, linked time.Time, links ...string) RoundLink {
	return NewRoundLink([]*time.Time{&opened}, func(c proto.Session) (bool, time.Time, bool) {
		for _, l := range links {
			if l == c.SessionID {
				return true, linked, false
			}
		}
		return false, time.Time{}, false
	}, b.Of(todo))
}

func session(id string) proto.Session { return proto.Session{MachineID: "box", SessionID: id} }

// online says every computer is on its current connection.
func online(string) bool { return true }

// TestRoundBasesMarkAndRestart: a start is read once per round and link, survives a restart (a new RoundBases over
// the same store), stands until a new round forgets it, and is never taken from a link that cannot be read.
func TestRoundBasesMarkAndRestart(t *testing.T) {
	ctx, st := context.Background(), &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Minute)
	ends := map[string]string{"parent": "k1"}
	reads := 0
	read := func(c proto.Session) (string, bool) {
		reads++
		end, ok := ends[c.SessionID]
		return end, ok
	}
	var b RoundBases
	if !b.Open(ctx, st, "todo", false) {
		t.Fatal("Open failed on a readable store")
	}
	links := []proto.Session{session("parent"), session("offline")}
	b.Mark(ctx, st, "todo", links, roundOf(&b, "todo", opened, opened, "parent", "offline"), nil, nil, online, read)
	if reads != 2 {
		t.Fatalf("reads = %d, want one for each link", reads)
	}
	b.Mark(ctx, st, "todo", links, roundOf(&b, "todo", opened, opened, "parent", "offline"), nil, nil, online, read)
	if reads != 3 {
		t.Fatalf("reads = %d: a link with a start is read again, or an unreadable one is not tried again", reads)
	}
	var after RoundBases // a restart
	if !after.Open(ctx, st, "todo", false) {
		t.Fatal("Open failed after a restart")
	}
	link := roundOf(&after, "todo", opened, opened, "parent", "offline")
	for end, want := range map[string]bool{"k1": false, "k2": true} {
		if _, r := link(session("parent"), end); r.Counts() != want {
			t.Errorf("after a restart, end %s Counts = %v, want %v", end, r.Counts(), want)
		}
	}
	if _, r := link(session("offline"), "k9"); r.Counts() || r.known {
		t.Error("a link never read has a start, or one of its ends counts")
	}
	if _, r := roundOf(&after, "todo", time.Now().UTC().Add(time.Minute), opened, "parent")(session("parent"), "k2"); r.Counts() {
		t.Error("a start read before the round's latest mark still stands")
	}
	if !after.Open(ctx, st, "todo", true) {
		t.Fatal("Open(fresh) failed")
	}
	if _, r := roundOf(&after, "todo", opened, opened, "parent")(session("parent"), "k2"); r.known {
		t.Error("a new round kept the old starts")
	}
	var down RoundBases
	if down.Open(ctx, &memoryRoundStore{down: true}, "todo", false) {
		t.Error("Open reported a store it could not read")
	}
	if _, r := roundOf(&down, "todo", opened, opened, "parent")(session("parent"), "k2"); r.Counts() {
		t.Error("an end counted with no start read")
	}
}

// TestRoundBasesLinkedAgain: a link written again moves its link's time past its start. A link that was active then
// stands on its start; one that was not (released, then linked again) is read anew.
func TestRoundBasesLinkedAgain(t *testing.T) {
	ctx, st := context.Background(), &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Hour)
	first := opened.Add(time.Minute)
	ends := map[string]string{"parent": "k1", "back": "b1"}
	read := func(c proto.Session) (string, bool) { return ends[c.SessionID], true }
	var b RoundBases
	b.Open(ctx, st, "todo", false)
	b.Mark(ctx, st, "todo", []proto.Session{session("parent"), session("back")}, roundOf(&b, "todo", opened, first, "parent", "back"), nil, nil, online, read)
	ends["parent"], ends["back"] = "k2", "b2" // both wrote an end since
	_, read1, _ := b.Of("todo")(session("back"))
	relinked := read1.Add(time.Nanosecond)              // linked again after the starts were read, before this Mark
	was := roundOf(&b, "todo", opened, first, "parent") // "back" was released then
	b.Mark(ctx, st, "todo", []proto.Session{session("parent"), session("back")}, roundOf(&b, "todo", opened, relinked, "parent", "back"), was, nil, online, read)
	link := roundOf(&b, "todo", opened, relinked, "parent", "back")
	if _, r := link(session("parent"), "k2"); !r.Counts() {
		t.Error("a link linked again while active lost its start: its end since does not count")
	}
	if _, r := link(session("back"), "b2"); r.Counts() {
		t.Error("a link released and linked again kept its old start: an end from before the link counts")
	}
	// A mark since the start was read (a review) and a link written again before the review read new starts: the old
	// start does not stand for the new round.
	var c RoundBases
	c.Open(ctx, &memoryRoundStore{}, "todo", false)
	c.Mark(ctx, nil, "todo", []proto.Session{session("parent")}, roundOf(&c, "todo", opened, first, "parent"), nil, nil, online, read)
	_, read2, _ := c.Of("todo")(session("parent"))
	review := read2.Add(time.Nanosecond)
	before := roundOf(&c, "todo", opened, first, "parent")
	c.Mark(ctx, nil, "todo", []proto.Session{session("parent")}, roundOf(&c, "todo", review, review, "parent"), before, nil, online, func(proto.Session) (string, bool) { return "", false })
	if _, r := roundOf(&c, "todo", review, review, "parent")(session("parent"), "k3"); r.known {
		t.Error("a start read before a later mark was carried over a link written again")
	}
}

// TestRoundBasesKeep: the starts of tasks no longer open go, all at once; an open task's stay, for every one of its
// links, however many.
func TestRoundBasesKeep(t *testing.T) {
	ctx, st := context.Background(), &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Minute)
	var b RoundBases
	b.Open(ctx, st, "open", false)
	links := make([]proto.Session, 0, 5000)
	for i := range 5000 {
		links = append(links, session(fmt.Sprintf("s%d", i)))
	}
	for i := range 300 {
		b.Mark(ctx, st, fmt.Sprintf("closed%d", i), links[:1], roundOf(&b, "", opened, opened), nil, nil, online, func(proto.Session) (string, bool) { return "k1", true })
	}
	b.Mark(ctx, st, "open", links, roundOf(&b, "open", opened, opened), nil, nil, online, func(proto.Session) (string, bool) { return "k1", true })
	b.Keep(ctx, st, func(todo string) bool { return todo == "open" })
	var after RoundBases
	after.Open(ctx, st, "open", false)
	if n := len(after.tasks); n != 1 {
		t.Fatalf("tasks kept = %d, want only the open one", n)
	}
	if got := len(after.tasks["open"]); got != 5000 {
		t.Fatalf("starts of the open task = %d, want all 5000 links", got)
	}
}

// TestRoundBasesStartedSession: a session started for the task just now has no turn before it: its start is no end,
// recorded with no read of its transcript, and its first end counts.
func TestRoundBasesStartedSession(t *testing.T) {
	ctx, st := context.Background(), &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Minute)
	reads := 0
	var b RoundBases
	b.Open(ctx, st, "todo", false)
	b.Mark(ctx, st, "todo", []proto.Session{session("new"), session("old")}, roundOf(&b, "todo", opened, opened, "new", "old"), nil,
		func(c proto.Session) bool { return c.SessionID == "new" }, online,
		func(proto.Session) (string, bool) { reads++; return "k0", true })
	if reads != 1 {
		t.Fatalf("reads = %d, want only the session that was not started for the task", reads)
	}
	link := roundOf(&b, "todo", opened, opened, "new", "old")
	if _, r := link(session("new"), "k1"); !r.Counts() {
		t.Error("the first end of a session started for the task does not count")
	}
	if _, r := link(session("old"), "k0"); r.Counts() {
		t.Error("an existing session's end from before its link counts")
	}
}

// TestRoundBasesOfflineComputer: a link on a computer that is not on its current connection is not read, and has no
// start until a later Mark finds it there.
func TestRoundBasesOfflineComputer(t *testing.T) {
	ctx, opened := context.Background(), time.Now().UTC().Add(-time.Minute)
	reads := 0
	read := func(proto.Session) (string, bool) { reads++; return "k1", true }
	var b RoundBases
	b.Open(ctx, nil, "todo", false)
	b.Mark(ctx, nil, "todo", []proto.Session{session("parent")}, roundOf(&b, "todo", opened, opened, "parent"), nil, nil,
		func(string) bool { return false }, read)
	if _, r := roundOf(&b, "todo", opened, opened, "parent")(session("parent"), "k2"); reads != 0 || r.known {
		t.Fatalf("an offline computer was read (%d) or its link has a start", reads)
	}
	b.Mark(ctx, nil, "todo", []proto.Session{session("parent")}, roundOf(&b, "todo", opened, opened, "parent"), nil, nil, online, read)
	if _, r := roundOf(&b, "todo", opened, opened, "parent")(session("parent"), "k2"); reads != 1 || !r.Counts() {
		t.Fatalf("once connected, the link was not read (%d) or a new end does not count", reads)
	}
}
