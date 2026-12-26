package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/hub/httpauth"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// sessionRoutes are the conversations: the list, starting one, its items, and what the user does in it.
// Registration, query/body validation and the clear-session orchestration live in hub/httpauth behind
// SessionRoutesDeps; the root keeps the machine-bound handlers and the fork/carry flow below.
func (h *Hub) sessionRoutes(api *http.ServeMux) {
	httpauth.RegisterSessionRoutes(api, httpauth.SessionRoutesDeps{
		WithoutTerminalControls: h.withoutTerminalControls,
		WithClientOp:            h.withClientOp,
		ExtensionReadable:       h.extensionReadable,
		ExtensionControllable:   h.extensionControllable,
		WithTerminalAgentTarget: h.withTerminalAgentTarget,
		PaneAddressFullOnly:     paneAddressFullOnly,
		WithMachine:             h.sessionMachineRoutes,

		ListSessions:              h.listSessions,
		StartSession:              h.startSession,
		SessionItems:              h.withMachine(h.sessionItems),
		SessionImage:              h.withMachine(h.sessionImage),
		SessionVisualization:      h.withMachine(h.sessionVisualization),
		SessionItemFull:           h.withMachine(h.sessionItemFull),
		SendMessage:               h.withMachine(h.sendMessage),
		BrowserAnnotationMessages: h.browserAnnotationMessages(),
		TerminalAgentCheck:        h.terminalAgentCheck,
		InterruptSession:          h.withMachine(h.interruptSession),
		SessionFocus:              h.withMachine(h.sessionFocus),
		RewindSession:             h.withMachine(h.rewindSession),
		RestoreSessionModel:       h.withMachine(h.restoreSessionModel),
		ContinueInNewChat:         h.withMachine(h.continueInNewChat),
		ForkSession:               h.withMachine(h.forkSession),
		RenameSession:             h.withMachine(h.renameSession),
		DeleteSession:             h.withMachine(h.deleteSession),
		SessionModes:              h.withMachine(h.sessionModes),
		RenameSpace:               h.withMachine(h.renameSpace),
		SessionInfo:               h.withMachine(h.sessionInfo),

		Proxy:     h.proxy,
		ProxyBody: h.proxyBody,
		CallErr:   callErr,

		Principal: func(r *http.Request) httpauth.Principal {
			p := principalOf(r.Context())
			return httpauth.Principal{ID: p.ID, Role: p.Role}
		},
		ManualTitle: func(ctx context.Context, mid, sid string) (string, error) {
			ref := assistantwire.SessionRef{MachineID: mid, SessionID: sid}
			result, err := callAssistant(ctx, h.asstOf(h.sessionOwner(mid, sid)), assistantwire.AgentManualTitleMethod, ref)
			if err != nil {
				return "", err
			}
			return result.Title, nil
		},
		InvalidateSession: func(mid, sid string) { h.sessionCache.Invalidate(mid, sid) },
		WriteRawJSON:      writeRawJSON,
	})
}

// sessionMachineRoutes adapts the root's machine resolution and response preparation to the
// narrow machine record the session routes pass to httpauth.
func (h *Hub) sessionMachineRoutes(fn func(http.ResponseWriter, *http.Request, httpauth.SessionMachine)) http.HandlerFunc {
	return h.withMachine(func(w http.ResponseWriter, r *http.Request, m *Machine) {
		fn(w, r, h.sessionMachinePort(w, r, m))
	})
}

// sessionMachinePort boxes one resolved machine for the httpauth clear and swarm routes. The
// clear carry closes over the same writer and request the root's withMachine wrapper prepared.
func (h *Hub) sessionMachinePort(w http.ResponseWriter, r *http.Request, m *Machine) httpauth.SessionMachine {
	return httpauth.SessionMachine{
		ID:          m.cfg.ID,
		Session:     m.session,
		IsAssistant: m.isAssistant,
		Call:        m.call,
		Carry: func(p devicewire.SessionClearParams) (json.RawMessage, bool) {
			return h.clearSession(w, r, m, p)
		},
	}
}

// clearSession is the root side of the sessions clear route: httpauth validates the request and resolves the
// manager's manual title, then this carries the node call through forks/carry. Keeping the name and the carry call
// here keeps the route's supervision and visitor-tree ledger entry with the hub start path.
func (h *Hub) clearSession(w http.ResponseWriter, r *http.Request, m *Machine, p devicewire.SessionClearParams) (json.RawMessage, bool) {
	return h.carry(w, r, m, nodeproto.MethodSessionClear, p, 7*time.Minute, "rpc-errors.node_outdated", true) // a new session, from this one
}

// forkSession is POST /api/v1/sessions/{mid}/{sid}/fork: "Branch to new chat" (node/fork.go), with `side` a side chat
// of the session (#19005, node/fork_side.go) and with `promote_side` that side made a chat of its own. Each carries the
// session's conversation into a new one, so its manager is asked first (forks); a new session the node makes (not a
// promotion: the side keeps its id) is the owner's start under way there until its end is reported with the id the
// node answered (none: refused; a timeout says nothing, as it may come still). A node without session_side would take
// a side request for a plain branch and drop the question: refused with 409 side_unsupported until it is updated.
func (h *Hub) forkSession(w http.ResponseWriter, r *http.Request, m *Machine) {
	p, ok := optionalObject(w, r, proto.MessageBodyLimit)
	if !ok {
		return
	}
	sid := r.PathValue("sid")
	p["session_id"] = sid
	// Resuming an offline session can take a while (shell + agent startup); a side also starts one.
	method, params, wait := "session.fork", any(p), 90*time.Second
	if promote, _ := p["promote_side"].(bool); promote { // a distinct method lets old nodes refuse it, not make a plain fork
		method, params, wait = "session.side_promote", map[string]any{"session_id": sid}, 30*time.Second
	} else if side, _ := p["side"].(bool); side {
		row, _ := m.session(sid)
		if !httpauth.ValidateSideFork(w, p, m.takes(nodeproto.SessionSide), m.takes(nodeproto.SessionSideImages), row.Agent) {
			return
		}
	}
	if out, ok := h.carry(w, r, m, method, params, wait, "", method == "session.fork"); ok {
		writeRawJSON(w, out)
	}
}

// carry calls m's node's method making a new session, from session sid once it may be carried (forks; none: a pane's
// agent; outdated: as callNode); starting (a branch, a cleared session, a pane's agent: the node makes it now) names
// that start to the manager, then reports its end under the session the node answered (its "session_id"). With neither
// a session nor a start, it is callNode.
func (h *Hub) carry(w http.ResponseWriter, r *http.Request, m *Machine, method string, params any, wait time.Duration, outdated string, starting bool) (json.RawMessage, bool) {
	end, ok, _ := h.carrying(w, r, m, starting, false)
	err := errors.New("refused") // unless callNode reads the node's error
	if ok {
		var made assistantwire.AgentStartResult // the node's answer: {"session_id"}
		out, ok := h.callNode(w, r, m, method, params, wait, outdated, nil, func(e error) bool { err = e; return false })
		_ = json.Unmarshal(out, &made)
		return out, end(ok, made.SessionID, err)
	}
	return nil, false
}

// carrying asks forks before m's node is called from session sid (none: a pane's agent), naming the start (starting; first:
// a plain message to sid's waiting row) it makes a new session under; end reports that start's end with the session the
// node answered under (none: no result ID, no launcher's to count). asked is true when the session may be carried;
// visitor is true when the connected manager confirmed the session belongs to a private-DM visitor's tree (!Forks && !Unsure).
func (h *Hub) carrying(w http.ResponseWriter, r *http.Request, m *Machine, starting, first bool) (end func(ok bool, id wireids.SessionID, err error) bool, asked, visitor bool) {
	start := map[bool]assistantwire.StartKey{true: assistantwire.StartKey(randomHex(8))}[starting]
	end = func(ok bool, id wireids.SessionID, err error) bool {
		if starting {
			h.startEnded(h.sessionOwner(m.cfg.ID, r.PathValue("sid")), nil, assistantwire.StartEnded{MachineID: m.cfg.ID, OK: ok, Start: start,
				Result: &assistantwire.AgentStartResult{SessionID: id}}, map[bool]error{false: err}[ok])
		}
		return ok
	}
	if !starting && r.PathValue("sid") == "" {
		return end, true, false
	}
	asked, visitor = h.forks(w, r, m, start, first)
	return end, asked, visitor
}

const visitorSendEndorseTimeout = time.Second

// forks: m's session sid may be carried into a new session, as its manager says (not a private-DM visitor's, nor one
// whose tree cannot be told, #33523), which notes start (one the hub makes now; "" none; first: AgentForksParams) as the
// owner's start under way; else, also while no manager can be asked, 409 visitor_session (w nil: none written, the caller
// goes on, bounded by visitorSendEndorseTimeout so a slow manager does not stall owner sends). visitor is true only when
// the connected manager confirms the session belongs to a private-DM visitor's tree (!Forks && !Unsure); on error,
// timeout, or Unsure, visitor is false so an owner session is never marked while existing visitor sessions stay isolated
// by the node's saved mark. An older manager, which keeps no visitor's tree from these (no agent_forks), is not asked.
func (h *Hub) forks(w http.ResponseWriter, r *http.Request, m *Machine, start assistantwire.StartKey, first bool) (forks, visitor bool) {
	ref := assistantwire.SessionRef{MachineID: m.cfg.ID, SessionID: r.PathValue("sid")}
	if conn, asks := h.startConnection(h.sessionOwner(ref.MachineID, ref.SessionID), assistantwire.CapabilityAgentForks); conn != nil && !asks {
		return true, false
	}
	ctx := r.Context()
	if w == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, visitorSendEndorseTimeout)
		defer cancel()
	}
	res, err := callAssistant(ctx, h.asstOf(h.sessionOwner(ref.MachineID, ref.SessionID)), assistantwire.AgentForksMethod,
		assistantwire.AgentForksParams{SessionRef: ref, Start: start, FirstMessage: first})
	if (err != nil || !res.Forks) && w != nil {
		writeErrCode(w, http.StatusConflict, "visitor_session", i18n.Err("hub-session_side.visitor_session"))
	}
	return err == nil && res.Forks, err == nil && !res.Forks && !res.Unsure
}

// takes reports whether the machine's node has reported and advertises capability cap.
func (m *Machine) takes(cap string) bool {
	m.mu.Lock()
	reported := m.info.Protocol > 0 || m.info.Version != ""
	m.mu.Unlock()
	return reported && m.hasCapability(cap)
}

// Only hub configuration can vouch for a launcher absent from the node's list.
// This stays shared with session.start, whose work path is already a hub concern.
func setWorkLauncherConfig(m *Machine, name string, params map[string]any) {
	for _, l := range m.cfg.Launchers {
		if l.Name == name {
			params["configured"] = true
			params["configured_agent"] = l.AgentType
			return
		}
	}
}
