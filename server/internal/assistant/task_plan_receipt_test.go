//go:build !assistant_shard || assistant_task

package assistant

import (
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

func piModeLaunchers() []proto.Launcher {
	return []proto.Launcher{
		{Name: "pi", Agent: "pi", Source: "path"},
		{Name: "pi-companion", Agent: "pi", Source: "pi-companion", EnforceReadonly: true, PermissionModes: proto.PermissionModeSetOf("default", "plan", "bypassPermissions")},
	}
}

func TestTaskPlanReportsEachTaskStartDisposition(t *testing.T) {
	ctx := t.Context()
	readonly := PlanTask{Title: "Inspect tests", Prompt: "List unit tests", Machine: "box", Cwd: "/code/app", Readonly: true, UserRequested: true}
	requested := PlanTask{Title: "Update docs", Prompt: "Update the usage example", Machine: "box", Cwd: "/code/other", UserRequested: true}
	trusted := PlanTask{Title: "Format source", Prompt: "Format the example", Machine: "box", Cwd: "/wt/app/format"}
	inferred := PlanTask{Title: "Upgrade dependencies", Prompt: "Update dependencies", Machine: "box", Cwd: "/code/other"}
	pi, legacy, inspect := trusted, trusted, readonly
	pi.Launcher, pi.Permission = "pi-companion", proto.ModeBypass
	legacy.Launcher, legacy.Permission = "pi", proto.ModeBypass
	inspect.Launcher, inspect.Permission = "pi-companion", proto.ModeBypass
	for _, tc := range []struct {
		name       string
		tasks      []PlanTask
		disable    bool
		want       []string
		wantStarts int
		mode       any
	}{
		{"pi runtime", []PlanTask{pi}, false, []string{"[capability=full, permission_mode=bypassPermissions]"}, 1, proto.ModeBypass},
		{"pi terminal", []PlanTask{legacy}, false, nil, 1, nil},
		{"pi readonly", []PlanTask{inspect}, false, nil, 1, proto.ModePlan},
		{"automatic reasons", []PlanTask{readonly, requested, trusted}, false, []string{
			"- Inspect tests: automatic start initiated (read-only)",
			"- Update docs: automatic start initiated (requested by the user this turn)",
			"- Format source: automatic start initiated (trusted directory or repository)",
		}, 3, nil},
		{"mixed plan waits as a whole", []PlanTask{readonly, inferred}, false, []string{
			"- Inspect tests: waiting for the user to tap Start",
			"- Upgrade dependencies: waiting for the user to tap Start",
		}, 0, nil},
		{"direct start disabled", []PlanTask{requested}, true, []string{"- Update docs: waiting for the user to tap Start"}, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &profileTaskStore{memStore: &memStore{}, plans: map[string]db.TaskPlanRow{}}
			s, f := newTaskServiceOn(t, st)
			if tc.tasks[0].Launcher != "" {
				f.launcherList = piModeLaunchers()
			}
			seedVerifiedOwnerTurn(t, s, f, s.mainMachine(ctx), "conv1", "Update docs")
			f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", PermissionMode: "plan"})
			repoMachine(f, nil)
			s.trustKinds(ctx, []PlanTask{resolvedTask(s, "/code/app", false)})
			if tc.disable {
				setSettings(t, s, func(v *Settings) { off := false; v.StartRequestedTasks = &off })
			}
			out, err := s.toolTaskPlan(ctx, "conv1", readonlyTaskArgs(t, tc.tasks...))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("receipt missing %q:\n%s", want, out)
				}
			}
			starts := func() int { return len(startsOf(f)) }
			if tc.wantStarts > 0 {
				waitFor(t, "all automatic starts", func() bool { return starts() == tc.wantStarts })
				if task, start := tc.tasks[0], startsOf(f)[0]; task.Launcher != "" {
					if start["launcher"] != task.Launcher || start["permission_mode"] != tc.mode || task.Readonly && start["enforce_readonly"] != true {
						t.Fatalf("unexpected session.start: %v", start)
					}
				}
				if strings.Contains(out, "nothing has started") {
					t.Errorf("automatic receipt reports waiting:\n%s", out)
				}
			} else {
				p, err := s.loadPlan(ctx, planIDPattern.FindString(out))
				if err != nil || p.State != planOpen || starts() != 0 {
					t.Fatalf("waiting plan = %+v, err = %v, launches = %d", p, err, starts())
				}
			}
		})
	}
}
