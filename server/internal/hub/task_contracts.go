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

// updateManagerTasksKernel runs while the accepted snapshot's ordering lock is held. Only the current connection
// can change the roster, and it changes only when the manager's advertised support changes.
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

// taskContractsFeatures uses the same participants as listManagers. The roster carries each manager's own flag for
// clients addressing a single manager or a selected set; the shared predicate and fold live in hub/taskcaps so the
// hub root package stays at its size baseline.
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
	contracts, writes, search, summaryV2 := taskcaps.Aggregate(presences)
	if !contracts {
		return nil
	}
	out := []string{assistantwire.CapabilityTaskContracts}
	if writes {
		out = append(out, assistantwire.CapabilityTaskWriteRoutes)
	}
	// A merged list is searched only when every manager in it searches its own: the hub passes q on and filters
	// nothing itself (it has no notes to match).
	if search {
		out = append(out, assistantwire.CapabilityTaskSearch)
	}
	// The quiet/priority scalars are additive and omitted by older managers; the hub names the v2 summary only when
	// every merged manager projects them, so a client can rely on the pair across the merged list (#34745).
	if summaryV2 {
		out = append(out, assistantwire.CapabilityTaskSummaryV2)
	}
	return out
}
