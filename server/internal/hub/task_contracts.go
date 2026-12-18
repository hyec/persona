package hub

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/hub/taskcaps"
)

func (p busPresence) taskCapsPresence() taskcaps.Presence {
	return taskcaps.Of(p.tasksKernel, p.Capabilities)
}

// The predicates and the merged-feature fold live in hub/taskcaps; these keep the roster and read call sites short.
func (p busPresence) offersTaskContracts() bool     { return p.taskCapsPresence().Contracts() }
func (p busPresence) offersTaskWrites() bool        { return p.taskCapsPresence().Writes() }
func (p busPresence) offersTaskInbox() bool         { return p.taskCapsPresence().Inbox() }
func (p busPresence) offersTaskDecisionLater() bool { return p.taskCapsPresence().DecisionLater() }
func (p busPresence) offersTaskSearch() bool        { return p.taskCapsPresence().Search() }
func (p busPresence) offersTaskSummaryV2() bool     { return p.taskCapsPresence().SummaryV2() }
func (p busPresence) offersTaskRounds() bool        { return p.taskCapsPresence().Rounds() }

// updateManagerTasksKernel runs under the accepted snapshot's ordering lock and only for the current connection.
func (h *Hub) updateManagerTasksKernel(c *busConn, enabled bool) bool {
	h.bus.mu.Lock()
	defer h.bus.mu.Unlock()
	if c.ident.Role != bus.RoleManager || h.bus.current[c.ident.ID] != c {
		return false
	}
	before := c.presence.offersTaskContracts()
	c.presence.tasksKernel = enabled
	return before != c.presence.offersTaskContracts()
}

// taskContractsFeatures uses listManagers' participants; the roster keeps per-manager flags and the fold lives in taskcaps.
func (h *Hub) taskContractsFeatures() []string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	defaultID, err := h.defaultOwnerOrErr(ctx)
	if err != nil {
		return nil
	}
	h.bus.mu.Lock()
	defer h.bus.mu.Unlock()
	if c := h.bus.current[defaultID]; c == nil || c.ident.Role != bus.RoleManager {
		return nil
	}
	presences := make([]taskcaps.Presence, 0, len(h.bus.current))
	for _, c := range h.bus.current {
		if c.ident.Role != bus.RoleManager {
			continue
		}
		presences = append(presences, c.presence.taskCapsPresence())
	}
	contracts, writes, search, summaryV2, rounds := taskcaps.Aggregate(presences)
	if !contracts {
		return nil
	}
	out := []string{assistantwire.CapabilityTaskContracts}
	if writes {
		out = append(out, assistantwire.CapabilityTaskWriteRoutes)
	}
	// Search merges only when every manager searches: the hub passes q on and filters nothing itself.
	if search {
		out = append(out, assistantwire.CapabilityTaskSearch)
	}
	// Name the v2 summary only when every manager projects the additive quiet/priority scalars (#34745).
	if summaryV2 {
		out = append(out, assistantwire.CapabilityTaskSummaryV2)
	}
	if rounds { // every manager serves the canonical /tasks/{id}/rounds page (#34745)
		out = append(out, assistantwire.CapabilityTaskRounds)
	}
	return out
}
