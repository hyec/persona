package codexhistory_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexdesktop"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexhistory"
	"github.com/nwverse/persona/server/internal/sqlitecli"
	"github.com/nwverse/persona/server/internal/transcript"
)

// Migrated verbatim from node/codex_sqlite_test.go (Refs #41307, W13-5D).

const sqliteTestAppChat = "019a0000-0000-7000-8000-000000000001"

const sqliteTestAppSchema = `CREATE TABLE threads (id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL, created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL, source TEXT NOT NULL, cwd TEXT NOT NULL, title TEXT NOT NULL,
	archived INTEGER NOT NULL DEFAULT 0, updated_at_ms INTEGER, name TEXT, originator TEXT);`

func sqliteTestName() string {
	if runtime.GOOS == "windows" {
		return "sqlite3.exe"
	}
	return "sqlite3"
}

func sqlite3WithJSON(t *testing.T) string {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("no sqlite3 here: run these on a machine with sqlite3")
	}
	out, err := exec.Command(sqlite, "-json", ":memory:", "SELECT 1 AS n").CombinedOutput()
	if err != nil || !strings.Contains(string(out), `"n"`) {
		t.Skipf("sqlite3 at %s has no -json: %s", sqlite, strings.TrimSpace(string(out)))
	}
	return sqlite
}

func sqliteTestWriteApp(t *testing.T, sqlite, home, sql string) {
	t.Helper()
	p := filepath.Join(home, "state_5.sqlite")
	cmd := exec.Command(sqlite, p)
	cmd.Stdin = strings.NewReader(sql)
	sqlitecli.HideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v: %s", err, out)
	}
}

func sqliteTestAppRow(id, rollout, cwd, name string, updated time.Time, archived int) string {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	return fmt.Sprintf("INSERT INTO threads VALUES (%s, %s, 0, %d, 'vscode', %s, 'auto title', %d, %d, %s, 'Codex Desktop');",
		q(id), q(rollout), updated.Unix(), q(cwd), archived, updated.UnixMilli(), q(name))
}

type sqliteTestHistoryTurn struct {
	thread, id, status string
	ordinal            int
	items              [][2]string
}

func sqliteTestWriteHistory(t *testing.T, sqlite, home string, turns []sqliteTestHistoryTurn) {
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
	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	for i, turn := range turns {
		fmt.Fprintf(&b, "INSERT INTO thread_turns VALUES (%s, %s, %d, %s, NULL, NULL);",
			q(turn.thread), q(turn.id), turn.ordinal, q(turn.status))
		for j, it := range turn.items {
			fmt.Fprintf(&b, "INSERT INTO thread_items VALUES (%s, %s, 'i-%d-%d', %d, %d, %s, %s);",
				q(turn.thread), q(turn.id), i, j, j, base+int64(i*10+j)*1000, q(it[1]), q(it[0]))
		}
	}
	cmd := exec.Command(sqlite, filepath.Join(home, "thread_history_1.sqlite"))
	cmd.Stdin = strings.NewReader(b.String())
	sqlitecli.HideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 history: %v: %s", err, out)
	}
}

func sqliteTestUserItem(id, text string) [2]string {
	return [2]string{"userMessage", fmt.Sprintf(`{"type":"userMessage","id":%q,"content":[{"type":"text","text":%q}]}`, id, text)}
}

func sqliteTestAnswerItem(id, text string) [2]string {
	return [2]string{"agentMessage", fmt.Sprintf(`{"type":"agentMessage","id":%q,"text":%q,"phase":"final_answer"}`, id, text)}
}

func TestCodexSQLiteRespectsPathBeforeFallback(t *testing.T) {
	preferred, fallback := t.TempDir(), t.TempDir()
	for _, dir := range []string{preferred, fallback} {
		if err := os.WriteFile(filepath.Join(dir, sqliteTestName()), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", preferred)
	var resolver sqlitecli.Resolver
	path, err := resolver.Resolve([]string{fallback}, time.Now(), exec.LookPath)
	if err != nil || path != filepath.Join(preferred, sqliteTestName()) {
		t.Fatalf("SQLite = %q, %v; want PATH's executable", path, err)
	}
}

func TestCodexSQLiteFallbackDoesNotSearchRelativeDirectories(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(sqliteTestName(), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	var resolver sqlitecli.Resolver
	if path, err := resolver.Resolve([]string{"", ".", "not-an-absolute-folder"}, time.Now(), exec.LookPath); path != "" || !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("SQLite = %q, %v; a working-directory executable must not be used", path, err)
	}
}

// Exercise the real state and history queries with no SQLite on PATH. The fallback
// references the installed executable; all databases and messages are synthetic.
func TestCodexSQLiteFallbackReadsStateAndHistory(t *testing.T) {
	sqlite := sqlite3WithJSON(t)
	home := t.TempDir()
	project := t.TempDir()
	sqliteTestWriteApp(t, sqlite, home, sqliteTestAppSchema+sqliteTestAppRow(sqliteTestAppChat, "", project, "Fallback chat", time.Now(), 0))
	sqliteTestWriteHistory(t, sqlite, home, []sqliteTestHistoryTurn{{
		thread: sqliteTestAppChat, id: "turn-1", status: "completed", ordinal: 0,
		items: [][2]string{sqliteTestUserItem("u1", "Read the history"), sqliteTestAnswerItem("a1", "History is available.")},
	}})
	before := map[string][]byte{}
	for _, name := range []string{"state_5.sqlite", "thread_history_1.sqlite"} {
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		before[name] = b
	}
	bin := filepath.Join(t.TempDir(), "Installed Tools")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(bin, sqliteTestName())
	if runtime.GOOS == "windows" {
		executable, err := os.ReadFile(sqlite)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(installed, executable, 0o700); err != nil {
			t.Fatal(err)
		}
	} else if err := os.Symlink(sqlite, installed); err != nil {
		// Keep macOS system executables at their signed location while exercising fallback lookup.
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	var resolver sqlitecli.Resolver
	resolveProgram := func() (string, error) {
		return resolver.Resolve([]string{bin}, time.Now(), exec.LookPath)
	}
	rows, err := codexdesktop.ReadDiscoverableAppThreads(context.Background(), filepath.Join(home, "state_5.sqlite"), []string{sqliteTestAppChat}, resolveProgram)
	if err != nil || len(rows) != 1 || rows[sqliteTestAppChat].Title() != "Fallback chat" {
		t.Fatalf("state read: %v, %v", rows, err)
	}
	row := rows[sqliteTestAppChat]
	output := filepath.Join(t.TempDir(), "history.jsonl")
	if _, err := codexhistory.Write(context.Background(), filepath.Join(home, "thread_history_1.sqlite"), codexhistory.Thread{
		ID: row.ID(), RolloutPath: row.RolloutPath(), Cwd: row.Cwd(), Source: row.Source(),
		UpdatedAtMs: row.UpdatedAtMs(), IncludeRunning: row.Running(),
	}, output, codexhistory.Mark{Turn: -1}, false, codexhistory.WriteDeps{
		ResolveProgram: resolveProgram,
		ProjectItem:    transcript.ProjectCodexAppItem,
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(output)
	if err != nil || !strings.Contains(string(b), "Read the history") || !strings.Contains(string(b), "History is available.") {
		t.Fatalf("history read: %q, %v", b, err)
	}
	for name, want := range before {
		got, err := os.ReadFile(filepath.Join(home, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("reading changed source database %s: %v", name, err)
		}
	}
}
