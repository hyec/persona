//go:build !node_shard || node_claude

package node

import (
	"github.com/nwverse/persona/server/internal/node/agentexec/claude"

	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/host"
	"github.com/nwverse/persona/server/internal/localpath"
	"github.com/nwverse/persona/server/internal/node/sessionexec/panes"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestSessionListIdleClaudeSharesListPass(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home := t.TempDir()
	usageTempRootsAre(t, home)
	n := &Node{
		home: home, dir: t.TempDir(), panes: panes.SeededForTest(nil, map[string]host.Agent{}, nil),
		metas: map[string]quickMeta{}, bgScans: map[string]*bgScan{}, panePIDs: map[string]panePID{},
		modes: map[string]sessionModes{}, driving: map[string]bool{},
		hooks: newHookTurns(), runtimes: newRuntimeRegistry(), state: &stateFile{Sessions: map[string]sessionState{}},
	}
	testSetScan(n, func() map[int]claude.ProcEnv { return nil })
	var roots []string
	byPID := map[int]string{}
	for i := range 6 {
		r := filepath.Join(home, "cfg-"+strconv.Itoa(i))
		if err := os.MkdirAll(filepath.Join(r, "projects", "-p"), 0o700); err != nil {
			t.Fatal(err)
		}
		roots, byPID[2000+i] = append(roots, r), r
		sid := "11111111-1111-4111-8111-00000000000" + strconv.Itoa(i)
		seedLiveAgent(n, sid, host.Agent{PaneID: "herdr:p" + strconv.Itoa(i), Agent: "claude", AgentStatus: proto.StatusIdle, Cwd: r})
	}
	testSeedFound(n, roots)
	testSeedByPID(n, byPID)

	_ = n.sessionListIn(context.Background(), false, n.newPollRound()) // warm offline cache
	var probes atomic.Int64
	n.dirProbes.SetEval(func(d string) (string, bool) { probes.Add(1); return localpath.ProbeDirectory(d) })
	n.projectGlobs.Store(0)
	_ = n.sessionListIn(context.Background(), false, n.newPollRound())
	if got := n.projectGlobs.Load(); got != 0 || probes.Load() > 16 {
		t.Fatalf("warm sessionListIn projectGlobs=%d probes=%d, want 0 and <=16", got, probes.Load())
	}
}

func TestClaudeSessionFileIndexAndSessionOfPIDCache(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	usageTempRootsAre(t, filepath.Join(t.TempDir(), "unused-temp"))
	root := filepath.Join(t.TempDir(), "cfg")
	old := time.Now().Add(-10 * time.Second)
	sf := writeFanoutSession(t, root, 4444, "sess-4444", old)
	_ = os.Chtimes(filepath.Dir(sf), old, old)
	n, _ := fanoutTestNode(t, root)
	if got := n.sessionOfPID("herdr:p1", 4444); got != "sess-4444" {
		t.Fatalf("sessionOfPID = %q, want sess-4444", got)
	}
	if got := n.claudeDirsOwner().SessionFile(999999); got != filepath.Join(n.claudeDirsOwner().DefaultDir(), "sessions", "999999.json") {
		t.Fatalf("unknown pid fallback = %q", got)
	}
}
