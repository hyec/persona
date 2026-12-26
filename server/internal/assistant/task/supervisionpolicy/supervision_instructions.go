package supervisionpolicy

import (
	"context"
	"fmt"

	"github.com/nwverse/persona/server/internal/assistant/conversationhistory"
	"github.com/nwverse/persona/server/internal/assistant/supervisionrole"
	"github.com/nwverse/persona/server/internal/assistant/supervisionrole/supervisionroleadapt"
	"github.com/nwverse/persona/server/internal/assistant/tonecards"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

// PolicyForRole returns the fixed safety instruction a side role runs (#41245); main, leader and background keep
// the configured manual. configured is the policy the settings select for role.
func PolicyForRole(role supervisionrole.Role, configured string) string {
	if role == supervisionrole.RoleSide() {
		return prompts.RenderSupervisionSafety()
	}
	return configured
}

// PolicyForRole is the Component entry the root's direction notes call without naming this package.
func (*Component) PolicyForRole(role supervisionrole.Role, configured string) string {
	return PolicyForRole(role, configured)
}

// runtimeSessionSupportsSupervisionPolicy reports an explicit capability, never an inference from a launcher name.
func runtimeSessionSupportsSupervisionPolicy(c proto.Session) bool {
	return c.SourceKind == proto.SourceRuntime && c.Capabilities != nil && c.Capabilities.SupervisionPolicy
}

// RuntimeLacks reports a session hosted by the runtime protocol whose runtime has not
// advertised supervision_policy support. Absent or unknown capability stays conservatively unsupported (#10338, #11173).
func RuntimeLacks(c proto.Session) bool {
	return c.SourceKind == proto.SourceRuntime && !runtimeSessionSupportsSupervisionPolicy(c)
}

// RuntimeWith reports a known runtime session with an explicit separate policy channel.
func (s *Component) RuntimeWith(ctx context.Context, machine, id string) bool {
	c, ok := s.host.Session(ctx, machine, id)
	return ok && runtimeSessionSupportsSupervisionPolicy(c)
}

// RuntimeWithout reports a known session hosted by a runtime that lacks a separate policy channel.
// Launcher names and agent kinds alone do not identify that execution path.
func (s *Component) RuntimeWithout(ctx context.Context, machine, id string) bool {
	if id == "" {
		return false
	}
	c, ok := s.host.Session(ctx, machine, id)
	return ok && RuntimeLacks(c)
}

// Instructions is the policy a send to machine's conversation id carries now: "" when it does not supervise, or for
// a start whose id does not exist yet.
func (s *Component) Instructions(ctx context.Context, machine, id string) (string, error) {
	text, _, err := s.supervisionInstructionsWithRole(ctx, machine, id)
	return text, err
}

// supervisionInstructionsWithRole is Instructions with the role the policy was written for, as the node's
// supervision_role names it (SupervisionRoleNone with no policy). It reads one Settings snapshot.
func (s *Component) supervisionInstructionsWithRole(ctx context.Context, machine, id string) (string, assistantwire.SupervisionRole, error) {
	cfg := s.host.Settings(ctx)
	if id == "" {
		return "", assistantwire.SupervisionRoleNone, nil
	}
	main := id == cfg.SupMain()
	if main {
		if machine != cfg.SupMainMachine() {
			return "", assistantwire.SupervisionRoleNone, nil
		}
	} else if machine != cfg.SupMachine() && !(s.host.SupervisionRoleOf(ctx, id).IsLeader() && s.host.SameMachine(machine, s.host.DirectionMachine(ctx, cfg, id))) {
		return "", assistantwire.SupervisionRoleNone, nil
	}
	c, known := s.host.Session(ctx, machine, id)
	if known && RuntimeLacks(c) {
		return "", assistantwire.SupervisionRoleNone, nil
	}
	background := (id == cfg.SupBackground() && cfg.SupBackgroundMachine() == machine) || s.host.IsBackgroundCallerOn(ctx, machine, id)
	leader := s.host.SupervisionRoleOf(ctx, id).IsLeader()
	side := !main && !background && !leader
	if side {
		// Side conversations carry the same fixed safety instruction when the conversation is a
		// supervisor candidate: an open task, active direction notes, or a role already registered.
		// Eligibility no longer flips when the last open task closes: the trusted channel keeps the
		// constant bytes and the role fingerprint stable, while each supervision call is rechecked by
		// the server's live authorization (#41245).
		if known && !c.Assistant {
			return "", assistantwire.SupervisionRoleNone, nil
		}
		eligible, err := s.host.SideEligible(ctx, machine, id)
		if err != nil {
			return "", assistantwire.SupervisionRoleNone, err
		}
		if !eligible {
			// A role already recorded keeps the fixed safety instruction stable after the last task closes or moves.
			if _, ok := s.host.WorkingSupervisionRole(ctx, machine, id); !ok {
				return "", assistantwire.SupervisionRoleNone, nil
			}
		}
	}
	// Only a candidate supervisor needs this fail-closed check. An unreadable guest
	// registry must not stop ordinary chats that would receive no role policy anyway.
	if guest, err := s.host.GuestOf(ctx, machine, id); err != nil {
		return "", assistantwire.SupervisionRoleNone, err
	} else if guest {
		return "", assistantwire.SupervisionRoleNone, nil
	}
	role := supervisionrole.RoleSide()
	switch {
	case main:
		role = supervisionrole.RoleMain()
	case background:
		role = supervisionrole.RoleBackground()
	case leader:
		role = supervisionrole.RoleLeader()
	}
	idle := s.host.LeadIdle(c, known)
	if idle {
		if err := s.host.RecordSupervisionRole(ctx, machine, id, role); err != nil {
			// Role persistence must not add a new owner-send failure mode. Without a durable baseline, retain the legacy
			// complete policy for this send and retry the compact selection on a later idle send.
			policy := prompts.RenderSupervisionInstructions()
			text, lerr := s.host.LeaderPolicy(ctx, id, policy, false, role, cfg)
			return text, assistantwire.SupervisionRole(supervisionroleadapt.Store(role).Role), lerr
		}
	}
	policyRole := role
	if known && !idle {
		if held, ok := s.host.WorkingSupervisionRole(ctx, machine, id); ok {
			policyRole = held
		} else {
			// A pre-role-filtering process has no baseline. Keep its complete legacy policy until an idle send instead of
			// presenting a new fingerprint that the node must refuse as busy.
			policy := prompts.RenderSupervisionInstructions()
			text, lerr := s.host.LeaderPolicy(ctx, id, policy, false, role, cfg)
			return text, assistantwire.SupervisionRole(supervisionroleadapt.Store(role).Role), lerr
		}
	}
	// The role this send's fingerprint is written for: the held role while a process works, else the proposed role.
	// Side carries the fixed safety instruction, not the role manual: task facts ride the dynamic context and
	// authority is rechecked per call. The manual remains for main, leader and background roles.
	policy := PolicyForRole(policyRole, cfg.SupPolicyFor(policyRole))
	// A leader's own direction notes and leader/side role changes follow its role policy (the root's direction_notes.go):
	// both wait for an idle send and roll back together if that send is refused. Former leaders keep remaining tasks as
	// side supervisors.
	text, err := s.host.LeaderPolicy(ctx, id, policy, idle, role, cfg)
	return text, assistantwire.SupervisionRole(supervisionroleadapt.Store(policyRole).Role), err
}

// PutInstructions writes into p, the params of a send, start or warm start to machine's conversation id, the policy it
// carries (supervision_instructions), its role (supervision_role), the direct launch of a leader (direct_leader) and
// its tone card (style_instructions), overwriting the caller's. A start whose id does not exist yet takes the role its
// context carries under Startup.
func (s *Component) PutInstructions(ctx context.Context, machine, id string, p map[string]any, codeMode *bool, codeModeLevel string) error {
	// Always overwrite caller input, including empty roles, so demotion clears the node's
	// process fingerprint instead of retaining an earlier conversation's policy.
	text, wireRole, err := s.supervisionInstructionsWithRole(ctx, machine, id)
	if err != nil {
		return err
	}
	if id == "" && p["guest"] == nil {
		if startup := ctx.Value(Startup{}); startup != nil {
			role, ok := startup.(supervisionrole.Role)
			if !ok {
				return fmt.Errorf("invalid supervision startup role %T", startup)
			}
			text = PolicyForRole(role, s.host.Settings(ctx).SupPolicyFor(role))
			wireRole = assistantwire.SupervisionRole(supervisionroleadapt.Store(role).Role)
		} else if s.sideStartupEligible(ctx, machine, p) {
			// Include the fixed side-supervisor safety block from creation for every conversation
			// that may later supervise, so first supervision never changes its frozen opening content.
			// Authorization remains a live per-call server check.
			role := supervisionrole.RoleSide()
			text = PolicyForRole(role, s.host.Settings(ctx).SupPolicyFor(role))
			wireRole = assistantwire.SupervisionRole(supervisionroleadapt.Store(role).Role)
		}
	}
	if assistantwire.ResolveCodeModeLevel(codeModeLevel, codeMode).AllowsRead() && s.codeModeGuidanceAllowed(ctx, machine, id, p, wireRole) {
		text = prompts.WithCodeModeGuidance(text)
	}
	p["supervision_instructions"] = text
	if wireRole != assistantwire.SupervisionRoleNone {
		p["supervision_role"] = string(wireRole)
	} else {
		delete(p, "supervision_role")
	}
	putDirectLeader(p, wireRole == assistantwire.SupervisionRoleLeader && s.host.LeaderDirectOn(ctx, id))
	// A tone card rides style_instructions (docs/assistant/tone-cards.md), never the caller's: left out (the node keeps what
	// it has) on a node that cannot take it and wherever ToneSessionBlock cannot tell; "" clears one where none applies.
	delete(p, "style_instructions")
	if s.host.NodeAnnounced(machine, nodeproto.AssistantStyleInstructions) {
		if block, _, carries, _ := s.ToneSessionBlock(ctx, machine, id, p, true); carries {
			p["style_instructions"] = block
		}
	}
	return nil
}

// ToneSessionBlock is conversation id's tone card block for its system layer and, when the owner reads it, for its live
// context (the root's context.go); carries is false while no card is stored, where the manager cannot tell and for a
// start that never carries one (tonecards.Session). p is the send's (nil for the context): a start's origin and role, a
// public mention's turn. placed: the caller puts it into the prompt (p's slot, else the snapshot): noted as its card
// (tonecards.Spoken).
func (s *Component) ToneSessionBlock(ctx context.Context, machine, id string, p map[string]any, placed bool) (block, owner string, carries, ownerCleared bool) {
	if s.host.ToneRevision(ctx) == 0 { // nothing ever saved: every send stays as it was (a later empty set clears with "")
		return "", "", false, false
	}
	v := tonecards.NewSession(id).Public(p["public"] == true).Slot(placed && p != nil).Snapshot(placed && p == nil)
	if id == "" { // a start or a warm spare: what its params and the manager's start context say
		startup, _ := ctx.Value(Startup{}).(supervisionrole.Role)
		origin, _ := p["origin"].(string)
		v = v.Known(true).Origin(origin, "", "").Main(startup == supervisionrole.RoleMain()).Guest(p["guest"] != nil).
			Background(startup == supervisionrole.RoleBackground()).Scheduled(origin == conversationhistory.OriginTask && p["task_execution"] == true)
	} else {
		c, known := s.host.Session(ctx, machine, id)
		cfg := s.host.Settings(ctx)
		origin, ref, ext, found, oerr := s.host.ConversationOriginOf(ctx, machine, id)
		if !found { // not noted: as the node lists it ("" never carries a card unless main or a direction)
			origin, ref, ext = c.Origin, c.OriginRef, c.OpenedBy
		}
		guest, gerr := s.host.GuestOf(ctx, machine, id) // unreadable origins or guests: unknown, the node keeps its card
		v = v.Known(known && c.Assistant && oerr == nil && gerr == nil).Origin(origin, ref, ext).Guest(guest).
			Main(id == cfg.SupMain() && machine == cfg.SupMainMachine() || s.host.SupervisionRoleOf(ctx, id).IsLeader() && s.host.SameMachine(machine, s.host.DirectionMachine(ctx, cfg, id))).
			Background(s.host.IsBackgroundSession(ctx, id) || s.host.IsBackgroundCallerOn(ctx, machine, id)).
			Scheduled(origin == conversationhistory.OriginTask && s.host.RunsScheduledTask(ctx, id))
		if place, first, known, busy := s.host.TwinPlace(id, origin == conversationhistory.OriginInbox); busy {
			return "", "", false, false // the Inbox's book is held: leave the twin's card as it is
		} else if known {
			v = v.Item(place).First(first)
		}
	}
	return s.host.ToneBlock(ctx, v)
}

// sideStartupEligible reports whether a newly created conversation without an explicit startup role
// may later act as a side supervisor and should therefore carry the fixed safety block from creation.
// Guests, visitors, Inbox chats, scheduled task executions, router sessions, and conversations on
// non-assistant machines never qualify.
func (s *Component) sideStartupEligible(ctx context.Context, machine string, p map[string]any) bool {
	if p["guest"] != nil || p["visitor"] == true || p["task_execution"] == true {
		return false
	}
	if origin, _ := p["origin"].(string); origin == conversationhistory.OriginInbox || origin == conversationhistory.OriginTask {
		return false
	}
	switch prof := p["session_profile"].(type) {
	case assistantwire.SessionProfile:
		if prof.IsRouter() {
			return false
		}
	case string:
		if assistantwire.SessionProfile(prof).IsRouter() {
			return false
		}
	}
	cfg := s.host.Settings(ctx)
	return cfg.SupMachine() != "" && machine == cfg.SupMachine()
}

// AcceptedStartRole extracts the supervision role accepted on a newly created conversation,
// either from an explicit Startup context role or from the side safety policy attached at creation.
func (*Component) AcceptedStartRole(startup any, params map[string]any) (supervisionrole.Role, bool) {
	if role, ok := startup.(supervisionrole.Role); ok {
		return role, true
	}
	if params["supervision_role"] == string(assistantwire.SupervisionRoleSide) {
		return supervisionrole.RoleSide(), true
	}
	var zero supervisionrole.Role
	return zero, false
}

// putDirectLeader tells the node that a leader takes the direct launch (leaderDirectOn), the same decision its
// per-turn context follows; any caller's value is overwritten. Without it (an older manager included) a leader keeps the
// standard launch.
func putDirectLeader(p map[string]any, on bool) {
	if on {
		p["direct_leader"] = true
	} else {
		delete(p, "direct_leader")
	}
}
