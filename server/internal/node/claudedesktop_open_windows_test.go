//go:build !node_shard || node_claude

package node

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/claude/desktop"
)

// Exercise the Windows directory discovery, app opener and authenticated pipe as one send to the original session.
func TestSendThroughClaudeDesktopWindows(t *testing.T) {
	n, home := testNode(t)
	n.metas, n.bgScans = map[string]quickMeta{}, map[string]*bgScan{}
	noPaneEnv(t)
	shortPeerWait(t, 3*time.Second)
	const id = "eeeeeeee-0000-4000-8000-000000000031"
	app := filepath.Join(home, "AppData", "Local", "Claude-3p")
	writeDesktopEntry(t, app, id, id, false, nil, "")
	dir := filepath.Join(home, ".claude", "projects", "test-project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"user","message":{"role":"user","content":"hello"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.localTranscripts.Paths().SetNow(id, path)
	inbox := newFakeInbox(t, path)
	opened := 0
	t.Cleanup(desktop.OverrideOpenLinkForTest(func(_ context.Context, link string) error {
		if link != "claude://claude.ai/epitaxy/local_"+id {
			t.Fatalf("opened %q", link)
		}
		opened++
		writeOutsideClaude(t, home, id, "claude-desktop-3p", "idle", inbox, nil)
		return nil
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	handled, err := n.sendThroughDesktopApp(ctx, id, "continue this conversation", nil)
	if !handled || err != nil || opened != 1 || len(inbox.users()) != 1 {
		t.Fatalf("send handled=%v err=%v opens=%d messages=%d", handled, err, opened, len(inbox.users()))
	}
}
