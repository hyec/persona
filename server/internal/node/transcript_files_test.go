package node

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona/server/internal/node/agentexec"
)

// TestEvictFilesKeepsLiveAssistantProcs verifies live headless assistant procs are never evicted while exited procs
// and offline sessions follow LRU order, and all-live sessions still keep one resting transcript.
func TestEvictFilesKeepsLiveAssistantProcs(t *testing.T) {
	n, home := testNode(t)
	dir := filepath.Join(home, ".claude", "projects", "-work")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	id := func(i int) string { return fmt.Sprintf("22222222-3333-4444-5555-%012d", i) }
	const liveCount, extra = 3, 10
	total := maxFiles + extra
	for i := range total {
		writeCodexToolLines(t, filepath.Join(dir, id(i)+".jsonl"), 0, 1)
	}
	n.mu.Lock()
	for i := range liveCount {
		n.processes.Register(id(i), "", testProc(agentexec.ProcessStart{ID: agentexec.SessionID(id(i)), Agent: "claude"}))
	}
	n.processes.Register(id(liveCount), "", testProc(agentexec.ProcessStart{ID: agentexec.SessionID(id(liveCount)), Agent: "claude"}, alreadyEnded))
	n.mu.Unlock()
	for i := range total {
		if _, err := n.file(id(i)); err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
	}
	files := n.localTranscripts.Files()
	if files.Count() != maxFiles {
		t.Fatalf("kept %d parsed transcripts, want %d", files.Count(), maxFiles)
	}
	for i := range liveCount {
		if files.Get(id(i)) == nil {
			t.Fatalf("live headless assistant proc %s was evicted", id(i))
		}
	}
	for i := liveCount; i < liveCount+extra; i++ {
		if files.Get(id(i)) != nil {
			t.Fatalf("exited/oldest offline session %s (index %d) was not evicted", id(i), i)
		}
	}
	for i := liveCount + extra; i < total; i++ {
		if files.Get(id(i)) == nil {
			t.Fatalf("recent offline session %s (index %d) was evicted", id(i), i)
		}
	}
	t.Run("all_live_terminates", func(t *testing.T) {
		n2, home2 := testNode(t)
		dir2 := filepath.Join(home2, ".claude", "projects", "-work")
		if err := os.MkdirAll(dir2, 0o700); err != nil {
			t.Fatal(err)
		}
		liveTotal := maxFiles + 2
		for i := range liveTotal {
			sid := id(1000 + i)
			writeCodexToolLines(t, filepath.Join(dir2, sid+".jsonl"), 0, 1)
			n2.mu.Lock()
			n2.processes.Register(sid, "", testProc(agentexec.ProcessStart{ID: agentexec.SessionID(sid), Agent: "claude"}))
			n2.mu.Unlock()
			if _, err := n2.file(sid); err != nil {
				t.Fatalf("open live %d: %v", i, err)
			}
		}
		writeCodexToolLines(t, filepath.Join(dir2, id(2000)+".jsonl"), 0, 1)
		rest, _ := n2.file(id(2000))
		if again, _ := n2.file(id(2000)); n2.localTranscripts.Files().Count() != liveTotal+1 || rest == nil || again != rest {
			t.Fatalf("kept %d transcripts, want %d live and the one at rest", n2.localTranscripts.Files().Count(), liveTotal)
		}
	})
}
