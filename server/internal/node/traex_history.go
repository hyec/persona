package node

import (
	"context"
	"os"

	"github.com/nwverse/persona/server/internal/node/agentexec/codex/traex"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/sessionhistory"
	"github.com/nwverse/persona/server/internal/sessionhistory/historywire"
)

// traexAgent is the canonical closed-set TRAE family id carried on the node's
// string-typed agent fields. It stays as a thin alias so read-only history and
// pane identification keep naming the family after the in-tree launch path moved
// to the external runtime driver.
const traexAgent = string(proto.DriverFamilyTraex)

// TRAE CLI 0.215 stores new conversations in state_<n>.sqlite and thread_history_<n>.sqlite, without a rollout.
// Reuse the paginated Codex reader: both CLIs store the same ThreadItems. Writer locks still identify the exact
// process and conversation. Subagent histories never become independent terminal conversations.
func (n *Node) traexThreads() map[string]codexAppThread {
	return traexThreadsForHome(n.traexHome())
}

// traexThreadsForHome is codexPaginatedThreads, indirected so tests can count TRAE snapshot rebuilds.
var traexThreadsForHome = codexPaginatedThreads

// traexThreadIn is n.traexThread with the home's paginated snapshot memoized once per list pass (codexListPass): many
// rows asking for a TRAE id then take one snapshot instead of re-acquiring its lock and map each time. A nil pass
// resolves the snapshot directly, exactly as n.traexThread does.
func (n *Node) traexThreadIn(id string, pass *codexListPass) (codexAppThread, bool) {
	t, ok := pass.paginatedThreadOf(codexSource{home: n.traexHome(), thread: id})
	if !ok {
		return codexAppThread{}, false
	}
	t.includeRunning, t.rebuildOnChange = true, true
	return t, traex.Conversation(traex.Thread{ID: t.ID, Source: t.Source})
}

func (n *Node) traexThread(id string) (codexAppThread, bool) {
	t, ok := n.traexThreads()[id]
	t.includeRunning, t.rebuildOnChange = true, true
	return t, ok && traex.Conversation(traex.Thread{ID: t.ID, Source: t.Source})
}

// traexRefreshHistory updates the projected transcript for a live or recently stopped paginated TRAE
// conversation so final reply text and completion timestamps stay attached without projecting cold history.
func (n *Node) traexRefreshHistory(id string) {
	if !validID(id) || n.codexAppHistoryDir() == "" {
		return
	}
	codexPaginatedThreadsFresh(n.traexHome())
	_ = n.refreshCodexAppHistory(id)
}

// Keep a conversation readable and listed after its terminal exits, as for rollout-backed agents.
func (n *Node) traexSessions(seen map[string]bool) []proto.Session {
	return n.traexSessionsIn(seen, nil)
}

func (n *Node) traexSessionsIn(seen map[string]bool, pass *codexListPass) []proto.Session {
	var out []proto.Session
	for id, t := range n.traexThreads() {
		if seen[id] || !traex.Conversation(traex.Thread{ID: t.ID, Source: t.Source}) {
			continue
		}
		s := traex.OfflineSession(id, t.Title, t.Cwd, t.Model, t.Effort, codexRouteTerminal, t.updated())
		if p := n.traexPathIn(id, pass); p != "" {
			if st, err := pass.stat(p); err == nil {
				m := n.meta(p, st)
				s.LastText, s.Rev = snippet(m.lastText), st.Size()
				s.UpdatedAt = traex.LatestActivity(s.UpdatedAt, m.activity)
				m.turnErr.set(&s)
			}
		}
		n.decorateIn(&s, pass)
		out = append(out, s)
	}
	// The final list's stable time sort must not inherit random map order for ties.
	traex.SortSessionsByID(out)
	return out
}

// traexHistory lists every TRAE CLI conversation thread updated in the window, whatever its age or count: the
// uncapped sessions.history counterpart of traexSessions (the live list reads the paginated state-DB snapshot). The
// paginated thread read has no age or row limit; the history scan additionally asks for archived threads so archived
// TRAE conversations stay reachable. A database read that fails (no sqlite CLI, older schema) falls back to the
// cached unarchived snapshot the live list uses.
func (n *Node) traexHistory(q historywire.Query, ownedOnly bool) []sessionhistory.Item[historywire.Row] {
	home := n.traexHome()
	threads := n.traexHistoryThreads(home)
	archived := n.traexArchivedSet(home)
	keep := n.keptSessions()
	var out []sessionhistory.Item[historywire.Row]
	for id, t := range threads {
		if !traex.Conversation(traex.Thread{ID: t.ID, Source: t.Source}) {
			continue // subagent histories never become independent terminal conversations
		}
		updated := t.updated()
		var lastText string
		var rev int64
		if p := n.traexPath(id); p != "" {
			if st, err := os.Stat(p); err == nil {
				m := n.meta(p, st)
				lastText = snippet(m.lastText)
				rev = st.Size()
				updated = traex.LatestActivity(updated, m.activity)
			}
		}
		if updated.IsZero() || !q.In(updated) {
			continue
		}
		if ownedOnly && !n.state.ownsLaunch(id) {
			continue
		}
		if !n.sessionScopeAllows(t.Cwd) || n.restBlocked(id, t.Cwd, keep) {
			continue
		}
		s := traex.HistorySession(id, t.Title, t.Cwd, t.Model, t.Effort, codexRouteTerminal, updated, rev, lastText, archived[id])
		n.decorate(&s)
		var r historywire.Row
		r.Session = s
		r.Source = historySourceTraex
		r.ActiveAt = updated
		out = append(out, n.historyItem(r))
	}
	return sessionhistory.Sorted(out)
}

// traexHistoryThreads returns the paginated TRAE threads including archived ones for the history scan.
func (n *Node) traexHistoryThreads(home string) map[string]codexAppThread {
	if db := codexAppDBPath(home); db != "" {
		if rows, err := readCodexThreads(context.Background(), db, "history_mode = 'paginated'"); err == nil {
			for id, row := range rows {
				row.Paginated = true
				rows[id] = row
			}
			return rows
		}
	}
	return n.traexThreads()
}

// traexArchivedSet reports the archived thread ids in the TRAE state database; nil when the database cannot be read.
func (n *Node) traexArchivedSet(home string) map[string]bool {
	db := codexAppDBPath(home)
	if db == "" {
		return nil
	}
	return readCodexArchivedIDs(context.Background(), db)
}
