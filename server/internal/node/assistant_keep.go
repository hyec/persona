package node

import (
	"log"
	"maps"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/execpolicy"
	"github.com/nwverse/persona/server/internal/node/assistantrecovery"
	"github.com/nwverse/persona/server/internal/osproc"
)

// A resident node keeps headless conversations across a hub restart/reconnect (docs/operations/hub-restart.md "Chats
// not interrupted: hosting by the resident node"): the Node serving the connection changes (attach.go) but the assistant
// processes, turns, tasks and monitors go on, and the next Node takes them over so new output reaches the hub. Without
// a resident node (`node --stdio` serving the hub itself) the processes end with the connection: Serve returns only
// after reapAssistants stops and stops them (stopAndWait), else they would run beside the next node's processes (#4259).

// liveAssistants is every headless assistant this process runs, whichever Node it reports to (AssistantsBusy).
var liveAssistants sync.Map // *assistantProc -> struct{}

// busyAssistant describes one live headless assistant that is answering, compacting or waiting on background work.
type busyAssistant struct {
	id         string
	busy       bool
	compacting bool
	tasks      int
}

// busyAssistants lists live headless assistants active in a turn, compaction or background work. Read-only inventory;
// handover never waits for these to clear (conversations live in detached hosts handed over at exit).
func busyAssistants() []busyAssistant {
	var out []busyAssistant
	liveAssistants.Range(func(k, _ any) bool {
		p := k.(*assistantProc)
		p.mu.Lock()
		if p.alive() && (p.busy || p.compacting || len(p.tasks) > 0) {
			out = append(out, busyAssistant{
				id:         p.id,
				busy:       p.busy,
				compacting: p.compacting,
				tasks:      len(p.tasks),
			})
		}
		p.mu.Unlock()
		return true
	})
	return out
}

// AssistantsBusy reports whether any live headless assistant is answering or waiting on background work/monitors.
// Read-only signal for diagnostics/tests; update/reload no longer block on it (runner-hosted conversations hand over).
func AssistantsBusy() bool {
	return len(busyAssistants()) > 0
}

// keeperStopGrace is how long stopAndWait gives conversations to end on SIGTERM before it kills their process
// groups; keeperKillWait bounds the wait after that SIGKILL. Variables so tests can shorten them.
var (
	keeperStopGrace = 5 * time.Second
	keeperKillWait  = 2 * time.Second
)

// stopAll ends what is kept: the resident node itself is ending (stopAndWait).
//
// At a hot exit (ArmRunnerHandover) the runner-hosted conversations go to the next node process instead, through the
// handover state machine (handOffRunners), before the cache pool closes: closing a runner's cache would stop its runner.
func (k *assistantKeeper) stopAll() {
	k.mu.Lock()
	kept := k.procs
	k.procs = map[string]*assistantProc{}
	warm := k.cacheWarm
	k.mu.Unlock()
	procs := make([]*assistantProc, 0, len(kept))
	for _, p := range kept {
		procs = append(procs, p)
	}
	procs = k.handOffRunners(procs)
	if warm != nil {
		warm.close()
	}
	if left := stopAndWait(procs); left > 0 {
		log.Printf("node: %d kept conversations still running after SIGKILL", left)
	}
}

// stopAndWait stops procs and returns those still running after SIGKILL. The caller's process ends right after (resident
// exit/exec or a connection-ended Serve), so the SIGKILL fallback stop() leaves to a goroutine would be orphaned; it waits,
// kills the groups of those past keeperStopGrace, and waits again.
func stopAndWait(procs []*assistantProc) int {
	var running []*assistantProc
	for _, p := range procs {
		p.stop()
		if p.exited != nil && (p.runner != nil || p.cmd != nil && p.cmd.Process != nil) { // never started: nothing to wait for
			running = append(running, p)
		}
	}
	left := waitExited(running, keeperStopGrace)
	for _, p := range left {
		if p.runner != nil {
			_ = p.runner.signal(true)
		} else {
			_ = osproc.StopGroup(p.cmd.Process.Pid, true)
		}
	}
	return len(waitExited(left, keeperKillWait))
}

// waitExited waits up to within for every procs process to exit and returns those still running. exited closes only
// after cmd.Wait reaps it, so a still-running process's pid/group cannot have been reused: killing the group hits no one else.
func waitExited(procs []*assistantProc, within time.Duration) (left []*assistantProc) {
	if len(procs) == 0 {
		return nil
	}
	timer := time.NewTimer(within)
	defer timer.Stop()
	for i, p := range procs {
		select {
		case <-p.exited:
		case <-timer.C:
			for _, q := range procs[i:] {
				if q.alive() {
					left = append(left, q)
				}
			}
			return left
		}
	}
	return nil
}

// assistantKeeper holds the conversations between two connections of a resident node.
type assistantKeeper struct {
	cacheWarm *assistantCachePool
	mu        sync.Mutex
	procs     map[string]*assistantProc
	// recovery is the process-long cross-generation table shared with every Node generation (#33387, W5-5).
	recovery     *assistantrecovery.Registry[*assistantTurnRecovery]
	stoppedTasks map[string]*assistantProc
	fallbacks    map[string]*assistantFallback // the conversations' holds on a fallback (assistant_fallback_hold.go)
	unavailable  map[string]time.Time          // models a recovery found the gateway does not serve, by launcher

	policy   *execpolicy.Snapshot
	launches execpolicy.Launches

	// gp is the process's gate proxy: the conversations kept hold their addresses at it (Node.gates, gateproxy.go).
	gp *gateProxy

	// hot is the injectable container of the eight process-long hot-upgrade globals (runner_handover.go).
	hot *processHotUpgrade
}

func newAssistantKeeper() *assistantKeeper {
	return &assistantKeeper{procs: map[string]*assistantProc{}, recovery: assistantrecovery.NewRegistry[*assistantTurnRecovery](), hot: defaultHotUpgrade}
}

// keeper returns the process-long conversation compat view, the W6-1 transition seam to the Resident kernel.
// A standalone/test Node with no keeper returns nil; callers keep their per-Node fallback.
func (n *Node) keeper() *assistantKeeper {
	return n.keeperState
}

// keep takes the conversations of a Node whose connection ended; the ones it cannot keep are returned, to be stopped.
// The resident registry is published empty at construction, so a gap result lands in the table the next adopt reads.
func (k *assistantKeeper) keep(owner *Node, procs map[string]*assistantProc) (stop []*assistantProc) {
	k.mu.Lock()
	defer k.mu.Unlock()
	// handOverAssistants holds owner.mu. Preserve recognition of existing gate and CLI commands, but none of their allows.
	// A first failure can arrive between keep and adopt; it writes the shared recovery registry under its lock.
	owner.policy.Invalidate()
	snapshot := owner.policy.Snapshot()
	k.policy = &snapshot
	k.launches.Merge(owner.policy.Launches())
	for id, p := range procs {
		if (p.agent == "claude" || p.agent == "codex" || p.agent == traexAgent) && p.attributable() {
			k.procs[id] = p
		} else {
			k.rememberPendingTaskStopLocked(p)
			keepLaunch(&k.launches, p)
			stop = append(stop, p)
		}
	}
	return stop
}

// keepFallbacks takes an ended connection's holds on a fallback, and the models found unavailable, for the next one:
// a hub restart does not move the conversations back onto a model that refused them or does not exist. The caller holds the owner's mu (the order keep takes them in).
func (k *assistantKeeper) keepFallbacks(fallbacks map[string]*assistantFallback, unavailable map[string]time.Time) {
	if len(fallbacks) == 0 && len(unavailable) == 0 {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(fallbacks) > 0 && k.fallbacks == nil {
		k.fallbacks = map[string]*assistantFallback{}
	}
	for id, f := range fallbacks {
		k.fallbacks[id] = f
	}
	if len(unavailable) > 0 && k.unavailable == nil {
		k.unavailable = map[string]time.Time{}
	}
	for key, until := range unavailable {
		k.unavailable[key] = until
	}
}

var assistantAdoptBeforeInstallGate func(*assistantProc) // test seam: process dies between the attributable check and install (#33387 W5-5b)

// adopt hands what is kept to the Node serving the new connection, including the remaining per-model retry budget.
func (k *assistantKeeper) adopt(n *Node) []*assistantProc {
	k.mu.Lock()
	kept := maps.Clone(k.procs)
	fallbacks, unavailable := k.fallbacks, k.unavailable
	k.fallbacks, k.unavailable = nil, nil
	snapshot := k.policy
	k.policy = nil
	k.mu.Unlock()
	if snapshot != nil {
		n.policy.Handover(*snapshot)
	}
	if len(unavailable) > 0 {
		n.mu.Lock()
		if n.unavailable == nil {
			n.unavailable = map[string]time.Time{}
		}
		for key, until := range unavailable {
			n.unavailable[key] = until
		}
		n.mu.Unlock()
	}
	if len(fallbacks) > 0 {
		n.mu.Lock()
		if n.fallbacks == nil {
			n.fallbacks = map[string]*assistantFallback{}
		}
		for id, f := range fallbacks {
			n.fallbacks[id] = f
		}
		n.mu.Unlock()
	}
	reg := n.recoveryReg()
	var out []*assistantProc
	var resume []adoptedFailure
	for id, p := range kept {
		// Shared resident registry: adopt migrates chain fields only, never the dying Node's mutex (n->k->reg).
		n.mu.Lock()
		k.mu.Lock()
		if k.procs[id] != p || !p.attributable() {
			if k.procs[id] == p {
				k.rememberPendingTaskStopLocked(p)
				keepLaunch(&n.policy, p)
				delete(k.procs, id)
				reg.DeleteIf(id, func(r *assistantTurnRecovery) bool { return r.proc == p }, nil)
			}
			k.mu.Unlock()
			n.mu.Unlock()
			continue
		}
		p.mu.Lock()
		busy := p.busy
		p.mu.Unlock()
		var r *assistantTurnRecovery
		var pending *assistantPendingFailure
		reg.Lock()
		table := reg.Table()
		r = table[id]
		if r != nil {
			pending = r.pending
			if r.finished || (!busy && pending == nil) { // completed between handover and adoption
				delete(table, id)
				r = nil
			} else { // pending stays until resumeAdoptedFailures; it still holds the turn
				r.running, r.done, r.proc = false, nil, p
			}
		}
		reg.Unlock()
		if assistantAdoptBeforeInstallGate != nil {
			assistantAdoptBeforeInstallGate(p)
		}
		installed := n.installAdoptedLocked(id, p)
		if !installed {
			k.rememberPendingTaskStopLocked(p)
			keepLaunch(&n.policy, p)
			if r != nil {
				reg.DeleteIf(id, func(v *assistantTurnRecovery) bool { return v == r }, nil)
			} // exact chain only, not a replacement
		}
		delete(k.procs, id)
		k.mu.Unlock()
		n.mu.Unlock()
		if !installed { // the dead process is absent from n's tables; its row was dropped above, so the exit path has nothing to finish
			continue
		}
		out = append(out, p)
		if pending != nil && r != nil {
			resume = append(resume, adoptedFailure{p, r, pending})
		}
	}
	n.mu.Lock()
	k.mu.Lock()
	// Last, so a process that exited while this ran (forget) is in it too.
	// The keeper's, from this process's own connections, goes first over what the new Node read from the record.
	n.policy.Adopt(&k.launches)
	k.mu.Unlock()
	n.adoptedFailures = append(n.adoptedFailures, resume...)
	n.mu.Unlock()
	return out
}

// installAdoptedLocked makes n owner of a kept process and registers it unless it exited meanwhile (false; n.mu held);
// the caller drops this process's own chain on false. Exit (detachReaped) marks reaped before reading its owner, and
// this reads reaped after binding: either it excludes the process or the exit removes it once n.mu frees. A dead
// process must never stay in the directory/provisional index (pid reuse names the conversation; localAssistantRoots).
func (n *Node) installAdoptedLocked(id string, p *assistantProc) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.owner.Bind(n)
	if !p.attributable() {
		return false
	}
	var key string
	if p.cx != nil {
		key = p.cx.key
	}
	n.processes.Register(id, key, p)
	return true
}

// adoptedFailure is a failed turn a handover carried, with its recovery and the result to resume it from.
type adoptedFailure struct {
	p       *assistantProc
	r       *assistantTurnRecovery
	failure *assistantPendingFailure
}

// resumeAdoptedFailures continues the failures adopt carried once session state has loaded (startState): an earlier send
// would read empty state and write it back (#3495). Without state, or when a failure cannot continue, publish it final.
func (n *Node) resumeAdoptedFailures(loaded bool) {
	n.mu.Lock()
	resume := n.adoptedFailures
	n.adoptedFailures = nil
	n.mu.Unlock()
	for _, item := range resume {
		n.mu.Lock()
		if n.recoveryReg().Lookup(item.p.id) == item.r {
			item.r.pending = nil // going on from it now
		}
		n.mu.Unlock()
		if !loaded || !n.recoverAssistantResultFor(item.p, item.r, true, item.failure.text, item.failure.kinds...) {
			n.finishAssistantRecovery(item.p, item.r)
		}
	}
}

// forget drops a kept process that exited before adoption and removes only its own recovery row; a replacement's chain stays.
func (k *assistantKeeper) forget(p *assistantProc) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.procs[p.id] == p {
		k.rememberPendingTaskStopLocked(p)
		keepLaunch(&k.launches, p)
		delete(k.procs, p.id)
		k.recovery.DeleteIf(p.id, func(r *assistantTurnRecovery) bool { return r.proc == p }, nil) // only this proc's chain; a replacement's row stays
	}
}

func (k *assistantKeeper) rememberPendingTaskStopLocked(p *assistantProc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.taskStopPending {
		k.rememberTaskStopLocked(p)
	}
}

func (k *assistantKeeper) rememberTaskStopLocked(p *assistantProc) {
	if k.stoppedTasks == nil {
		k.stoppedTasks = make(map[string]*assistantProc)
	}
	k.stoppedTasks[p.id] = p
}

// ownerOr is the Node a process reports to: the one serving the hub now if it was taken over, else n (which started
// it).
func (p *assistantProc) ownerOr(n *Node) *Node {
	if o := p.owner.Load(); o != nil {
		return o
	}
	return n
}

// resumeAssistants: the new-connection Node took kept conversations over. Their state goes to the hub (nothing told
// was lost; this Node starts from the hub's), and in-flight text is sent again so a reconnecting app sees the answer continue.
func (n *Node) resumeAssistants(adopted []*assistantProc) {
	n.persistAdoptedCodexTasks(adopted)
	for _, p := range adopted {
		p.mu.Lock()
		tasks := append([]string(nil), p.tasks...)
		text := p.partial.String()
		busy := p.busy
		p.mu.Unlock()
		if p.cx != nil {
			p.cx.scheduleTaskSync(false)
		} else {
			n.rememberTasks(p.id, tasks)
		}
		if busy && text != "" {
			n.emitDelta(p.id, text)
		}
	}
	if len(adopted) > 0 {
		n.logger.Printf("took over %d running conversations from the last hub connection", len(adopted))
		n.notifySessions()
	}
}

func (n *Node) persistAdoptedCodexTasks(adopted []*assistantProc) {
	for _, p := range adopted {
		if p.cx != nil {
			p.cx.updateTaskInventory(func(owner *Node, current, _ bool) bool {
				return current && owner == n && !p.stopped.Load() && !p.taskStopPending &&
					(p.tasksObserved || p.tasks != nil || p.turnInterrupted)
			})
		}
	}
}

func (n *Node) clearKeptStopTaskInventories() {
	k := n.keeper()
	if k == nil {
		return
	}
	n.state.persistMu.Lock()
	defer n.state.persistMu.Unlock()
	n.mu.Lock()
	if n.recoveryClosed {
		n.mu.Unlock()
		return
	}
	k.mu.Lock()
	stopped := k.stoppedTasks
	k.stoppedTasks = nil
	for id, p := range stopped {
		if n.processes.Session(id) != nil && n.processes.Session(id) != p {
			delete(stopped, id)
		}
	}
	k.mu.Unlock()
	n.mu.Unlock()
	for id, p := range stopped {
		n.state.updatePersistLocked(id, backgroundTaskState(p, nil))
	}
}

// handOverAssistants leaves this Node's conversations to the next connection (Serve's end, before the next one
// starts: attach.go waits for it) and stops what cannot be kept.
func (n *Node) handOverAssistants() {
	n.mu.Lock()
	n.recoveryClosed = true
	// The table was published empty at AttachWithTransport before handoff, so gap failures write this same table (#33387).
	snapshot := n.recoveryReg().Clone()
	recovering := make([]string, 0, len(snapshot))
	for id := range snapshot {
		recovering = append(recovering, id)
	}
	n.mu.Unlock()
	for _, id := range recovering {
		for {
			n.mu.Lock()
			r := n.recoveryReg().Lookup(id)
			var done chan struct{}
			if r != nil {
				done = r.done
			}
			n.mu.Unlock()
			if r == nil || done == nil {
				break
			}
			<-done // the active send has delivered or the chain has published its final state; no old sender remains
		}
		// Also serialize with any ordinary in-flight send before the process changes owner.
		unlock := n.execution().Writes().Take(id)
		unlock()
	}
	n.mu.Lock()
	stop := n.keeper().keep(n, n.processes.Drain())
	n.keeper().keepFallbacks(n.fallbacks, n.unavailable)
	n.fallbacks, n.unavailable = nil, nil

	n.mu.Unlock()
	for _, p := range stop {
		p.stop()
	}
}
