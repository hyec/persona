package models

import (
	"github.com/nwverse/persona/server/internal/assistant/dispatchcap"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func StartTakesModes(agent string) bool { return dispatchcap.StartTakesModes(agent) }

func StartTakesModesFor(agent string, listed proto.PermissionModeSet) bool {
	return dispatchcap.StartTakesModesFor(agent, listed)
}

// A pi companion's advertised modes are capabilities, not grants. In particular a
// replay must not carry an earlier writable mode across a narrower resolution.
func (a StartAgent) resolvedMode(mode string, r assistantwire.ResolvedLaunchWire) string {
	if a.Agent == "pi" {
		if r.EnforcesReadonly() {
			return a.StartMode(proto.ModePlan)
		}
		if r.Capability == "workspace" && mode == proto.ModeBypass {
			return ""
		}
	}
	return a.StartMode(mode)
}

// TaskStartMode settles the final node mode after placement and any launcher switch.
func (a StartAgent) TaskStartMode(mode, capability string, r assistantwire.ResolvedLaunchWire, caller *string, readonly bool, fallback func() string) string {
	if !a.TakesModes() {
		return ""
	}
	if a.Agent == "pi" && (readonly || capability == "readonly" || r.Capability == "readonly") {
		return a.StartMode(proto.ModePlan)
	}
	if dispatchcap.IsPlanCapability(capability) {
		mode = proto.ModePlan
	}
	if mode == "" {
		mode = dispatchcap.TaskWorkspaceMode(capability, r, caller, readonly)
	}
	if mode == "" {
		if a.AllowAll() {
			mode = proto.ModeBypass
		} else {
			mode = fallback()
		}
	}
	if a.Agent == "pi" {
		if capability == "workspace" && mode == proto.ModeBypass {
			return ""
		}
		return a.resolvedMode(mode, r)
	}
	return mode
}

func StartTakesEffort(agent string) bool { return dispatchcap.StartTakesEffort(agent) }

func StartModesRefused(launcher, agent, permission, effort string) error {
	return dispatchcap.StartModesRefused(launcher, agent, permission, effort)
}
