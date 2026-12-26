package supervisionpolicy

// Hot-path benchmarks for supervision policy selection and param writing.
// The host is a stateless value (no call log, no counters), and every iteration
// uses the same immutable inputs or a fresh params map, so iterations carry no
// state into one another.

import (
	"context"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/supervisionrole"
	"github.com/nwverse/persona/server/internal/assistant/tonecards"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

type rapidPolicyBenchSettings struct{}

func (rapidPolicyBenchSettings) SupMain() string              { return main }
func (rapidPolicyBenchSettings) SupMainMachine() string       { return home }
func (rapidPolicyBenchSettings) SupMachine() string           { return home }
func (rapidPolicyBenchSettings) SupBackground() string        { return bg }
func (rapidPolicyBenchSettings) SupBackgroundMachine() string { return home }
func (rapidPolicyBenchSettings) SupPolicyFor(role supervisionrole.Role) string {
	return "policy " + word(role)
}

type rapidPolicyBenchHost struct {
	busy bool
}

func (h rapidPolicyBenchHost) Session(_ context.Context, machine, id string) (proto.Session, bool) {
	return proto.Session{MachineID: machine, SessionID: id, Assistant: true}, id != ""
}

func (rapidPolicyBenchHost) Settings(context.Context) Settings { return rapidPolicyBenchSettings{} }

func (rapidPolicyBenchHost) SupervisionRoleOf(context.Context, string) supervisionrole.Role {
	return supervisionrole.RoleSide()
}

func (rapidPolicyBenchHost) SideEligible(context.Context, string, string) (bool, error) {
	return true, nil
}

func (rapidPolicyBenchHost) SameMachine(a, b string) bool { return a == b }

func (rapidPolicyBenchHost) DirectionMachine(context.Context, Settings, string) string { return home }

func (rapidPolicyBenchHost) IsBackgroundCallerOn(context.Context, string, string) bool { return false }

func (rapidPolicyBenchHost) IsBackgroundSession(context.Context, string) bool { return false }

func (rapidPolicyBenchHost) GuestOf(context.Context, string, string) (bool, error) { return false, nil }

func (h rapidPolicyBenchHost) LeadIdle(proto.Session, bool) bool { return !h.busy }

func (rapidPolicyBenchHost) RecordSupervisionRole(context.Context, string, string, supervisionrole.Role) error {
	return nil
}

func (rapidPolicyBenchHost) WorkingSupervisionRole(context.Context, string, string) (supervisionrole.Role, bool) {
	return supervisionrole.RoleSide(), false
}

func (rapidPolicyBenchHost) LeaderPolicy(_ context.Context, _ string, policy string, _ bool, _ supervisionrole.Role, _ Settings) (string, error) {
	return "led: " + policy, nil
}

func (rapidPolicyBenchHost) LeaderDirectOn(context.Context, string) bool { return false }

func (rapidPolicyBenchHost) NodeAnnounced(string, string) bool { return false }

func (rapidPolicyBenchHost) ConversationOriginOf(context.Context, string, string) (string, string, string, bool, error) {
	return "", "", "", false, nil
}

func (rapidPolicyBenchHost) RunsScheduledTask(context.Context, string) bool { return false }

func (rapidPolicyBenchHost) TwinPlace(string, bool) (assistantwire.TonePlace, proto.ToneCardRef, bool, bool) {
	return assistantwire.TonePlace{}, proto.ToneCardRef{}, false, false
}

func (rapidPolicyBenchHost) ToneRevision(context.Context) assistantwire.ToneRevision { return 0 }

func (rapidPolicyBenchHost) ToneBlock(context.Context, tonecards.Session) (string, string, bool, bool) {
	return "", "", false, false
}

var (
	rapidPolicyTextSink string
	rapidPolicyErrSink  error
)

func BenchmarkRapidSupervisionPolicyInstructions(b *testing.B) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		host rapidPolicyBenchHost
	}{
		{"idle_side", rapidPolicyBenchHost{}},
		{"busy_legacy", rapidPolicyBenchHost{busy: true}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			comp := New(tc.host)
			rapidPolicyTextSink, rapidPolicyErrSink = comp.Instructions(ctx, home, "side-1") // warm up prompt templates
			b.ReportAllocs()
			for b.Loop() {
				rapidPolicyTextSink, rapidPolicyErrSink = comp.Instructions(ctx, home, "side-1")
			}
			if rapidPolicyErrSink != nil || rapidPolicyTextSink == "" {
				b.Fatalf("Instructions = %q, %v", rapidPolicyTextSink, rapidPolicyErrSink)
			}
		})
	}
}

func BenchmarkRapidSupervisionPolicyPutInstructions(b *testing.B) {
	ctx := context.Background()
	comp := New(rapidPolicyBenchHost{})
	for _, tc := range []struct {
		name  string
		level string
	}{
		{"plain", ""},
		{"code_mode_read", string(assistantwire.CodeModeLevelRead)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			warm := map[string]any{
				"supervision_instructions": "stale",
				"supervision_role":         "main",
				"style_instructions":       "stale",
			}
			if err := comp.PutInstructions(ctx, home, "side-1", warm, nil, tc.level); err != nil { // warm up
				b.Fatalf("PutInstructions: %v", err)
			}
			b.ReportAllocs()
			for b.Loop() {
				p := map[string]any{
					"supervision_instructions": "stale",
					"supervision_role":         "main",
					"style_instructions":       "stale",
				}
				if err := comp.PutInstructions(ctx, home, "side-1", p, nil, tc.level); err != nil {
					b.Fatalf("PutInstructions: %v", err)
				}
				rapidPolicyTextSink, _ = p["supervision_instructions"].(string)
			}
			if rapidPolicyTextSink == "" {
				b.Fatal("PutInstructions left no policy")
			}
		})
	}
}
