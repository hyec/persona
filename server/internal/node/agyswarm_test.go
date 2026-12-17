package node

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// A worker of a Swarm still works after its coordinator's turn (#34430): the coordinator's row keeps it as background
// work, in a pane and from the companion alike, until it waits on the board or its agy is gone.
func TestAgySwarmWorkersKeepTheirCoordinatorAtWork(t *testing.T) {
	const companionRow, tail = "agy-" + agyTestID, agyTestID + "/swarm/"
	build := []agySwarmWorker{{Name: "build", State: "working"}, {Name: "review", State: "waiting"}}
	for _, c := range []struct {
		name, build, review string // the workers' wake modes, "" for no Swarm
		status, report      string // the companion's row and its agy_acp_active, "" for a pane
		lock                agyLockState
		workers             []agySwarmWorker
		working             []proto.BackgroundTaskID
	}{
		{name: "pane without a Swarm"},
		{name: "pane, one works", build: "working", review: "mentions", workers: build, working: []proto.BackgroundTaskID{tail + "build"}},
		{name: "pane, all wait", build: "all", review: "mentions", workers: []agySwarmWorker{{Name: "build", State: "waiting"}, build[1]}},
		{name: "companion runs it", build: "working", review: "mentions", status: "done", report: "true", working: []proto.BackgroundTaskID{tail + "build"}},
		{name: "companion, all wait", build: "all", review: "mentions", status: "done", report: "true"},
		{name: "companion's agy exited", build: "working", review: "mentions", status: "done", report: "false", lock: agyLockMissing},
		{name: "a terminal runs it", build: "working", review: "mentions", status: "idle", report: "false", lock: agyLockHeld, working: []proto.BackgroundTaskID{tail + "build"}},
		{name: "companion stopped it", build: "working", review: "mentions", status: "offline", report: "true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n, herdr, home := herdrNode(t)
			t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
			withAgyLockSweep(t, c.lock, nil)
			withAgyPresenceHooks(t, func(string) agyLockState { return c.lock }, nil)
			agyTestFile(t, n.agyDataRoot(), agyTestID, `{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","content":"Start"}`+"\n")
			row := agyTestRow
			if c.status == "" {
				seedAgents(t, n, herdr, agyTestAgent(agyTestPane, home, agyTestID))
			} else {
				row = companionRow
				(&RuntimeHost{reg: n.runtimes}).event(newAgyCompanion(n), "runtime.sessions", fmt.Appendf(nil,
					`{"sessions":[{"session_id":%q,"cwd":%q,"status":%q,"agy_acp_active":%s}]}`, row, home, c.status, c.report))
			}
			if c.build != "" {
				path := filepath.Join(n.agyDataRoot(), "brain", agyTestID, agySwarmMembersPath)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				agyTestWrite(t, path, fmt.Sprintf(`{"members":{"parent":{"role":"coordinator","phase":"RUNNING","wake_mode":"working"},
					"build":{"role":"worker","phase":"RUNNING","wake_mode":%q},"review":{"role":"worker","phase":"RUNNING","wake_mode":%q}}}`, c.build, c.review))
			}
			var working []proto.BackgroundTaskID
			for _, task := range listed(t, n)[row].Background {
				working = append(working, task.ID)
			}
			if !slices.Equal(working, c.working) || c.status == "done" && n.agySwarmWorks(row) != (len(c.working) > 0) {
				t.Fatalf("background work = %v, want %v", working, c.working)
			}
			if c.status == "" {
				info := agyTestCall(t, n, "session.info", row, nil).(map[string]any)
				if got, _ := info["swarm_workers"].([]agySwarmWorker); !slices.Equal(got, c.workers) {
					t.Fatalf("swarm workers = %+v, want %+v", got, c.workers)
				}
			}
		})
	}
}
