// Package taskcaps negotiates the Core Task manager capability set across a hub's live manager roster.
//
// The predicates are pure over one connection's kernel opt-in and advertised capability names, and Aggregate says
// which negotiated flags a merged Core Task read may publish: the contract is offered only when every connected
// manager has it, and each finer capability (write routes, search, the v2 summary scalars) is shared only when every
// manager offers it. Keeping this in a subpackage keeps the hub root package's size ratchet from growing with each
// negotiated task capability.
//
//persona:layer library
package taskcaps

import (
	"slices"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

// Presence is one connected manager's task capability facts, read by the hub under its bus lock. The fields stay
// unexported: this is a library predicate, not a wire or core record, and callers build it through Of.
type Presence struct {
	kernel       bool
	capabilities []string
}

// Of builds a presence from the latest snapshot kernel opt-in and the hello/status capability names.
func Of(kernel bool, capabilities []string) Presence {
	return Presence{kernel: kernel, capabilities: capabilities}
}

func (p Presence) has(capability string) bool {
	return slices.Contains(p.capabilities, capability)
}

// Contracts reports whether the manager offers the Core Task wire contract together with its read routes.
func (p Presence) Contracts() bool {
	return p.kernel && p.has(assistantwire.CapabilityTaskContracts) && p.has(assistantwire.CapabilityTaskReadRoutes)
}

// Writes reports whether the manager serves the Core Task command routes.
func (p Presence) Writes() bool {
	return p.Contracts() && p.has(assistantwire.CapabilityTaskWriteRoutes)
}

// Inbox reports whether the manager serves the Core Task inbox commands.
func (p Presence) Inbox() bool {
	return p.Writes() && p.has(assistantwire.CapabilityTaskInbox)
}

// DecisionLater reports whether the manager serves deferral and restore through Core Tasks.
func (p Presence) DecisionLater() bool {
	return p.Writes() && p.has(assistantwire.CapabilityTaskDecisionLater)
}

// Search reports whether the manager filters its Task list by q.
func (p Presence) Search() bool {
	return p.Contracts() && p.has(assistantwire.CapabilityTaskSearch)
}

// SummaryV2 reports whether the manager projects the quiet and priority TaskSummary scalars (#34745).
func (p Presence) SummaryV2() bool {
	return p.Contracts() && p.has(assistantwire.CapabilityTaskSummaryV2)
}

// Rounds reports whether the manager serves GET /api/v1/tasks/{id}/rounds (#34745).
func (p Presence) Rounds() bool {
	return p.Contracts() && p.has(assistantwire.CapabilityTaskRounds)
}

// Aggregate folds the live manager presences into the flags the hub may publish for a merged Core Task read.
// Contracts is false for an empty roster or when any participant lacks the contract; the other booleans mean every
// participant shares the finer capability. The caller assembles the ordered hello slice so the protocol documentation
// parser can read the flags in the hub root package.
func Aggregate(presences []Presence) (contracts, writes, search, summaryV2, rounds bool) {
	if len(presences) == 0 {
		return false, false, false, false, false
	}
	writes, search, summaryV2, rounds = true, true, true, true
	for _, presence := range presences {
		if !presence.Contracts() {
			return false, false, false, false, false
		}
		writes = writes && presence.Writes()
		search = search && presence.Search()
		summaryV2 = summaryV2 && presence.SummaryV2()
		rounds = rounds && presence.Rounds()
	}
	return true, writes, search, summaryV2, rounds
}
