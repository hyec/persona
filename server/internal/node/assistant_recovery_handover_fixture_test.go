package node

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

// Handover tests exercise ownership and retry budgets, not the installed shell or Agent CLI.
// Join each recovery before restoring its hooks: receiving a send is not the worker's completion.
func stubHandoverRecovery(t *testing.T, nodes ...*Node) {
	t.Helper()
	models, send := assistantRecoveryModels, assistantRecoverySend
	assistantRecoveryModels = func(context.Context, *Node, string) (proto.LauncherModels, error) {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}}}, nil
	}
	t.Cleanup(func() {
		for _, n := range nodes {
			waitHandoverRecovery(t, n)
		}
		assistantRecoveryModels, assistantRecoverySend = models, send
	})
}

func waitHandoverRecovery(t *testing.T, n *Node, retired ...*assistantTurnRecovery) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		n.mu.Lock()
		var workers []chan struct{}
		for _, r := range n.recoveryReg().Clone() {
			if r.done != nil {
				workers = append(workers, r.done)
			}
		}
		for _, r := range retired {
			if r.done != nil {
				workers = append(workers, r.done)
			}
		}
		n.mu.Unlock()
		if len(workers) == 0 {
			return
		}
		for _, done := range workers {
			select {
			case <-done:
			case <-timer.C:
				t.Fatal("handover recovery worker did not finish before fixture teardown")
			}
		}
	}
}

func TestAssistantCarriedFailureWithoutFallbackEndsTurn(t *testing.T) {
	for _, name := range []string{"catalog unavailable", "catalog empty"} {
		t.Run(name, func(t *testing.T) {
			k := newAssistantKeeper()
			a, b := assistantNode(t), assistantNode(t)
			a.keeper, b.keeper = k, k
			const id = "11111111-2222-3333-4444-555555555555"
			p := keptProc(t, a, id, "claude")
			stubHandoverRecovery(t, a, b)
			p.launcher, p.model, p.busy = "claude", modelExecution{Model: "primary-model"}, true
			assistantRecoveryModels = func(context.Context, *Node, string) (proto.LauncherModels, error) {
				if name == "catalog unavailable" {
					return proto.LauncherModels{}, errors.New("synthetic catalog unavailable")
				}
				return proto.LauncherModels{}, nil
			}
			assistantRecoverySend = func(context.Context, *Node, *assistantProc, string, string, modelExecution) error {
				t.Error("a carried failure without a fallback attempted a recovery send")
				return nil
			}
			a.handOverAssistants()
			if !a.recoverAssistantResult(p, true, "API Error: safeguards flagged") {
				t.Fatal("the first failure in the handover gap was not carried")
			}
			if adopted := k.adopt(b); len(adopted) != 1 || adopted[0] != p {
				t.Fatalf("the live conversation was not adopted: %+v", adopted)
			}
			r := b.recoveryReg().Lookup(id)
			b.resumeAdoptedFailures(true)
			waitHandoverRecovery(t, b, r)
			b.mu.Lock()
			recovery, current := b.recoveryReg().Lookup(id), b.processes.Session(id)
			b.mu.Unlock()
			p.mu.Lock()
			busy := p.busy
			p.mu.Unlock()
			if recovery != nil || busy {
				t.Fatal("an undeliverable carried failure left the conversation recovering")
			}
			if current != p || !p.alive() {
				t.Fatal("fallback discovery failure replaced or stopped the handed-over process")
			}
		})
	}
}

// TestAssistantRecoveryCrossGenerationRace verifies the shared registry's n->k->reg lock order through a real gap handover (#33387).
func TestAssistantRecoveryCrossGenerationRace(t *testing.T) {
	k := newAssistantKeeper()
	a, b := assistantNode(t), assistantNode(t)
	a.keeper, b.keeper = k, k
	id := "11111111-2222-3333-4444-555555555555"
	p := keptProc(t, a, id, "claude")
	p.launcher, p.model, p.busy = "claude", modelExecution{Model: "primary-model"}, true
	release := make(chan struct{})
	stubHandoverRecovery(t, a, b)
	assistantRecoverySend = func(context.Context, *Node, *assistantProc, string, string, modelExecution) error {
		<-release
		return nil
	}
	a.handOverAssistants()
	var wg sync.WaitGroup
	burst := func(n int, fn func()) {
		for range n {
			wg.Add(1)
			go func() { defer wg.Done(); fn() }()
		}
	}
	burst(12, func() { _ = a.recoverAssistantResult(p, true, "API Error: safeguards flagged") })
	burst(1, func() { _ = k.adopt(b) })
	burst(8, func() {
		for range 200 {
			_ = b.recoveryReg().Lookup(id)
		}
	})
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent gap claim/adopt/readopt deadlocked on the recovery locks")
	}
	if b.recoveryReg().Lookup(id) == nil {
		t.Fatal("the cross-generation recovery chain was lost during the concurrent handover")
	}
	close(release)
	waitHandoverRecovery(t, b)
}
