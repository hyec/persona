package taskcaps

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestPresencePredicates(t *testing.T) {
	all := Of(true, []string{
		assistantwire.CapabilityTaskContracts, assistantwire.CapabilityTaskReadRoutes,
		assistantwire.CapabilityTaskWriteRoutes, assistantwire.CapabilityTaskInbox,
		assistantwire.CapabilityTaskDecisionLater, assistantwire.CapabilityTaskSearch,
		assistantwire.CapabilityTaskSummaryV2,
	})
	if !all.Contracts() || !all.Writes() || !all.Inbox() || !all.DecisionLater() || !all.Search() || !all.SummaryV2() {
		t.Fatalf("the full capability set must offer every predicate: %+v", all)
	}

	var none Presence
	if none.Contracts() || none.Writes() || none.Inbox() || none.DecisionLater() || none.Search() || none.SummaryV2() {
		t.Fatal("the zero presence offers no task capability")
	}

	// The contract needs both the kernel opt-in and the contract + read-route names.
	if withoutKernel := Of(false, []string{
		assistantwire.CapabilityTaskContracts, assistantwire.CapabilityTaskReadRoutes,
	}); withoutKernel.Contracts() {
		t.Fatal("contracts reported without the kernel snapshot opt-in")
	}
	withoutRead := Of(true, []string{assistantwire.CapabilityTaskContracts})
	if withoutRead.Contracts() || withoutRead.Writes() {
		t.Fatal("contracts reported without the read-route capability")
	}
	// Finer caps never stand alone: writes need the contract, search too.
	stripped := Of(true, []string{
		assistantwire.CapabilityTaskContracts, assistantwire.CapabilityTaskReadRoutes,
		assistantwire.CapabilityTaskWriteRoutes, assistantwire.CapabilityTaskSearch, assistantwire.CapabilityTaskSummaryV2,
	})
	if !stripped.Writes() || stripped.Inbox() || stripped.DecisionLater() || !stripped.Search() || !stripped.SummaryV2() {
		t.Fatalf("predicate layering wrong: %+v", stripped)
	}
}

func TestAggregateFollowsEveryManager(t *testing.T) {
	full := Of(true, []string{
		assistantwire.CapabilityTaskContracts, assistantwire.CapabilityTaskReadRoutes,
		assistantwire.CapabilityTaskWriteRoutes, assistantwire.CapabilityTaskSearch,
		assistantwire.CapabilityTaskSummaryV2,
	})
	// A manager that connected before the contract exists: no contract names at all.
	noContract := Of(true, []string{assistantwire.CapabilityConfigOwn})
	withSearchOnly := Of(true, []string{
		assistantwire.CapabilityTaskContracts, assistantwire.CapabilityTaskReadRoutes,
		assistantwire.CapabilityTaskWriteRoutes, assistantwire.CapabilityTaskSearch,
	})

	contracts, writes, search, summaryV2 := Aggregate([]Presence{full, full})
	if !contracts || !writes || !search || !summaryV2 {
		t.Fatalf("all-full aggregate = %v %v %v %v, want every flag", contracts, writes, search, summaryV2)
	}

	// One manager without the contract suppresses the whole negotiated list.
	if contracts, _, _, _ := Aggregate([]Presence{full, noContract}); contracts {
		t.Fatal("contracts true while a manager lacks the contract")
	}

	// One manager without summary_v2 drops only that flag, keeping the shared older flags.
	contracts, writes, search, summaryV2 = Aggregate([]Presence{full, withSearchOnly})
	if !contracts || !writes || !search || summaryV2 {
		t.Fatalf("aggregate with an older summary manager = contracts %v writes %v search %v summaryV2 %v",
			contracts, writes, search, summaryV2)
	}

	// One manager without search drops search but keeps the rest.
	searchMissing := Of(true, []string{
		assistantwire.CapabilityTaskContracts, assistantwire.CapabilityTaskReadRoutes,
		assistantwire.CapabilityTaskWriteRoutes, assistantwire.CapabilityTaskSummaryV2,
	})
	contracts, writes, search, summaryV2 = Aggregate([]Presence{full, searchMissing})
	if !contracts || !writes || search || !summaryV2 {
		t.Fatalf("aggregate without search = contracts %v writes %v search %v summaryV2 %v",
			contracts, writes, search, summaryV2)
	}

	// An empty roster has no participants, so the contract is not published.
	if contracts, _, _, _ := Aggregate(nil); contracts {
		t.Fatal("aggregate of an empty roster must not publish the contract")
	}
}
