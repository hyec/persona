package node

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/host"
	"github.com/nwverse/persona/server/internal/localpath"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexask"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexdaemon"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexhome"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/proto"
)

// A discovered home can be on an offline mount or waiting for a folder permission.
// The OS may leave its open pending indefinitely. Keep one scan per home and bound
// the number of blocked filesystem workers across connections.
var codexHomeScanSlots = make(chan struct{}, codexhome.ScanSlots)

// Keep the runs and lock hold time observed by the rejecting check for the eventual log.
type codexHomeFailure struct {
	reason  string
	scan    *codexHomeRun
	probe   *codexHomeRun
	refresh *rolloutRefresh
	holder  string
	held    time.Duration
}

type codexHomeRun struct {
	done    chan struct{}
	started time.Time
	ok      bool
	absent  bool
}

type codexHomeScan struct {
	run    *codexHomeRun
	fresh  time.Time
	ok     bool
	absent bool
	misses int
}

type codexHomeIndex struct {
	mu           sync.Mutex
	homes        map[string]*codexHomeScan
	probes       map[string]*codexHomeRun
	scanWait     time.Duration // 0 uses codexhome.DefaultScanWait
	listWait     time.Duration // 0 uses codexhome.DefaultListWait
	refreshGrace time.Duration // 0 uses rolloutRefreshGrace
	logf         func(string, ...any)
}

func (i *codexHomeIndex) listBudget() time.Duration {
	if i == nil {
		return codexhome.DefaultListWait
	}
	i.mu.Lock()
	d := i.listWait
	i.mu.Unlock()
	return codexhome.Budget(d, codexhome.DefaultListWait)
}

func (n *Node) codexHomeListBudget() time.Duration {
	if n == nil || n.codices == nil {
		return codexhome.DefaultListWait
	}
	return n.codices.index.listBudget()
}

// Recheck the default home quickly (e.g. before first Codex use); back off
// remembered non-default absent homes so vanished temporary directories do not
// churn scan slots every second.
func (n *Node) codexAbsentBackoff(home string, misses int) time.Duration {
	return codexhome.AbsentBackoff(sameDir(home, n.codexHome()), misses)
}

// indexCodexHome registers both the rollouts and the App's sidebar threads (including
// threads without a rollout). Neither file source can hold up a different home.
func (n *Node) indexCodexHome(home string, deadline time.Time) bool {
	ok, _ := n.codexHomeStatus(home, deadline)
	return ok
}

// codexHomeStatus indexes home within deadline and reports whether it completed cleanly
// and whether the directory was absent (os.ErrNotExist).
func (n *Node) codexHomeStatus(home string, deadline time.Time) (ok, absent bool) {
	ok, absent, _ = n.codexHomeStatusWithFailure(home, deadline)
	return ok, absent
}

func (n *Node) codexHomeStatusWithFailure(home string, deadline time.Time) (ok, absent bool, failure codexHomeFailure) {
	if n == nil || n.codices == nil {
		return true, false, codexHomeFailure{}
	}
	return n.codices.index.scan(home, deadline, func(run *codexHomeRun, misses int) (time.Duration, bool, bool) {
		st, err := os.Stat(home)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return n.codexAbsentBackoff(home, misses+1), true, true
			}
			// Propagate permission, mount, or I/O failures as unavailable without caching a fresh failure.
			return 0, false, false
		}
		if !st.IsDir() {
			return 0, false, false
		}
		n.registerRollouts(home, run)
		n.registerCodexAppThreads(home, nil)
		return time.Second, true, false
	}, func() <-chan struct{} {
		return rolloutCacheFor(home).titles.Warm(home)
	})
}

// codexHomeReadable reports whether home completed bounded indexing and exists on disk.
// Callers that open files or directories inside discovered Codex homes use this guard so a
// folder waiting on OS permission or an offline mount cannot stall RPCs or background sweeps.
func (n *Node) codexHomeReadable(home string, deadline time.Time) bool {
	ok, absent := n.codexHomeStatus(home, deadline)
	return ok && !absent
}

// A list can use a previously verified home while a rollout refresh or home scan is within the grace period.
// A confirmed absent home is a completed check (ok=true, absent=true). A live pane can still use its app-server.
// App DB reads and other index work still go through the bounded home worker.
func (n *Node) codexListHomeStatus(home string, deadline time.Time, pass *rolloutRound) (ok, absent bool, failure codexHomeFailure) {
	if pass == nil || n == nil || n.codices == nil {
		return n.codexHomeStatusWithFailure(home, deadline)
	}
	if pass.homeUnavailable(home) {
		return false, false, codexHomeFailure{}
	}
	if pass.rolloutSnapshots[home] != nil {
		return true, false, codexHomeFailure{}
	}
	c := rolloutCacheFor(home)
	useRefresh := func(refresh *rolloutRefresh) codexHomeFailure {
		holder, held := c.lockHolder()
		refreshFailure := pass.useRolloutRefresh(home, refresh)
		if refreshFailure.reason != "" {
			refreshFailure.holder, refreshFailure.held = holder, held
		}
		return refreshFailure
	}
	if refresh := c.refresh.Load(); refresh != nil {
		// A fresh index timestamp cannot clear a rollout refresh that has itself stalled.
		failure = useRefresh(refresh)
		return failure.reason == "", false, failure
	}
	ok, absent, failure = n.codexHomeStatusWithFailure(home, deadline)
	if ok {
		return ok, absent, failure
	}
	// The bounded call can start a rollout refresh itself and return while it is still running.
	if refresh := c.refresh.Load(); refresh != nil {
		failure = useRefresh(refresh)
		return failure.reason == "", absent, failure
	}
	if failure.scan == nil {
		return false, absent, failure
	}
	if !c.tryLock("codexListHomeStatus") {
		failure.holder, failure.held = c.lockHolder()
		return false, absent, failure
	}
	snapshot, titles := c.completed, c.titles.Published()
	c.unlock()
	if snapshot == nil || !n.codices.index.canUseRolloutSnapshotForScan(home, failure.scan) {
		return false, absent, failure
	}
	pass.pinRolloutSnapshot(home, snapshot, titles)
	return true, false, codexHomeFailure{}
}

// scan reports a run only when its wait timed out. The worker preserves the last completed
// result in s.ok and s.absent until it publishes the new result and clears s.run.
func (i *codexHomeIndex) canUseRolloutSnapshotForScan(home string, run *codexHomeRun) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	s := i.homes[home]
	if s == nil {
		return false
	}
	return codexhome.CanUseSnapshotForScan(i.hasVerifiedRolloutHomeLocked(home, s), s.run == run,
		time.Since(run.started), codexhome.Budget(i.refreshGrace, codexhome.DefaultGrace))
}

func (i *codexHomeIndex) canUseRolloutSnapshotForBusyCache(home string, held time.Duration) bool {
	if i == nil {
		return false
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	s := i.homes[home]
	grace := codexhome.Budget(i.refreshGrace, codexhome.DefaultGrace)
	// Brief cache contention cannot mask a home index run that has already exceeded its own grace.
	var runAge time.Duration
	hasRun := s != nil && s.run != nil
	if hasRun {
		runAge = time.Since(s.run.started)
	}
	return codexhome.CanUseSnapshotForBusyCache(i.hasVerifiedRolloutHomeLocked(home, s), held, runAge, grace, hasRun)
}

func (i *codexHomeIndex) hasVerifiedRolloutHomeLocked(home string, s *codexHomeScan) bool {
	return codexhome.VerifiedHome(s != nil && s.ok, s != nil && s.absent, i.probes[home] != nil)
}

func (i *codexHomeIndex) rolloutSnapshotFailure(home string, refresh *rolloutRefresh) codexHomeFailure {
	failure := codexHomeFailure{refresh: refresh}
	if refresh.previous == nil {
		failure.reason = codexhome.EvaluateRefreshSnapshot(false, codexhome.SnapshotFacts{})
		return failure
	}
	if i == nil {
		failure.reason = codexhome.ReasonNoIndexSnapshot
		return failure
	}
	i.mu.Lock()
	now := time.Now()
	s := i.homes[home]
	failure.probe = i.probes[home]
	if s != nil {
		failure.scan = s.run
	}
	var freshUntil time.Time
	var runStart time.Time
	hasRun := s != nil && s.run != nil
	if s != nil {
		freshUntil = s.fresh
	}
	if hasRun {
		runStart = s.run.started
	}
	facts := codexhome.NewSnapshotFacts(
		now, refresh.started, codexhome.Budget(i.refreshGrace, codexhome.DefaultGrace), codexhome.Budget(i.scanWait, codexhome.DefaultScanWait),
		s != nil, s != nil && s.ok, s != nil && s.absent, freshUntil,
		failure.probe != nil, hasRun, runStart, hasRun && s.run == refresh.indexRun)
	i.mu.Unlock()
	failure.reason = codexhome.EvaluateRefreshSnapshot(true, facts)
	return failure
}

func (i *codexHomeIndex) logUnavailable(home string, failure codexHomeFailure) {
	if i == nil || i.logf == nil || failure.reason == "" {
		return
	}
	c := rolloutCacheFor(home)
	now := time.Now()
	allowed, suppressed := c.unavailableLog.Allow(now, time.Minute)
	if !allowed {
		return
	}

	i.mu.Lock()
	if s := i.homes[home]; failure.scan == nil && s != nil {
		failure.scan = s.run
	}
	if failure.probe == nil {
		failure.probe = i.probes[home]
	}
	i.mu.Unlock()
	// The cache's data mutex may be held by the very I/O we are reporting.
	var rows int
	if snapshot := c.published.Load(); snapshot != nil {
		rows = len(snapshot.rollouts)
	}
	if failure.refresh == nil {
		failure.refresh = c.refresh.Load()
	}
	var refreshStarted time.Time
	if refresh := failure.refresh; refresh != nil {
		refreshStarted = refresh.started
		if failure.scan == nil {
			failure.scan = refresh.indexRun
		}
		rows = 0
		if refresh.previous != nil {
			rows = len(refresh.previous.rollouts)
		}
	}
	var scanStarted, probeStarted time.Time
	if failure.scan != nil {
		scanStarted = failure.scan.started
	}
	if failure.probe != nil {
		probeStarted = failure.probe.started
	}
	i.logf("%s", codexhome.UnavailableLogLine(codexhome.NewUnavailableLogInfo(
		home, failure.reason, failure.holder, failure.held, rows, suppressed, now,
		scanStarted, probeStarted, refreshStarted,
	)))
}

// codexHomeStalled reports whether home already has a scan or probe that overran its wait
// budget and has not completed yet.
func (n *Node) codexHomeStalled(home string) bool {
	return n != nil && n.codices != nil && home != "" && n.codices.index.stalled(home)
}

// codexHomeKnownAbsent reports whether a fresh bounded scan already confirmed home does not exist.
func (n *Node) codexHomeKnownAbsent(home string) bool {
	if n == nil || n.codices == nil || home == "" {
		return false
	}
	i := &n.codices.index
	i.mu.Lock()
	defer i.mu.Unlock()
	s := i.homes[home]
	return s != nil && s.ok && s.absent && time.Now().Before(s.fresh)
}

// codexHomeOf returns the registered home for id, falling back to the node's default Codex home.
func (n *Node) codexHomeOf(id string) string {
	src, _ := n.codexSource(id)
	return firstNonEmpty(src.home, n.codexHome())
}

// A live pane is decorated before the history rows, sometimes between host refreshes.
// Do not re-enter a filesystem read that is stalled or held by an unverified reader.
// A usable rollout snapshot defers pane decoration while keeping history available.
func (n *Node) liveCodexHomeReady(id string, deadline time.Time, pass *rolloutRound) bool {
	src, ok := n.codexSource(id)
	if !ok {
		// A pane can already have its own transcript before its home is in
		// the Codex registry. The normal transcript lookup revalidates that
		// path; it needs no inferred home or new public identity here.
		n.mu.Lock()
		path := n.localTranscripts.Paths().Path(id)
		n.mu.Unlock()
		return path != ""
	}
	if pass.homeUnavailable(src.home) || pass != nil && pass.rolloutSnapshots[src.home] != nil {
		return false
	}
	c := rolloutCacheFor(src.home)
	if !c.tryLock("liveCodexHomeReady.freshness") {
		c.useRolloutSnapshotOnContention(src.home, pass)
		return false
	}
	fresh := src.path != "" && time.Since(c.at) < rolloutScanInterval
	c.unlock()
	if fresh {
		return true // the pane lookup just read this home; unrelated history work cannot take its slot
	}
	if ok, _, failure := n.codexListHomeStatus(src.home, deadline, pass); !ok {
		pass.markHomeUnavailable(src.home, failure)
		return false
	}
	if pass != nil && pass.rolloutSnapshots[src.home] != nil {
		return false
	}
	if !c.tryLock("liveCodexHomeReady.recheck") {
		c.useRolloutSnapshotOnContention(src.home, pass)
		return false
	}
	c.unlock()
	return true
}

// firstMessageRollouts reads the completed index. A start polls until its first
// message appears, so it can pass a busy home and check again on the next look.
func (n *Node) firstMessageRollouts(home string, deadline time.Time) []codexRollout {
	if n.codices == nil {
		return rollouts(home)
	}
	c := rolloutCacheFor(home)
	if !c.tryLock("firstMessageRollouts.freshness") {
		return nil
	}
	if c.completed != nil && time.Since(c.at) < rolloutScanInterval {
		list := c.completed.rollouts
		c.unlock()
		return list
	}
	c.unlock()
	// The rollout cache may have been invalidated since the last catalog check.
	// Reusing an older, incomplete list could turn two candidate threads into one.
	i := &n.codices.index
	i.mu.Lock()
	if s := i.homes[home]; s != nil && s.run == nil {
		s.fresh = time.Time{}
	}
	i.mu.Unlock()
	if !n.indexCodexHome(home, deadline) {
		return nil
	}
	if !c.tryLock("firstMessageRollouts.recheck") {
		return nil
	}
	defer c.unlock()
	if c.completed == nil {
		return nil
	}
	return c.completed.rollouts
}

// available waits only for the first short look. Once a scan overruns its budget,
// later lists pass it immediately. A completed scan is used by the next list.
func (i *codexHomeIndex) available(home string, deadline time.Time, scan func() (time.Duration, bool)) bool {
	ok, _, _ := i.scan(home, deadline, func(*codexHomeRun, int) (time.Duration, bool, bool) {
		freshFor, ok := scan()
		return freshFor, ok, false
	}, nil)
	return ok
}

func (i *codexHomeIndex) scan(home string, deadline time.Time, fn func(*codexHomeRun, int) (time.Duration, bool, bool), warmTitles func() <-chan struct{}) (ok, absent bool, failure codexHomeFailure) {
	i.mu.Lock()
	if i.homes == nil {
		i.homes = make(map[string]*codexHomeScan)
	}
	s := i.homes[home]
	if s == nil {
		s = &codexHomeScan{}
		i.homes[home] = s
	}
	now := time.Now()
	scanWait := codexhome.Budget(i.scanWait, codexhome.DefaultScanWait)
	if p := i.probes[home]; p != nil {
		reason := codexhome.ReasonProbeRunning
		if now.Sub(p.started) >= scanWait {
			reason = codexhome.ReasonStall
		}
		i.mu.Unlock()
		return false, false, codexHomeFailure{reason: reason, probe: p}
	}
	if now.Before(s.fresh) {
		ok, absent := s.ok, s.absent
		i.mu.Unlock()
		return ok, absent, codexHomeFailure{reason: codexhome.CompletedReason(ok)}
	}
	var firstTitles <-chan struct{}
	if s.run == nil {
		select {
		case codexHomeScanSlots <- struct{}{}:
		default:
			i.mu.Unlock()
			return false, false, codexHomeFailure{reason: codexhome.ReasonWorkerSlotsBusy}
		}
		prevMisses := s.misses
		run := &codexHomeRun{done: make(chan struct{}), started: now}
		s.run = run
		go func() {
			defer func() { <-codexHomeScanSlots }()
			freshFor, ok, absent := fn(run, prevMisses)
			if ok && !absent && warmTitles != nil {
				firstTitles = warmTitles()
			}
			run.ok = ok
			run.absent = absent
			i.mu.Lock()
			// The cache-transition rule lives in codexhome (W9-A5a).
			completion := codexhome.ApplyScanResult(ok, absent, freshFor, prevMisses, time.Now())
			s.fresh = completion.FreshUntil
			s.misses = completion.Misses
			s.ok = ok
			s.absent = absent
			if s.run == run {
				s.run = nil
			}
			close(run.done)
			i.mu.Unlock()
		}()
	}
	run := s.run
	i.mu.Unlock()
	if !localpath.WaitWithin(run.done, run.started, deadline, scanWait) {
		return false, false, codexHomeFailure{reason: codexhome.WaitReason(run.started, deadline, scanWait), scan: run}
	}
	// The caller that started a cold scan can see its initial title within the same
	// budget. This wait never changes the verified home result.
	if firstTitles != nil {
		localpath.WaitWithin(firstTitles, run.started, deadline, scanWait)
	}
	return run.ok, run.absent, codexHomeFailure{reason: codexhome.CompletedReason(run.ok)}
}

func (i *codexHomeIndex) stalled(home string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	scanWait := codexhome.Budget(i.scanWait, codexhome.DefaultScanWait)
	now := time.Now()
	if s := i.homes[home]; s != nil && s.run != nil && codexhome.Overdue(s.run.started, now, scanWait) {
		return true
	}
	if p := i.probes[home]; p != nil && codexhome.Overdue(p.started, now, scanWait) {
		return true
	}
	return false
}

// probe runs one read-only filesystem probe for home inside the shared bounded worker pool
// without mutating the Codex thread registry. If a previous scan or probe for home is already
// blocked, probe returns immediately so callers never accumulate stuck workers per home.
func (i *codexHomeIndex) probe(home string, deadline time.Time, fn func() []string) ([]string, bool) {
	out, failure := i.probeWithFailure(home, deadline, fn)
	return out, failure.reason == ""
}

func (i *codexHomeIndex) probeWithFailure(home string, deadline time.Time, fn func() []string) ([]string, codexHomeFailure) {
	i.mu.Lock()
	scanWait := codexhome.Budget(i.scanWait, codexhome.DefaultScanWait)
	if s := i.homes[home]; s != nil && s.run != nil {
		run := s.run
		i.mu.Unlock()
		if !localpath.WaitWithin(run.done, run.started, deadline, scanWait) {
			return nil, codexHomeFailure{reason: codexhome.WaitReason(run.started, deadline, scanWait), scan: run}
		}
		if !run.ok {
			return nil, codexHomeFailure{reason: codexhome.ReasonError}
		}
		i.mu.Lock()
	}
	if i.probes == nil {
		i.probes = make(map[string]*codexHomeRun)
	}
	if p := i.probes[home]; p != nil {
		reason := codexhome.ReasonProbeRunning
		if time.Since(p.started) >= scanWait {
			reason = codexhome.ReasonStall
		}
		i.mu.Unlock()
		return nil, codexHomeFailure{reason: reason, probe: p}
	}
	select {
	case codexHomeScanSlots <- struct{}{}:
	default:
		i.mu.Unlock()
		return nil, codexHomeFailure{reason: codexhome.ReasonWorkerSlotsBusy}
	}
	run := &codexHomeRun{done: make(chan struct{}), started: time.Now()}
	i.probes[home] = run
	i.mu.Unlock()
	var out []string
	go func() {
		defer func() { <-codexHomeScanSlots }()
		out = fn()
		i.mu.Lock()
		if i.probes[home] == run {
			delete(i.probes, home)
		}
		close(run.done)
		i.mu.Unlock()
	}()
	if !localpath.WaitWithin(run.done, run.started, deadline, scanWait) {
		return nil, codexHomeFailure{reason: codexhome.WaitReason(run.started, deadline, scanWait), probe: run}
	}
	return out, codexHomeFailure{}
}

// A home which is slow to scan retains the identity and context the node last confirmed.
// Historical display data stays separate from current ownership and operation authority.
func (n *Node) unavailableCodexRow(s proto.Session) proto.Session {
	var ownerThread remoteThread
	row := codexhome.UnavailableRow(s, codexhome.NewRowPorts(
		func(id string) (codexhome.AgentSnapshot, bool) {
			agent, live := n.agent(id)
			return codexhome.NewAgentSnapshot(agent.Agent, agent.PaneID, agent.TabID, agent.WorkspaceID, agent.AgentStatus), live
		},
		func(id string) (codexhome.OwnerSnapshot, bool) {
			owner, thread, err := n.codexOwner(id)
			if err != nil {
				return codexhome.OwnerSnapshot{}, false
			}
			ownerThread = thread
			edit, sendNow := ownerQueueControls(owner, thread)
			return codexhome.NewOwnerSnapshot(owner.spec.ID, thread.status, thread.parent, thread.turn,
				thread.title, thread.cwd, thread.model, thread.effort, thread.joined, edit, sendNow), true
		},
		n.withdrawnQueuedIDs,
		nativeCodexPaneCapabilities,
	))
	row.Plan = s.Plan
	ownerThread.checklist.Apply(&row, time.Time{})
	return row
}

// codexCLI is Codex in a terminal. Its own threads and app-servers are listed by codexSessionsIn.
type codexCLI struct{ plainCLI }

func (c codexCLI) owner(m paneSend) paneOwner {
	return codexSend{paneSend: m, waitsForPaste: c.n.codexPaste.Waits}
}
func (codexCLI) live(r *listedPane) liveRow                 { return &codexPaneRow{listedPane: r} }
func (codexCLI) resumable() bool                            { return true }
func (codexCLI) restored(s *proto.Session, st sessionState) { showReadonlyAsPlan(s, st) }
func (c codexCLI) toolLoop(s *proto.Session, pass *listRound) {
	s.ToolLoop = c.n.toolLoopOfIn(s.SessionID, pass)
}

func (c codexCLI) contextSources(s *proto.Session, detail bool) (profile, transcriptPath string, tools, deferred []string) {
	if detail {
		transcriptPath = c.n.transcriptPath(s.SessionID)
	}
	return c.n.codexHomeOf(s.SessionID), transcriptPath, nil, nil
}

// fillWindow keeps the window the Codex service/rollout recorded: the managed launcher catalog must not overwrite
// the native value.
func (codexCLI) fillWindow(*proto.Session, *agyRound) {}

// findRollout is this source's current rollout path for the session.
func (c codexCLI) findRollout(id string, pass *listRound) string {
	return c.n.codexPathIn(id, pass.rolloutFacts())
}

// codexPaneRow is the row of a live Codex pane, of the thread in home.
type codexPaneRow struct {
	*listedPane
	home string
}

// status waits for the home first: a turn may start meanwhile.
func (r *codexPaneRow) status() bool {
	if r.n.codices != nil && !isCodexWaitID(r.id) {
		r.home = r.n.codexHomeOf(r.id)
	}
	if r.home != "" && (r.pane.Kind == host.Herdr || r.pane.Kind == host.HerdrCore) && !r.n.liveCodexHomeReady(r.id, r.deadline, r.pass.rolloutFacts()) {
		return r.lastKnown()
	}
	return r.listedPane.status()
}

func (r *codexPaneRow) identify() bool {
	n, s := r.n, &r.s
	if isCodexWaitID(r.id) { // opened with no first message: no thread, no transcript yet (codex_waiting.go)
		n.placeIn(s, r.a)
		codexWaitRow(s, r.a)
		if w := n.panes.View().WaitByID(r.id); w != nil {
			s.UpdatedAt = w.Began().UTC()
			if w.Manual() && s.HerdrTabName() != "" {
				s.Title = s.HerdrTabName()
			}
		}
		n.decorateIn(s, r.pass)
		return false
	}
	title, ok := n.codexTitleIn(r.id, r.pass.rolloutFacts())
	if !ok {
		return r.lastKnown()
	}
	if r.pane.Kind != host.Botmux {
		s.Title = title                                     // the terminal title is "dots | codex | Ready"
		s.CodexRoute, s.CodexRouteNote = n.codexRoute(r.id) // codex_daemon.go
	} else if title != "" {
		s.Title = title
	}
	return true
}

func (r *codexPaneRow) placed() bool {
	if r.s.Status == proto.StatusWorking && r.n.codexTurnOverIn(r.id, time.Now(), r.pass) {
		r.s.Status = proto.StatusDone
	}
	return r.readable()
}

func (r *codexPaneRow) readable() bool {
	if r.home != "" && r.pass.rolloutFacts().homeUnavailable(r.home) {
		return r.lastKnown()
	}
	return true
}

// lastKnown makes the row what the node last knew of the thread: its home cannot be read in this rebuild.
func (r *codexPaneRow) lastKnown() (more bool) {
	last, ok := r.n.lastCodexRow(r.id)
	if !ok {
		last = proto.Session{SessionID: r.id, Agent: r.a.Agent, Cwd: r.s.Cwd, Title: r.a.Title}
	}
	r.s = r.n.unavailableCodexRow(last)
	r.pass.codexFacts().markRowUnavailable(r.id)
	return false
}

func (r *codexPaneRow) dialog(string) string {
	if !codexask.RestingPane(r.pane, r.s.Status) {
		return ""
	}
	r.watched = true
	return r.n.restingDialogOn(r.id, r.a.PaneID, true)
}

// settled shows what the thread's app-server suggests to send next.
func (r *codexPaneRow) settled() {
	if s := &r.s; nodeassistant.CodexAppServerSuggestionEligible(s.Suggestion, s.CodexRoute, codexdaemon.RouteAppServer, s.Status) {
		if s.Suggestion = r.n.listPolicy.Suggestions().Text(r.id); s.Suggestion == "" && r.n.listPolicy.Suggestions().Pending(r.id) {
			s.SetNativeSuggestionPending(true)
		}
	}
}

func (r *codexPaneRow) said(m quickMeta) (title, model string) { return "", m.model }
func (r *codexPaneRow) modes()                                 {} // merge puts them, with the owner's

func (r *codexPaneRow) workingOverBlocked(ctx context.Context, since time.Time) bool {
	return r.n.codexRolloutWorkingOverBlocked(ctx, r.id, r.a.PaneID, r.path, r.meta, since, r.now)
}

func (r *codexPaneRow) merge() {
	if o := r.n.codexHook(r.id); o.pane == r.a.PaneID && r.pane.Kind != host.Botmux {
		if _, _, err := r.n.codexOwner(r.id); err == errCodexNoOwner {
			o.apply(&r.s, r.meta)
		}
	}
	r.n.codexPaneControls(&r.s, r.meta)
	r.introducedAs(r.id)
}

func (r *codexPaneRow) archived() bool {
	facts := r.pass.codexFacts()
	return !facts.rowUnavailable(r.id) && r.n.codexSessionArchived(r.id, facts)
}

func (r *codexPaneRow) decorated() {
	// A node restart loses in-memory picks. Only a native model change in this
	// terminal's rollout can supersede its launch choice, never a reply's model.
	if s, at := &r.s, r.meta.codexModelSwitchAt; s.CodexRoute == codexdaemon.RouteTerminal && s.RequestedModel != nil &&
		!at.IsZero() && s.Model == r.meta.model && s.Model != *s.RequestedModel {
		if st, ok := r.n.state.personaStart(r.id); ok && !at.Before(st.StartedAt) {
			model := r.meta.model
			s.RequestedModel = &model
		}
	}
	r.pass.codexFacts().keepLiveRow(r.s)
}
