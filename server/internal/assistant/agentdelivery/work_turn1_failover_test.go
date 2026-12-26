package agentdelivery

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestWorkTurn1AgentStartPromptReadonly(t *testing.T) {
	reader := assistantwire.ResolvedLaunchWire{Runtime: "claude", Capability: "readonly", ReadonlyMode: "prompt", LegacyMode: proto.ModeBypass}
	writer := assistantwire.ResolvedLaunchWire{Runtime: "claude", Capability: "full"}
	pi := assistantwire.ResolvedLaunchWire{Runtime: "pi", Capability: "full"}
	for _, tc := range []struct {
		name         string
		prev, backup assistantwire.ResolvedLaunchWire
	}{
		{"previous", reader, writer},
		{"backup", writer, reader},
		{"switch to pi", reader, pi},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fit := models.StartAgent{Agent: tc.backup.Runtime, PermissionModes: proto.PermissionModeSetOf(proto.ModeBypass)}
			for _, mode := range []string{"", proto.ModeBypass} {
				prev := tc.prev
				prev.LegacyMode = mode
				sess := proto.Session{PermissionMode: proto.ModeBypass}
				params := BuildWorkTurn1AgentStartParams("todo", "title", "/work", "prompt", false, prev, sess, tc.backup, fit)
				if _, sent := params["permission_mode"]; sent || params["enforce_readonly"] != true {
					t.Errorf("previous mode %q: want enforced readonly without permission_mode, got %v", mode, params)
				}
			}
		})
	}
}

func TestWorkTurn1AgentStartBackupModes(t *testing.T) {
	listed := proto.PermissionModeSetOf(proto.ModeDefault, proto.ModePlan, proto.ModeBypass)
	for _, tc := range []struct {
		agent    string
		modes    proto.PermissionModeSet
		readonly bool
		want     any
	}{
		{"pi", listed, false, proto.ModeBypass},
		{"pi", 0, false, nil},
		{"pi", proto.PermissionModeSetOf(proto.ModeDefault), false, nil},
		{"pi", listed, true, nil},
		{"omp", listed, false, nil},
		{"traex", listed, false, nil},
	} {
		fit := models.StartAgent{Agent: tc.agent, PermissionModes: tc.modes}
		backup := assistantwire.ResolvedLaunchWire{Runtime: tc.agent, Capability: "full"}
		for _, mode := range []string{"", proto.ModeBypass} {
			prev := assistantwire.ResolvedLaunchWire{LegacyMode: mode}
			sess := proto.Session{PermissionMode: proto.ModeBypass}
			params := BuildWorkTurn1AgentStartParams("todo", "title", "/work", "prompt", tc.readonly, prev, sess, backup, fit)
			if params["permission_mode"] != tc.want || (params["enforce_readonly"] == true) != tc.readonly {
				t.Errorf("%+v, previous %q: %v", tc, mode, params)
			}
			narrow := backup
			narrow.Capability = "workspace"
			if p := BuildWorkTurn1AgentStartParams("todo", "title", "/work", "prompt", false, prev, sess, narrow, fit); p["permission_mode"] == proto.ModeBypass {
				t.Errorf("workspace backup inherited full access: %v", p)
			}
		}
	}
}
