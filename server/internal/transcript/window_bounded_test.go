package transcript

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// A rollout with no task_started inside the backtrack floor used to report ok=false from openWindow, after which
// refresh read and parsed the entire file. The degraded tail window starts mid-turn instead.
func TestColdOpenWithoutTurnStartUsesBoundedTail(t *testing.T) {
	old := windowBytes
	windowBytes = 64 << 10
	t.Cleanup(func() { windowBytes = old })

	lines := []string{codexTestSession}
	for i := 0; i < 400; i++ {
		text := fmt.Sprintf("answer %d ", i) + strings.Repeat("p", 24<<10)
		item := fmt.Sprintf(`{"type":"AgentMessage","id":"m%d","phase":"final_answer","content":[{"type":"Text","text":%q}]}`, i, text)
		lines = append(lines, codexTestItem(item))
	}
	path := filepath.Join(t.TempDir(), "rollout-2026-01-01T08-00-00-01a1.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := NewFile(path)
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if f.win == nil || f.base < len(lines)/2 {
		t.Fatalf("cold open parsed from line %d of %d (window %v); it fell back to the whole file", f.base, len(lines), f.win != nil)
	}
	if !itemsContainText(f.items, "answer 399") {
		t.Fatalf("the latest answer is missing from the tail: %s", codexItemShapes(f.items))
	}

	// conversation_read asks for whole turns. With no user question in this rollout, PageTurns must still stop at
	// its byte budget instead of finding a turn start at line 1 and parsing the whole rollout.
	baseBefore := f.base
	endBefore := f.win.lineStart(baseBefore+1, f.win.end)
	f.PageTurns(0, 2, 2000)
	if f.base == 0 {
		t.Fatal("PageTurns parsed all the way to line 1 instead of stopping at its bounded older window")
	}
	parsed := endBefore - f.win.lineStart(f.base+1, f.win.end)
	if parsed <= 0 || parsed > pageBudget() {
		t.Fatalf("PageTurns parsed %d bytes, want 1..%d", parsed, pageBudget())
	}
	seen := map[string]bool{}
	for _, it := range f.items {
		if it.ID != "" && seen[it.ID] {
			t.Fatalf("PageTurns duplicated item %s across the degraded boundary", it.ID)
		}
		seen[it.ID] = true
	}
}

// The line holding the window edge can itself be enormous (a tool result). Its beginning may be far before the tail
// window, so the degraded open skips that truncated line rather than allocating and parsing all of it.
func TestColdOpenSkipsOversizedLineAtWindowEdge(t *testing.T) {
	old := windowBytes
	windowBytes = 4 << 10
	t.Cleanup(func() { windowBytes = old })

	huge := strings.Repeat("x", 9<<20)
	lines := []string{
		fmt.Sprintf(`{"type":"user","uuid":"q0","timestamp":"2026-01-01T10:00:00Z","message":{"role":"user","content":%q}}`, huge),
	}
	for i := 1; i <= 20; i++ {
		lines = append(lines, fmt.Sprintf(`{"type":"assistant","timestamp":"2026-01-01T10:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"tail answer %d"}]}}`, i))
	}
	path := filepath.Join(t.TempDir(), "large.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := NewFile(path)
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if f.base == 0 {
		t.Fatal("cold open parsed the oversized first line from byte zero instead of the bounded tail")
	}
	if !itemsContainText(f.items, "tail answer 20") {
		t.Fatalf("the latest answer is missing: %+v", f.items)
	}
}

// A final line larger than the whole tail is left unparsed by the cold open, but not lost: an explicit page reads
// it through loadOlder and Full returns its complete text.
func TestOversizedLastLineCanBePagedBack(t *testing.T) {
	old := windowBytes
	windowBytes = 64 << 10
	t.Cleanup(func() { windowBytes = old })

	huge := strings.Repeat("z", 9<<20)
	lines := []string{
		`{"type":"user","uuid":"q0","timestamp":"2026-01-01T09:00:00Z","message":{"role":"user","content":"first"}}`,
		fmt.Sprintf(`{"type":"user","uuid":"q1","timestamp":"2026-01-01T10:00:00Z","message":{"role":"user","content":%q}}`, huge),
	}
	path := filepath.Join(t.TempDir(), "large-last.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := NewFile(path)
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if f.base != 2 || len(f.items) != 0 {
		t.Fatalf("the skipped last line should remain unparsed at base 2, got base=%d items=%d", f.base, len(f.items))
	}
	items, _, _ := f.Page(0, 10)
	if len(items) != 1 {
		t.Fatalf("paging back did not parse the last line: %+v", items)
	}
	full, err := f.Full(items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Text) < pageTextLen || !strings.HasPrefix(full.Text, "zzzz") {
		t.Fatalf("Full did not reread the giant line: %d bytes starting %.40q", len(full.Text), full.Text)
	}
}

// A file with no newline yet has zero complete lines; skipping its still-written prefix must not count it as a
// parsed line, or the next appended line gets the wrong sequence number.
func TestGiantIncompleteLineKeepsCompleteLineCountAtZero(t *testing.T) {
	old := windowBytes
	windowBytes = 4 << 10
	t.Cleanup(func() { windowBytes = old })

	path := filepath.Join(t.TempDir(), "incomplete.jsonl")
	data := []byte(strings.Repeat("q", 9<<20))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f := NewFile(path)
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if f.lines != 0 || f.base != 0 || f.offset != int64(len(data)) {
		t.Fatalf("incomplete line: lines=%d base=%d offset=%d, want 0, 0, %d", f.lines, f.base, f.offset, len(data))
	}
}

func itemsContainText(items []proto.Item, text string) bool {
	for _, it := range items {
		if strings.Contains(it.Text, text) {
			return true
		}
	}
	return false
}
