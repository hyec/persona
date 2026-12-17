package node

import (
	"context"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/agentexec/codex/codexdesktop"
	"github.com/nwverse/persona/server/internal/proto"
)

// codexQueueCacheTTL bounds how long a projected app-server queue is shown without a
// thread/queue/changed refresh. Session listing reads this cache only (never an RPC on the
// hot path); a queue/add updates it immediately and queue/changed refreshes it async (#21867).
var codexQueueCacheTTL = 30 * time.Second

type codexQueueCacheEntry struct {
	at    time.Time
	texts []string
}

type codexQueueRefreshState struct {
	repoll bool
	remote *codexRemote
	done   chan struct{}
}

// codexQueueCache keeps the latest `thread/queue/list` texts per Codex thread for projection
// into proto.Session.Queued. Node restarts start empty; the next add/changed/list repopulates.
type codexQueueCache struct {
	initOnce   sync.Once
	mu         sync.Mutex
	m          map[string]codexQueueCacheEntry
	gens       map[string]uint64
	refreshing map[string]*codexQueueRefreshState
}

func (q *codexQueueCache) init() {
	q.initOnce.Do(func() {
		q.m = map[string]codexQueueCacheEntry{}
		q.gens = map[string]uint64{}
		q.refreshing = map[string]*codexQueueRefreshState{}
	})
}

func (n *Node) codexQueueStore() *codexQueueCache {
	n.codexQueues.init()
	return &n.codexQueues
}

// rememberCodexQueueTexts replaces the projected queue texts for a thread. A nil/empty slice
// records an empty queue (so a deletion clears stale rows) until the TTL passes.
func (n *Node) rememberCodexQueueTexts(threadID string, texts []string) {
	if threadID == "" {
		return
	}
	cp := append([]string(nil), texts...)
	q := n.codexQueueStore()
	q.mu.Lock()
	q.m[threadID] = codexQueueCacheEntry{at: time.Now(), texts: cp}
	q.gens[threadID]++
	q.mu.Unlock()
}

// appendCodexQueueText gives an immediately queued follow-up a row before the async
// authoritative list refresh lands.
func (n *Node) appendCodexQueueText(threadID, text string) {
	if threadID == "" || text == "" {
		return
	}
	now := time.Now()
	q := n.codexQueueStore()
	q.mu.Lock()
	e := q.m[threadID]
	if e.at.IsZero() || now.Sub(e.at) > codexQueueCacheTTL {
		e.texts = nil
	}
	e.at = now
	e.texts = append(append([]string(nil), e.texts...), text)
	q.m[threadID] = e
	q.gens[threadID]++
	q.mu.Unlock()
}

// codexCachedQueue returns the fresh projected queue for the thread and reports whether a fresh
// cache entry exists (distinguishing an empty cached queue from an absent or expired one).
func (n *Node) codexCachedQueue(threadID string) ([]string, bool) {
	if threadID == "" {
		return nil, false
	}
	q := n.codexQueueStore()
	q.mu.Lock()
	e, ok := q.m[threadID]
	q.mu.Unlock()
	if !ok || time.Since(e.at) > codexQueueCacheTTL {
		return nil, false
	}
	return append([]string(nil), e.texts...), true
}

// codexQueuedTexts returns the fresh projected queue for the thread, or nil when absent/stale.
func (n *Node) codexQueuedTexts(threadID string) []string {
	texts, _ := n.codexCachedQueue(threadID)
	return texts
}

// codexTerminalQueueDispatch decides whether sendLocked must route a Codex follow-up on the
// manager-leased terminal route through the app-server persistent queue instead of typing it
// into the TUI (#21867). It enforces the #18551 lease fencing first: a terminal route whose
// live pane no longer matches is route_unavailable even when an app-server owner exists.
func (n *Node) codexTerminalQueueDispatch(ctx context.Context, id, kind string) (bool, error) {
	if kind != "codex" {
		return false, nil
	}
	route, routed := sessionRouteFrom(ctx)
	if !routed || route.Kind != proto.SessionRouteTerminal {
		return false, nil
	}
	if _, err := n.paneForRoute(id, route); err != nil {
		return false, err
	}
	return n.codexBusyAppServerRoute(id), nil
}

// codexBusyAppServerRoute reports whether a ready shared app-server currently tracks an
// active/blocked turn for the session. It is the narrow gate that moves a terminal-route
// busy follow-up onto thread/queue/add instead of typing into the TUI (#21867).
func (n *Node) codexBusyAppServerRoute(id string) bool {
	c, t, err := n.codexOwner(id)
	if err != nil || c == nil || c.wire == nil || t.id == "" {
		return false
	}
	return t.status == proto.StatusWorking || t.status == proto.StatusBlocked || t.turn != ""
}

// refreshCodexQueueFromWire lists every queue page for one live remote and replaces the
// cached projection. Called from the queue/changed notification and after queue mutations; it
// coalesces per-thread refreshes and fences stale responses against newer writes/triggers
// without blocking session listing.
func (n *Node) refreshCodexQueueFromWire(c *codexRemote, threadID string) {
	if c == nil || c.wire == nil || threadID == "" {
		return
	}
	q := n.codexQueueStore()
	q.mu.Lock()
	if st, active := q.refreshing[threadID]; active {
		st.repoll = true
		st.remote = c
		q.mu.Unlock()
		return
	}
	st := &codexQueueRefreshState{remote: c, done: make(chan struct{})}
	q.refreshing[threadID] = st
	startGen := q.gens[threadID]
	q.mu.Unlock()

	go n.runCodexQueueRefresh(q, threadID, st, c, startGen)
}

func listCodexQueueTexts(c *codexRemote, threadID string) ([]string, error) {
	if c == nil || c.wire == nil {
		return nil, context.Canceled
	}
	baseCtx := c.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 8*time.Second)
	defer cancel()
	entries, err := codexQueueListAll(ctx, c, threadID)
	if err != nil {
		return nil, err
	}
	return codexdesktop.QueueEntryTexts(entries), nil
}

func (n *Node) runCodexQueueRefresh(q *codexQueueCache, threadID string, st *codexQueueRefreshState, curRemote *codexRemote, startGen uint64) {
	defer close(st.done)
	for {
		texts, err := listCodexQueueTexts(curRemote, threadID)

		q.mu.Lock()
		stale := q.gens[threadID] != startGen || st.repoll
		if err == nil && !stale {
			q.m[threadID] = codexQueueCacheEntry{at: time.Now(), texts: texts}
			q.gens[threadID]++
			delete(q.refreshing, threadID)
			q.mu.Unlock()
			n.notifySessionsSoon()
			return
		}
		if st.repoll {
			st.repoll = false
			curRemote = st.remote
			startGen = q.gens[threadID]
			q.mu.Unlock()
			continue
		}
		delete(q.refreshing, threadID)
		q.mu.Unlock()
		return
	}
}
