package codexhistory_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexhistory"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/sqlitecli"
	"github.com/nwverse/persona/server/internal/transcript"
)

func plainRolloutOpener(f *os.File) (io.Reader, func(), error) {
	return f, func() {}, nil
}

func testWriteDeps(sqlite string) codexhistory.WriteDeps {
	return codexhistory.WriteDeps{
		ResolveProgram: func() (string, error) { return sqlite, nil },
		OpenRollout:    plainRolloutOpener,
		ProjectItem:    transcript.ProjectCodexAppItem,
	}
}

type runningHistoryItem struct {
	id      string
	ordinal int
	ms      int64
	kind    string
	raw     string
}

type runningHistoryTurn struct {
	thread  string
	id      string
	status  string
	ordinal int
	errJSON string
	items   []runningHistoryItem
}

func writeRunningHistoryDB(t *testing.T, sqlite, home string, turns []runningHistoryTurn) string {
	t.Helper()
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	var b strings.Builder
	b.WriteString(`CREATE TABLE IF NOT EXISTS thread_turns (thread_id TEXT NOT NULL, turn_id TEXT NOT NULL,
		rollout_ordinal INTEGER NOT NULL, status TEXT NOT NULL, duration_ms INTEGER, error_json TEXT,
		PRIMARY KEY (thread_id, turn_id));
		CREATE TABLE IF NOT EXISTS thread_items (thread_id TEXT NOT NULL, turn_id TEXT NOT NULL, item_id TEXT NOT NULL,
		rollout_ordinal INTEGER NOT NULL, created_at_ms INTEGER NOT NULL, item_json TEXT NOT NULL, item_type TEXT NOT NULL,
		PRIMARY KEY (thread_id, turn_id, item_id));
		DELETE FROM thread_turns; DELETE FROM thread_items;`)
	for _, turn := range turns {
		errCol := "NULL"
		if turn.errJSON != "" {
			errCol = q(turn.errJSON)
		}
		fmt.Fprintf(&b, "INSERT INTO thread_turns VALUES (%s, %s, %d, %s, NULL, %s);",
			q(turn.thread), q(turn.id), turn.ordinal, q(turn.status), errCol)
		for _, it := range turn.items {
			fmt.Fprintf(&b, "INSERT INTO thread_items VALUES (%s, %s, %s, %d, %d, %s, %s);",
				q(turn.thread), q(turn.id), q(it.id), it.ordinal, it.ms, q(it.raw), q(it.kind))
		}
	}
	db := filepath.Join(home, "thread_history_1.sqlite")
	cmd := exec.Command(sqlite, db)
	cmd.Stdin = strings.NewReader(b.String())
	sqlitecli.HideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v: %s", err, out)
	}
	return db
}

func commandItem(id, cmd, out string, exitCode int, status string) (string, string) {
	return "commandExecution", fmt.Sprintf(
		`{"type":"commandExecution","id":%q,"command":%q,"aggregatedOutput":%q,"exitCode":%d,"status":%q}`,
		id, cmd, out, exitCode, status,
	)
}

func parseTranscriptSummary(t *testing.T, path string) ([]proto.Item, string) {
	t.Helper()
	f := transcript.NewFile(path)
	items, err := f.Refresh()
	if err != nil {
		t.Fatalf("refresh %s: %v", path, err)
	}
	var lines []string
	for _, it := range items {
		lines = append(lines, fmt.Sprintf("%s:%s:%s:%s", it.Role, it.Kind, it.ToolName, it.Text))
	}
	return items, strings.Join(lines, "\n")
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestSegmentsFailsClosedForMissingContinuation(t *testing.T) {
	home := t.TempDir()
	const baseID = "019a0000-0000-7000-8000-000000000010"
	const segID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	missingSeg := filepath.Join(home, "sessions", "2026", "12", "26",
		"rollout-2026-12-26T00-00-00-"+baseID+"_"+segID+".jsonl")
	_, err := codexhistory.Segments(home, codexhistory.Thread{
		ID:          baseID,
		Paginated:   true,
		RolloutPath: missingSeg,
	}, plainRolloutOpener)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing continuation returned err=%v, want os.ErrNotExist (must not fall back to untruncated base)", err)
	}

	// Plain non-continuation missing rollout keeps the existing fallback for App-only chats.
	missingPlain := filepath.Join(home, "sessions", "2026", "12", "26",
		"rollout-2026-12-26T00-00-00-"+baseID+".jsonl")
	segs, err := codexhistory.Segments(home, codexhistory.Thread{
		ID:          baseID,
		Paginated:   true,
		RolloutPath: missingPlain,
	}, plainRolloutOpener)
	if err != nil || len(segs) != 1 || segs[0].ID != baseID {
		t.Fatalf("missing plain rollout = %+v, %v; want single base segment", segs, err)
	}
}

func TestWriteOpenTurnAppendsAndClosesInPlace(t *testing.T) {
	sqlite := sqlite3WithJSON(t)
	home := t.TempDir()
	const baseID = "019a0000-0000-7000-8000-000000000020"
	const segID = "bbbbbbbb-cccc-dddd-eeee-ffffffffffff"
	segPath := filepath.Join(home, "sessions", "2026", "12", "26",
		"rollout-2026-12-26T00-00-00-"+baseID+"_"+segID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(segPath), 0o700); err != nil {
		t.Fatal(err)
	}
	header := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"history_base":{"thread_id":%q,"end_ordinal_exclusive":1}}}`+"\n", baseID, baseID)
	if err := os.WriteFile(segPath, []byte(header), 0o600); err != nil {
		t.Fatal(err)
	}
	baseMs := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC).UnixMilli()
	u0 := sqliteTestUserItem("u0", "Earlier question")
	a0 := sqliteTestAnswerItem("a0", "Earlier answer")
	u1 := sqliteTestUserItem("u1", "Start the long task")
	a1 := sqliteTestAnswerItem("a1", "Step one complete")
	cmdKind, cmdRaw := commandItem("c1", "go test ./...", "ok", 0, "completed")
	u2 := sqliteTestUserItem("u2", "Mid-turn follow-up")
	a2 := sqliteTestAnswerItem("a2", "All steps finished")

	turns := []runningHistoryTurn{
		{
			thread: baseID, id: "t0", status: "completed", ordinal: 0,
			items: []runningHistoryItem{
				{id: "u0", ordinal: 0, ms: baseMs, kind: u0[0], raw: u0[1]},
				{id: "a0", ordinal: 1, ms: baseMs + 1000, kind: a0[0], raw: a0[1]},
			},
		},
		{
			thread: baseID, id: "abandoned", status: "completed", ordinal: 1,
			items: []runningHistoryItem{
				{id: "ab", ordinal: 0, ms: baseMs + 2000, kind: a0[0], raw: sqliteTestAnswerItem("ab", "Abandoned reply")[1]},
			},
		},
		{
			thread: segID, id: "t1", status: "inProgress", ordinal: 2,
			items: []runningHistoryItem{
				{id: "u1", ordinal: 0, ms: baseMs + 3000, kind: u1[0], raw: u1[1]},
				{id: "a1", ordinal: 1, ms: baseMs + 4000, kind: a1[0], raw: a1[1]},
			},
		},
	}
	db := writeRunningHistoryDB(t, sqlite, home, turns)
	out := filepath.Join(t.TempDir(), "projected.jsonl")
	thread := codexhistory.Thread{
		ID: baseID, Paginated: true, RolloutPath: segPath, Cwd: home,
		Source: "vscode", UpdatedAtMs: baseMs + 4000, IncludeRunning: true,
	}
	deps := testWriteDeps(sqlite)

	// 1. Initial full write projects the running turn without task_complete.
	res, err := codexhistory.Write(context.Background(), db, thread, out, codexhistory.Mark{Turn: -1}, false, deps)
	if err != nil {
		t.Fatalf("initial write: %v", err)
	}
	if !res.Open || res.ItemCount != 2 || res.ItemOrd != 1 || res.ItemHash == "" {
		t.Fatalf("unexpected open mark result: %+v", res)
	}
	st1 := mustStat(t, out)
	raw1, _ := os.ReadFile(out)
	if strings.Count(string(raw1), `"type":"task_complete"`) != 1 {
		t.Fatalf("want 1 task_complete (for t0 only), got %d:\n%s", strings.Count(string(raw1), `"type":"task_complete"`), raw1)
	}
	_, text1 := parseTranscriptSummary(t, out)
	if !strings.Contains(text1, "Start the long task") || !strings.Contains(text1, "Step one complete") || strings.Contains(text1, "Abandoned reply") {
		t.Fatalf("initial transcript = %s", text1)
	}
	mark := codexhistory.MarkFromResult(res, thread.UpdatedAtMs, "h1", st1.Size(), segPath)

	// 2. Re-polling with no new items writes 0 bytes and preserves inode/size.
	res, err = codexhistory.Write(context.Background(), db, thread, out, mark, true, deps)
	if err != nil {
		t.Fatalf("no-op open-turn grow: %v", err)
	}
	stNoop := mustStat(t, out)
	if !os.SameFile(st1, stNoop) || stNoop.Size() != st1.Size() {
		t.Fatalf("no-op grow mutated file: size %d -> %d, same=%v", st1.Size(), stNoop.Size(), os.SameFile(st1, stNoop))
	}
	mark = codexhistory.MarkFromResult(res, thread.UpdatedAtMs, "h2", stNoop.Size(), segPath)

	// 3. Append completed command + mid-turn userMessage + second assistant reply in place (same inode).
	turns[2].items = append(turns[2].items,
		runningHistoryItem{id: "c1", ordinal: 2, ms: baseMs + 5000, kind: cmdKind, raw: cmdRaw},
		runningHistoryItem{id: "u2", ordinal: 3, ms: baseMs + 6000, kind: u2[0], raw: u2[1]},
		runningHistoryItem{id: "a2", ordinal: 4, ms: baseMs + 7000, kind: a2[0], raw: a2[1]},
	)
	writeRunningHistoryDB(t, sqlite, home, turns)
	res, err = codexhistory.Write(context.Background(), db, thread, out, mark, true, deps)
	if err != nil {
		t.Fatalf("incremental open-turn append: %v", err)
	}
	st2 := mustStat(t, out)
	if !os.SameFile(st1, st2) {
		t.Fatal("open-turn append replaced file inode instead of appending in place")
	}
	if st2.Size() <= st1.Size() {
		t.Fatalf("file did not grow on open-turn append: %d -> %d", st1.Size(), st2.Size())
	}
	if !res.Open || res.ItemCount != 5 || res.ItemOrd != 4 {
		t.Fatalf("unexpected result after append: %+v", res)
	}
	_, text2 := parseTranscriptSummary(t, out)
	if !strings.Contains(text2, "Bash") || !strings.Contains(text2, "Mid-turn follow-up") || !strings.Contains(text2, "All steps finished") {
		t.Fatalf("appended transcript missing new open-turn items:\n%s", text2)
	}
	if strings.Count(text2, "Start the long task") != 1 || strings.Count(text2, "Step one complete") != 1 {
		t.Fatalf("prefix items duplicated:\n%s", text2)
	}
	mark = codexhistory.MarkFromResult(res, thread.UpdatedAtMs, "h3", st2.Size(), segPath)

	// 4. Completing the open turn appends task_complete in place (same inode) and clears Open.
	a3 := sqliteTestAnswerItem("a3", "Final summary")
	turns[2].status = "completed"
	turns[2].items = append(turns[2].items, runningHistoryItem{id: "a3", ordinal: 5, ms: baseMs + 8000, kind: a3[0], raw: a3[1]})
	writeRunningHistoryDB(t, sqlite, home, turns)
	res, err = codexhistory.Write(context.Background(), db, thread, out, mark, true, deps)
	if err != nil {
		t.Fatalf("closing open turn in place: %v", err)
	}
	st3 := mustStat(t, out)
	if !os.SameFile(st1, st3) {
		t.Fatal("closing open turn replaced file inode instead of appending in place")
	}
	if res.Open || res.Status != "completed" || res.ItemCount != 0 || res.ItemHash != "" {
		t.Fatalf("closed mark should clear open fields: %+v", res)
	}
	raw3, _ := os.ReadFile(out)
	if strings.Count(string(raw3), `"type":"task_started"`) != 2 || strings.Count(string(raw3), `"type":"task_complete"`) != 2 {
		t.Fatalf("unexpected task_started/task_complete counts:\n%s", raw3)
	}
	_, text3 := parseTranscriptSummary(t, out)
	if !strings.Contains(text3, "Final summary") || strings.Count(text3, "Mid-turn follow-up") != 1 {
		t.Fatalf("completed transcript = %s", text3)
	}
}

func TestWriteOpenTurnPrefixMismatchReturnsErrChangedWithoutWriting(t *testing.T) {
	sqlite := sqlite3WithJSON(t)
	baseMs := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC).UnixMilli()
	const threadID = "019a0000-0000-7000-8000-000000000030"
	u1 := sqliteTestUserItem("u1", "Check build")
	a1 := sqliteTestAnswerItem("a1", "Initial reply")
	inProgKind, inProgRaw := commandItem("c0", "make test", "", 0, "inProgress")
	doneKind, doneRaw := commandItem("c0", "make test", "ok", 0, "completed")
	a2 := sqliteTestAnswerItem("a2", "Extra tail")

	cases := []struct {
		name   string
		mutate func(turns []runningHistoryTurn) []runningHistoryTurn
		want   string
		absent string
	}{
		{
			name: "in-place text edit",
			mutate: func(turns []runningHistoryTurn) []runningHistoryTurn {
				turns[0].items[2].raw = sqliteTestAnswerItem("a1", "Edited reply")[1]
				turns[0].items = append(turns[0].items, runningHistoryItem{id: "a2", ordinal: 3, ms: baseMs + 4000, kind: a2[0], raw: a2[1]})
				return turns
			},
			want:   "Edited reply",
			absent: "Initial reply",
		},
		{
			name: "late-completing earlier item",
			mutate: func(turns []runningHistoryTurn) []runningHistoryTurn {
				// Ordinal 1 was status:inProgress (omitted on pass 1) and now completes before ordinal 2.
				turns[0].items[1].kind, turns[0].items[1].raw = doneKind, doneRaw
				return turns
			},
			want: "Bash",
		},
		{
			name: "deleted earlier item",
			mutate: func(turns []runningHistoryTurn) []runningHistoryTurn {
				turns[0].items = []runningHistoryItem{turns[0].items[0]}
				return turns
			},
			want:   "Check build",
			absent: "Initial reply",
		},
		{
			name: "turn rolled back to different turn id",
			mutate: func(turns []runningHistoryTurn) []runningHistoryTurn {
				turns[0].id = "t0-replaced"
				turns[0].items = []runningHistoryItem{
					{id: "u1b", ordinal: 0, ms: baseMs + 5000, kind: u1[0], raw: sqliteTestUserItem("u1b", "Asked differently")[1]},
				}
				return turns
			},
			want:   "Asked differently",
			absent: "Initial reply",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			turns := []runningHistoryTurn{{
				thread: threadID, id: "t0", status: "inProgress", ordinal: 0,
				items: []runningHistoryItem{
					{id: "u1", ordinal: 0, ms: baseMs, kind: u1[0], raw: u1[1]},
					{id: "c0", ordinal: 1, ms: baseMs + 1000, kind: inProgKind, raw: inProgRaw},
					{id: "a1", ordinal: 2, ms: baseMs + 2000, kind: a1[0], raw: a1[1]},
				},
			}}
			db := writeRunningHistoryDB(t, sqlite, home, turns)
			out := filepath.Join(t.TempDir(), "projected.jsonl")
			thread := codexhistory.Thread{
				ID: threadID, Paginated: true, Cwd: home, Source: "vscode",
				UpdatedAtMs: baseMs + 2000, IncludeRunning: true,
			}
			deps := testWriteDeps(sqlite)
			res, err := codexhistory.Write(context.Background(), db, thread, out, codexhistory.Mark{Turn: -1}, false, deps)
			if err != nil {
				t.Fatalf("initial write: %v", err)
			}
			beforeBytes, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			mark := codexhistory.MarkFromResult(res, thread.UpdatedAtMs, "h1", int64(len(beforeBytes)), "")

			turns = tc.mutate(turns)
			writeRunningHistoryDB(t, sqlite, home, turns)
			if _, err := codexhistory.Write(context.Background(), db, thread, out, mark, true, deps); !errors.Is(err, codexhistory.ErrChanged) {
				t.Fatalf("expected ErrChanged, got %v", err)
			}
			// Must not have appended partial bytes before returning ErrChanged.
			afterErrBytes, _ := os.ReadFile(out)
			if string(afterErrBytes) != string(beforeBytes) {
				t.Fatalf("file was modified before returning ErrChanged: %d -> %d bytes", len(beforeBytes), len(afterErrBytes))
			}

			// Full rebuild recovers cleanly.
			if _, err := codexhistory.Write(context.Background(), db, thread, out, codexhistory.Mark{Turn: -1}, false, deps); err != nil {
				t.Fatalf("full rebuild: %v", err)
			}
			_, text := parseTranscriptSummary(t, out)
			if !strings.Contains(text, tc.want) || (tc.absent != "" && strings.Contains(text, tc.absent)) {
				t.Fatalf("rebuilt transcript = %s", text)
			}
		})
	}
}

func TestWriteOpenTurnFollowedByNextTurnAndLatePredecessorSettlement(t *testing.T) {
	sqlite := sqlite3WithJSON(t)
	home := t.TempDir()
	const threadID = "019a0000-0000-7000-8000-000000000040"
	baseMs := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC).UnixMilli()
	u0 := sqliteTestUserItem("u0", "First running turn")
	u1 := sqliteTestUserItem("u1", "Second running turn")
	a0 := sqliteTestAnswerItem("a0", "Late first answer")

	turns := []runningHistoryTurn{{
		thread: threadID, id: "t0", status: "inProgress", ordinal: 0,
		items: []runningHistoryItem{{id: "u0", ordinal: 0, ms: baseMs, kind: u0[0], raw: u0[1]}},
	}}
	db := writeRunningHistoryDB(t, sqlite, home, turns)
	out := filepath.Join(t.TempDir(), "projected.jsonl")
	thread := codexhistory.Thread{
		ID: threadID, Paginated: true, Cwd: home, Source: "vscode",
		UpdatedAtMs: baseMs, IncludeRunning: true,
	}
	deps := testWriteDeps(sqlite)

	res, err := codexhistory.Write(context.Background(), db, thread, out, codexhistory.Mark{Turn: -1}, false, deps)
	if err != nil {
		t.Fatal(err)
	}
	st1 := mustStat(t, out)
	mark := codexhistory.MarkFromResult(res, thread.UpdatedAtMs, "h1", st1.Size(), "")

	// A second turn starts while t0 stays inProgress: t0 closes as turn_aborted in place and t1 opens.
	turns = append(turns, runningHistoryTurn{
		thread: threadID, id: "t1", status: "inProgress", ordinal: 1,
		items: []runningHistoryItem{{id: "u1", ordinal: 0, ms: baseMs + 2000, kind: u1[0], raw: u1[1]}},
	})
	writeRunningHistoryDB(t, sqlite, home, turns)
	res, err = codexhistory.Write(context.Background(), db, thread, out, mark, true, deps)
	if err != nil {
		t.Fatalf("grow into t1: %v", err)
	}
	st2 := mustStat(t, out)
	if !os.SameFile(st1, st2) {
		t.Fatal("closing t0 as aborted and opening t1 did not append in place")
	}
	if !res.Open || res.Turn != 1 || res.PrevTurnID != "t0" || res.PrevStatus != "inProgress" {
		t.Fatalf("expected unsettled predecessor recorded on mark: %+v", res)
	}
	raw2, _ := os.ReadFile(out)
	if strings.Count(string(raw2), `"type":"task_started"`) != 2 || strings.Count(string(raw2), `"type":"turn_aborted"`) != 1 {
		t.Fatalf("unexpected events after t1 start:\n%s", raw2)
	}
	mark = codexhistory.MarkFromResult(res, thread.UpdatedAtMs, "h2", st2.Size(), "")

	// Later t0 settles to completed: grow detects PrevStatus change and returns ErrChanged for rebuild.
	turns[0].status = "completed"
	turns[0].items = append(turns[0].items, runningHistoryItem{id: "a0", ordinal: 1, ms: baseMs + 1000, kind: a0[0], raw: a0[1]})
	writeRunningHistoryDB(t, sqlite, home, turns)
	if _, err := codexhistory.Write(context.Background(), db, thread, out, mark, true, deps); !errors.Is(err, codexhistory.ErrChanged) {
		t.Fatalf("late predecessor settlement returned %v, want ErrChanged", err)
	}
	if _, err := codexhistory.Write(context.Background(), db, thread, out, codexhistory.Mark{Turn: -1}, false, deps); err != nil {
		t.Fatal(err)
	}
	_, text := parseTranscriptSummary(t, out)
	if !strings.Contains(text, "Late first answer") || strings.Contains(text, transcript.InterruptedNotice) || !strings.Contains(text, "Second running turn") {
		t.Fatalf("rebuilt transcript after late settlement = %s", text)
	}
}

func TestWriteEmptyOpenTurnAndZeroTimestampInheritance(t *testing.T) {
	sqlite := sqlite3WithJSON(t)
	home := t.TempDir()
	const threadID = "019a0000-0000-7000-8000-000000000050"
	t0Ms := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC).UnixMilli()
	u0 := sqliteTestUserItem("u0", "First item with zero ms")
	a0 := sqliteTestAnswerItem("a0", "Second item with zero ms")

	// Start with an empty inProgress turn (0 items).
	turns := []runningHistoryTurn{{thread: threadID, id: "t0", status: "inProgress", ordinal: 0}}
	db := writeRunningHistoryDB(t, sqlite, home, turns)
	out := filepath.Join(t.TempDir(), "projected.jsonl")
	thread := codexhistory.Thread{
		ID: threadID, Paginated: true, Cwd: home, Source: "vscode",
		UpdatedAtMs: t0Ms, IncludeRunning: true,
	}
	deps := testWriteDeps(sqlite)

	res, err := codexhistory.Write(context.Background(), db, thread, out, codexhistory.Mark{Turn: -1}, false, deps)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Open || res.ItemCount != 0 || res.TurnAtMs != t0Ms {
		t.Fatalf("empty open turn result = %+v", res)
	}
	st1 := mustStat(t, out)
	mark := codexhistory.MarkFromResult(res, thread.UpdatedAtMs, "h1", st1.Size(), "")

	// Advance UpdatedAtMs and insert ordinal 0 with created_at_ms = 0: must append in place using TurnAtMs.
	thread.UpdatedAtMs = t0Ms + 60_000
	turns[0].items = []runningHistoryItem{{id: "u0", ordinal: 0, ms: 0, kind: u0[0], raw: u0[1]}}
	writeRunningHistoryDB(t, sqlite, home, turns)
	res, err = codexhistory.Write(context.Background(), db, thread, out, mark, true, deps)
	if err != nil {
		t.Fatalf("append ordinal 0 after empty open turn: %v", err)
	}
	st2 := mustStat(t, out)
	if !os.SameFile(st1, st2) || res.ItemCount != 1 || res.ItemOrd != 0 {
		t.Fatalf("unexpected result after first item: same=%v, res=%+v", os.SameFile(st1, st2), res)
	}
	mark = codexhistory.MarkFromResult(res, thread.UpdatedAtMs, "h2", st2.Size(), "")

	// Advance UpdatedAtMs again and add ordinal 1 with created_at_ms = 0: prefix hash must still match!
	thread.UpdatedAtMs = t0Ms + 120_000
	turns[0].items = append(turns[0].items, runningHistoryItem{id: "a0", ordinal: 1, ms: 0, kind: a0[0], raw: a0[1]})
	writeRunningHistoryDB(t, sqlite, home, turns)
	res, err = codexhistory.Write(context.Background(), db, thread, out, mark, true, deps)
	if err != nil {
		t.Fatalf("second zero-ms append should match prefix despite UpdatedAtMs change: %v", err)
	}
	st3 := mustStat(t, out)
	if !os.SameFile(st1, st3) || res.ItemCount != 2 {
		t.Fatalf("second zero-ms append did not stay in place: same=%v, res=%+v", os.SameFile(st1, st3), res)
	}
	_, text := parseTranscriptSummary(t, out)
	if !strings.Contains(text, "First item with zero ms") || !strings.Contains(text, "Second item with zero ms") {
		t.Fatalf("transcript = %s", text)
	}
}
