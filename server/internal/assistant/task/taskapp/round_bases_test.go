package taskapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// memoryRoundStore is a RoundStore that keeps the setting as JSON, as the database does; down fails every call, fail
// the next that many writes, and puts counts the writes.
type memoryRoundStore struct {
	mu   sync.Mutex
	raw  json.RawMessage
	down bool
	fail atomic.Int32
	puts atomic.Int64
}

func (m *memoryRoundStore) Setting(_ context.Context, _ string, out any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return false, errors.New("store down")
	}
	if m.raw == nil {
		return false, nil
	}
	return true, json.Unmarshal(m.raw, out)
}

func (m *memoryRoundStore) PutSetting(_ context.Context, _ string, v any) error {
	m.puts.Add(1)
	if m.fail.Add(-1) >= 0 {
		return errors.New("write failed")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return errors.New("store down")
	}
	raw, err := json.Marshal(v)
	m.raw = raw
	return err
}

// roundOf is the RoundLink of a task whose round opened at opened, with links linked at linked, over b's starts.
func roundOf(b *RoundBases, st RoundStore, todo string, opened, linked time.Time, links ...string) RoundLink {
	closed, base := b.Of(context.Background(), st, todo)
	return NewRoundLink([]*time.Time{&opened, &closed}, func(c proto.Session) (bool, time.Time, bool) {
		for _, l := range links {
			if l == c.SessionID {
				return true, linked, false
			}
		}
		return false, time.Time{}, false
	}, base)
}

// mark is b.Mark of task todo, whose round opened at opened (closed: closed by a judgment then), with links linked at
// linked, on computers all on their current connection.
func mark(b *RoundBases, st RoundStore, todo string, closed, opened, linked time.Time, read func(proto.Session) (string, bool), links ...string) {
	markOn(b, st, todo, closed, opened, linked, online, read, links...)
}

func markOn(b *RoundBases, st RoundStore, todo string, closed, opened, linked time.Time, fresh func(string) bool,
	read func(proto.Session) (string, bool), links ...string) {
	m := map[[2]string]time.Time{}
	for _, l := range links {
		m[[2]string{"box", l}] = linked
	}
	b.Mark(context.Background(), st, todo, closed, opened, m, fresh, read)
}

func session(id string) proto.Session { return proto.Session{MachineID: "box", SessionID: id} }

// online says every computer is on its current connection.
func online(string) bool { return true }

// ends reads each session's end from m, counting the reads.
func ends(m map[string]string, reads *int) func(proto.Session) (string, bool) {
	return func(c proto.Session) (string, bool) {
		*reads++
		end, ok := m[c.SessionID]
		return end, ok
	}
}

// TestRoundBasesMarkAndRestart: a start is read once per round and link, survives a restart (a new RoundBases over the
// same store), stands until a new round opens, and is never taken from a link that cannot be read.
func TestRoundBasesMarkAndRestart(t *testing.T) {
	ctx, st := context.Background(), &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Minute)
	reads := 0
	read := ends(map[string]string{"parent": "k1"}, &reads)
	var b RoundBases
	mark(&b, st, "todo", time.Time{}, opened, opened, read, "parent", "offline")
	if reads != 2 {
		t.Fatalf("reads = %d, want one for each link", reads)
	}
	mark(&b, st, "todo", time.Time{}, opened, opened, read, "parent", "offline")
	if reads != 3 {
		t.Fatalf("reads = %d: a link with a start is read again, or an unreadable one is not tried again", reads)
	}
	var after RoundBases // a restart
	if !after.Load(ctx, st) {
		t.Fatal("Load failed after a restart")
	}
	link := roundOf(&after, st, "todo", opened, opened, "parent", "offline")
	for end, want := range map[string]bool{"k1": false, "k2": true} {
		if _, r := link(session("parent"), end); r.Counts() != want {
			t.Errorf("after a restart, end %s Counts = %v, want %v", end, r.Counts(), want)
		}
	}
	if _, r := link(session("offline"), "k9"); r.Counts() || r.known {
		t.Error("a link never read has a start, or one of its ends counts")
	}
	if _, r := roundOf(&after, st, "todo", time.Now().UTC().Add(time.Minute), opened, "parent")(session("parent"), "k2"); r.Counts() {
		t.Error("a start read before the round's latest opening still stands")
	}
	down := &memoryRoundStore{down: true}
	var cold RoundBases
	if cold.Load(ctx, down) {
		t.Error("Load reported a store it could not read")
	}
	if _, r := roundOf(&cold, down, "todo", opened, opened, "parent")(session("parent"), "k2"); r.Counts() {
		t.Error("an end counted with no start read")
	}
}

// TestRoundBasesClosedByJudgment: a judgment closes its round where its links are once it is written: the start read
// then stands for the next round, across a restart, and a round once closed never opens earlier again (a check cleared
// later does not bring back the starts read before the judgment).
func TestRoundBasesClosedByJudgment(t *testing.T) {
	st := &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Hour)
	reads, m := 0, map[string]string{"parent": ""}
	var b RoundBases
	mark(&b, st, "todo", time.Time{}, opened, opened, ends(m, &reads), "parent")
	m["parent"] = "k1" // the round's end, judged
	judged := time.Now().UTC()
	mark(&b, st, "todo", judged, opened, opened, ends(m, &reads), "parent")
	if reads != 2 {
		t.Fatalf("reads = %d: a judgment did not read where the next round starts", reads)
	}
	var after RoundBases
	link := roundOf(&after, st, "todo", opened, opened, "parent") // the todo's own openings say nothing of the judgment
	if _, r := link(session("parent"), "k1"); r.Counts() || !r.Earlier() {
		t.Error("after a restart, the judged end counts for the next round")
	}
	if _, r := link(session("parent"), "k2"); !r.Counts() {
		t.Error("after a restart, an end since the judgment does not count")
	}
	if closed, _ := after.Of(context.Background(), st, "todo"); !closed.Equal(judged) {
		t.Errorf("closed = %v, want the judgment's %v", closed, judged)
	}
	// A judgment whose links cannot be read leaves them with no start, not the one from before it.
	var c RoundBases
	mark(&c, nil, "todo", time.Time{}, opened, opened, ends(map[string]string{"parent": ""}, &reads), "parent")
	markOn(&c, nil, "todo", time.Now().UTC(), opened, opened, func(string) bool { return false }, ends(nil, &reads), "parent")
	if _, r := roundOf(&c, nil, "todo", opened, opened, "parent")(session("parent"), "k1"); r.known {
		t.Error("a start read before the judgment still stands after it")
	}
}

// TestRoundBasesLinkedAgain: a link written again moves its link's time past its start. A link that stayed linked
// keeps its start (across a restart before the write, too); one that was released and linked again is read anew; one
// whose start was read before a later opening of the round is read anew.
func TestRoundBasesLinkedAgain(t *testing.T) {
	st := &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Hour)
	first := opened.Add(time.Minute)
	reads, m := 0, map[string]string{"parent": "k1", "back": "b1"}
	var b RoundBases
	mark(&b, st, "todo", time.Time{}, opened, first, ends(m, &reads), "parent", "back")
	m["parent"], m["back"] = "k2", "b2" // both wrote an end since

	var after RoundBases // a restart: what was read is in the store only
	relinked := time.Now().UTC()
	after.Linked("todo", session("parent"), relinked, first, false)     // it stayed linked
	after.Linked("todo", session("back"), relinked, time.Time{}, false) // it was released, then linked again
	reads = 0
	mark(&after, st, "todo", time.Time{}, opened, relinked, ends(m, &reads), "parent", "back")
	if reads != 1 {
		t.Fatalf("reads = %d, want only the link that was released", reads)
	}
	link := roundOf(&after, st, "todo", opened, relinked, "parent", "back")
	if _, r := link(session("parent"), "k2"); !r.Counts() {
		t.Error("a link linked again while active lost its start: its end since does not count")
	}
	if _, r := link(session("back"), "b2"); r.Counts() {
		t.Error("a link released and linked again kept its old start: an end from before the link counts")
	}
	// A start read before a later opening of the round is not carried over a link written again.
	var c RoundBases
	mark(&c, nil, "todo", time.Time{}, opened, first, ends(map[string]string{"parent": "k1"}, &reads), "parent")
	review := time.Now().UTC()
	c.Linked("todo", session("parent"), review, first, false)
	mark(&c, nil, "todo", time.Time{}, review, review, func(proto.Session) (string, bool) { return "", false }, "parent")
	if _, r := roundOf(&c, nil, "todo", review, review, "parent")(session("parent"), "k3"); r.known {
		t.Error("a start read before a later opening was carried over a link written again")
	}
}

// TestRoundBasesStartedSession: a session started for the task has no turn before it: its start is no end, recorded
// with no read of its transcript, and its first end counts. A session started before a later opening is read.
func TestRoundBasesStartedSession(t *testing.T) {
	st := &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Minute)
	linked := time.Now().UTC()
	reads := 0
	var b RoundBases
	b.Linked("todo", session("new"), linked, time.Time{}, true)
	mark(&b, st, "todo", time.Time{}, opened, linked, ends(map[string]string{"old": "k0"}, &reads), "new", "old")
	if reads != 1 {
		t.Fatalf("reads = %d, want only the session that was not started for the task", reads)
	}
	link := roundOf(&b, st, "todo", opened, linked, "new", "old")
	if _, r := link(session("new"), "k1"); !r.Counts() {
		t.Error("the first end of a session started for the task does not count")
	}
	if _, r := link(session("old"), "k0"); r.Counts() {
		t.Error("an existing session's end from before its link counts")
	}
	var c RoundBases
	c.Linked("todo", session("new"), linked, time.Time{}, true)
	later := linked.Add(time.Second) // a review before the Mark
	mark(&c, &memoryRoundStore{}, "todo", time.Time{}, later, linked, ends(map[string]string{"new": "k1"}, &reads), "new")
	if _, r := roundOf(&c, nil, "todo", later, linked, "new")(session("new"), "k1"); r.Counts() {
		t.Error("a session started before a later opening started that round with no end")
	}
}

// TestRoundBasesOfflineComputer: a link on a computer that is not on its current connection is not read, and has no
// start until a later Mark finds it there.
func TestRoundBasesOfflineComputer(t *testing.T) {
	opened := time.Now().UTC().Add(-time.Minute)
	reads := 0
	read := ends(map[string]string{"parent": "k1"}, &reads)
	var b RoundBases
	markOn(&b, nil, "todo", time.Time{}, opened, opened, func(string) bool { return false }, read, "parent")
	if _, r := roundOf(&b, nil, "todo", opened, opened, "parent")(session("parent"), "k2"); reads != 0 || r.known {
		t.Fatalf("an offline computer was read (%d) or its link has a start", reads)
	}
	mark(&b, nil, "todo", time.Time{}, opened, opened, read, "parent")
	if _, r := roundOf(&b, nil, "todo", opened, opened, "parent")(session("parent"), "k2"); reads != 1 || !r.Counts() {
		t.Fatalf("once connected, the link was not read (%d) or a new end does not count", reads)
	}
}

// TestRoundBasesOneWrite: a Mark writes once, whatever it forgets and reads; one with nothing to change writes nothing;
// the start of a link no longer linked goes with it.
func TestRoundBasesOneWrite(t *testing.T) {
	st := &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Minute)
	reads := 0
	read := ends(map[string]string{"a": "ka", "b": "kb", "c": "kc"}, &reads)
	var b RoundBases
	mark(&b, st, "todo", time.Time{}, opened, opened, read, "a", "b", "c")
	if n := st.puts.Load(); n != 1 {
		t.Fatalf("writes = %d after reading three links, want one", n)
	}
	mark(&b, st, "todo", time.Time{}, opened, opened, read, "a", "b", "c")
	if n := st.puts.Load(); n != 1 {
		t.Fatalf("writes = %d after a Mark with nothing to record, want still one", n)
	}
	mark(&b, st, "todo", time.Now().UTC(), opened, opened, read, "a", "b") // a judgment; "c" released
	if n := st.puts.Load(); n != 2 {
		t.Fatalf("writes = %d after a judgment's Mark, want two", n)
	}
	var after RoundBases
	if _, base := after.Of(context.Background(), st, "todo"); func() bool { _, _, ok := base(session("c")); return ok }() {
		t.Error("a released link kept its start")
	}
}

// TestRoundBasesKeep: what is kept of tasks no longer open goes, all at once; an open task's stays, for every one of
// its links, however many.
func TestRoundBasesKeep(t *testing.T) {
	ctx, st := context.Background(), &memoryRoundStore{}
	opened := time.Now().UTC().Add(-time.Minute)
	links := make([]string, 0, 5000)
	for i := range 5000 {
		links = append(links, fmt.Sprintf("s%d", i))
	}
	k1 := func(proto.Session) (string, bool) { return "k1", true }
	var b RoundBases
	for i := range 300 {
		mark(&b, st, fmt.Sprintf("closed%d", i), time.Time{}, opened, opened, k1, links[:1]...)
	}
	mark(&b, st, "open", time.Time{}, opened, opened, k1, links...)
	b.Keep(ctx, st, func(todo string) bool { return todo == "open" })
	var after RoundBases
	after.Load(ctx, st)
	if n := len(after.tasks); n != 1 {
		t.Fatalf("tasks kept = %d, want only the open one", n)
	}
	if got := len(after.tasks["open"].Links); got != 5000 {
		t.Fatalf("starts of the open task = %d, want all 5000 links", got)
	}
}

// TestRoundBasesConcurrencyWriteFailureAndGrowth: Marks of many tasks and links at once lose no start and read each
// link once; a read in flight as a new round opens does not stand for it; one write per Mark however many tasks are
// open, and Keep shrinks the row to the open ones; a write that fails is written again before a restart needs it.
func TestRoundBasesConcurrencyWriteFailureAndGrowth(t *testing.T) {
	ctx := context.Background()
	opened := time.Now().UTC().Add(-time.Minute)
	t.Run("concurrent_links_and_tasks_no_lost_update", func(t *testing.T) {
		st := &memoryRoundStore{}
		var reads atomic.Int64
		read := func(c proto.Session) (string, bool) { reads.Add(1); return "end_" + c.SessionID, true }
		var b RoundBases
		var wg sync.WaitGroup
		for ti := range 10 {
			todo := fmt.Sprintf("todo_%d", ti)
			links := make([]string, 0, 4)
			for li := range 4 {
				links = append(links, fmt.Sprintf("sess_%d_%d", ti, li))
			}
			for range 4 {
				wg.Go(func() { mark(&b, st, todo, time.Time{}, opened, opened, read, links...) })
			}
		}
		wg.Wait()
		if n := reads.Load(); n != 40 {
			t.Errorf("reads = %d, want each of the 40 links read once", n)
		}
		var after RoundBases
		for ti := range 10 {
			_, base := after.Of(ctx, st, fmt.Sprintf("todo_%d", ti))
			for li := range 4 {
				sid := fmt.Sprintf("sess_%d_%d", ti, li)
				if end, _, ok := base(session(sid)); !ok || end != "end_"+sid {
					t.Fatalf("lost start of %s: ok=%v end=%q", sid, ok, end)
				}
			}
		}
	})
	t.Run("open_fresh_vs_slow_mark_race", func(t *testing.T) {
		st := &memoryRoundStore{}
		started, release := make(chan struct{}), make(chan struct{})
		var b RoundBases
		var wg sync.WaitGroup
		wg.Go(func() {
			mark(&b, st, "todo", time.Time{}, opened, opened, func(proto.Session) (string, bool) {
				close(started)
				<-release
				return "k1", true
			}, "parent")
		})
		<-started
		review := time.Now().UTC().Add(time.Millisecond) // a new round opens while the read is in flight
		close(release)
		wg.Wait()
		if _, r := roundOf(&b, st, "todo", review, opened, "parent")(session("parent"), "k2"); r.known || r.Counts() {
			t.Fatalf("a read in flight as a new round opened stood for it: known=%v counts=%v", r.known, r.Counts())
		}
	})
	t.Run("growth_write_amplification_and_keep_cleanup", func(t *testing.T) {
		st := &memoryRoundStore{}
		var b RoundBases
		for i := range 200 {
			mark(&b, st, fmt.Sprintf("open_%d", i), time.Time{}, opened, opened,
				func(c proto.Session) (string, bool) { return "k_" + c.SessionID, true }, "p", "c1", "c2")
		}
		if n := st.puts.Load(); n != 200 {
			t.Fatalf("writes = %d, want one per Mark (200)", n)
		}
		b.Keep(ctx, st, func(todo string) bool {
			var n int
			_, _ = fmt.Sscanf(todo, "open_%d", &n)
			return n < 100 && n%2 == 1
		})
		var after RoundBases
		after.Load(ctx, st)
		if n := len(after.tasks); n != 50 {
			t.Fatalf("tasks kept after Keep = %d, want 50", n)
		}
	})
	t.Run("silent_write_failure_retried_before_restart", func(t *testing.T) {
		k1 := func(proto.Session) (string, bool) { return "k1", true }
		for name, retry := range map[string]func(b *RoundBases, st *memoryRoundStore){
			"next Mark": func(b *RoundBases, st *memoryRoundStore) {
				mark(b, st, "todo", time.Time{}, opened, opened, k1, "parent")
			},
			"sweep": func(b *RoundBases, st *memoryRoundStore) { b.Keep(ctx, st, func(string) bool { return true }) },
		} {
			st := &memoryRoundStore{}
			var b RoundBases
			st.fail.Store(1)
			mark(&b, st, "todo", time.Time{}, opened, opened, k1, "parent")
			retry(&b, st)
			var after RoundBases
			if _, r := roundOf(&after, st, "todo", opened, opened, "parent")(session("parent"), "k2"); !r.Counts() {
				t.Errorf("%s: a failed write was not written again: the start is lost after a restart", name)
			}
		}
	})
}
