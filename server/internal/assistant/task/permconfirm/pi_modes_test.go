package permconfirm_test

import (
	"errors"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/task/permconfirm"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestPiRuntimePermissionConfirmationFollowsAdvertisedModes(t *testing.T) {
	listed := proto.PermissionModeSetOf(proto.ModeDefault, proto.ModePlan, proto.ModeBypass)
	for _, source := range []string{"pi-companion", "pi-files", proto.EnginePaseo} {
		pi := models.StartAgent{Agent: "pi", Snapshot: "pi", Source: source, PermissionModes: listed}
		for mode, capability := range map[string]string{proto.ModeDefault: "workspace", proto.ModePlan: "readonly", proto.ModeBypass: "full"} {
			t.Run(source+"/"+mode, func(t *testing.T) {
				r := assistantwire.ResolvedLaunchWire{LegacyLauncher: source, Runtime: "pi", Capability: capability, LegacyMode: mode}
				if proto.RuntimeEngine(source) {
					r.Host = source
				}
				if !permconfirm.SupportsConfirmedMode("", r, pi, mode) {
					t.Fatalf("advertised %s should be confirmable", mode)
				}
				readonly := mode == proto.ModePlan
				p := assistantwire.TaskPermissionPreview{Revision: "v1", Workspace: "/work"}
				permconfirm.FillTarget(&p, "box", "", r, pi)
				permconfirm.EvaluateResolvedPermission(&p, "box", "", r, pi, readonly, readonly, true,
					mode, capability, "", "", "", proto.ModeDefault, &mode,
					func() string { return proto.ModeDefault }, func() bool { return false })
				if p.Reason != "" || p.Effective != mode {
					t.Fatalf("preview = %+v", p)
				}
				validate := func(fit models.StartAgent) error {
					return permconfirm.ValidateTaskPermissionStart(&p, readonly, mode, capability, "box", "", "/work", "", r, fit)
				}
				if err := validate(pi); err != nil {
					t.Fatal(err)
				}
				changed := pi
				changed.PermissionModes &^= proto.PermissionModeSetOf(mode)
				if !errors.Is(validate(changed), permconfirm.ErrExecutionPermissionChanged) {
					t.Error("start accepted a withdrawn mode")
				}
				changed = pi
				changed.Source = "zshrc"
				if !errors.Is(validate(changed), permconfirm.ErrExecutionPermissionChanged) {
					t.Error("start accepted a terminal wrapper")
				}
			})
		}
	}
}

func TestPiConfirmationRejectsUnprovenModes(t *testing.T) {
	listed := proto.PermissionModeSetOf(proto.ModeDefault, proto.ModePlan, proto.ModeBypass, "auto")
	for _, engine := range []string{"", proto.EngineHerdr, proto.EnginePaseo} {
		for _, tc := range []struct {
			agent, source, launcher string
			modes                   proto.PermissionModeSet
		}{
			{"pi", "path", "pi", 0},
			{"pi", "zshrc", "pi", listed},
			{"pi", "path", "pi", listed},
			{"pi", "persona", "pi", listed},
			{"pi", "builtin", "pi", listed},
			{"pi", proto.ExternalLauncherSource, "pi", listed},
			{"pi", "pi-files", proto.ExternalLauncherName("shell", "pi"), listed},
			{"omp", "runtime", "omp", listed},
			{"traex", "runtime", "traex", listed},
		} {
			fit := models.StartAgent{Agent: tc.agent, Snapshot: tc.agent, Source: tc.source, PermissionModes: tc.modes}
			r := assistantwire.ResolvedLaunchWire{LegacyLauncher: tc.launcher, Runtime: tc.agent}
			for _, mode := range listed.List() {
				if permconfirm.SupportsConfirmedMode(engine, r, fit, mode) {
					t.Errorf("%s: %+v unexpectedly confirmed %s", engine, tc, mode)
				}
			}
		}
		pi := models.StartAgent{Agent: "pi", Snapshot: "pi", Source: "pi-companion", PermissionModes: listed}
		for _, mode := range []string{"auto", "acceptEdits"} {
			if permconfirm.SupportsConfirmedMode(engine, assistantwire.ResolvedLaunchWire{}, pi, mode) {
				t.Errorf("%s: unexpected confirmation of %s", engine, mode)
			}
		}
	}
}
