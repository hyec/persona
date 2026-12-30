package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec"
	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexdaemon"
	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/transcript"
)

// Receive takes one message of an app-server that is no process of the node's, or an answer to a request of the node's.
func (c *CodexConn) Receive(m agentexec.CodexMessage) { c.receive(m, nil, nil) }

// receive takes m, which line said, for started as Read has it. line is nil when whoever has it does not hand it on.
func (c *CodexConn) receive(m agentexec.CodexMessage, started ProcessEvents, line []byte) {
	if m.Method == "" && len(m.ID) > 0 {
		var id int64
		if json.Unmarshal(json.RawMessage(m.ID), &id) != nil {
			return
		}
		c.mu.Lock()
		ch := c.pending[id]
		c.mu.Unlock()
		if ch != nil {
			select {
			case ch <- codexReply{result: json.RawMessage(m.Result), err: (*nodekit.CodexError)(m.Error)}:
			default:
			}
		}
		return
	}
	// Replies and protocol notices, including deprecationNotice from a watchdog thread/read, leave the turn quiet.
	if CodexMethodNotesActivity(m.Method, len(m.ID) > 0) && c.p != nil {
		c.mu.Lock()
		c.p.reading.Add(1)
		if len(m.ID) > 0 {
			var request nodekit.CodexRequest
			if json.Unmarshal(m.Params, &request) == nil {
				c.noteTurnActivityLocked(request.ThreadID, request.TurnID)
			}
		}
		c.mu.Unlock()
		defer c.p.reading.Add(-1)
	}
	if c.p == nil {
		if c.onMessage != nil {
			c.onMessage(m)
		}
		return
	}
	c.noteAsked(m)
	if line != nil {
		c.p.events(started).AssistantLine(c.p, line)
	}
}

// Noticed has a start of c see what the app-server says of its MCP servers.
func (c *CodexConn) Noticed(method string, params json.RawMessage) { c.startup.Observe(method, params) }

// AwaitsTools: c's thread was given the Persona MCP server, so its first turn waits for that. space: with the Space tools.
func (c *CodexConn) AwaitsTools(space bool, logf func(string, ...any)) { c.startup.Arm(space, logf) }

// StartTurn sends turn/start once those tools are there, and returns when it did.
func (c *CodexConn) StartTurn(ctx context.Context, thread string, params, out any) (time.Time, error) {
	return c.startup.StartTurn(ctx, thread, c.Call, params, out)
}

// CodexTurnStarted takes a turn/started in. had: live text was cleared; resumed: the conversation was idle.
func (p *Process) CodexTurnStarted() (had, resumed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	had, resumed = p.partial.Len() > 0 || p.codexLiveItemID != "", !p.busy
	p.partial.Reset()
	p.resetCodexLiveLocked()
	p.turnInterrupted = false
	p.turnError, p.turnErrorKind = "", ""
	p.busy = true
	p.lastActive = time.Now()
	return had, resumed
}

// CodexMessageStarted begins a new Codex agentMessage, clearing any prior live text and reporting whether there was any.
func (p *Process) CodexMessageStarted(itemID string) (had bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if itemID != "" && p.codexCompletedItems[itemID] {
		return false
	}
	if p.codexLiveItemID != "" && p.codexLiveItemID != itemID {
		if p.codexCompletedItems == nil {
			p.codexCompletedItems = map[string]bool{}
		}
		p.codexCompletedItems[p.codexLiveItemID] = true
	}
	had = p.partial.Len() > 0 || p.codexLiveItemID != ""
	p.partial.Reset()
	p.codexLiveItemID = itemID
	p.codexLivePhase = ""
	p.codexStreaming = true
	p.codexPriorTools = nil
	p.deltaSentItemID = ""
	p.lastDelta = time.Time{}
	p.lastActive = time.Now()
	return had
}

// CodexAcceptsDelta checks whether an item/agentMessage/delta for itemID belongs to the active message stream
// (or opens one when no item/started preceded it). Late deltas for superseded or completed items are rejected.
func (p *Process) CodexAcceptsDelta(itemID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if itemID != "" && p.codexCompletedItems[itemID] {
		return false
	}
	if p.codexStreaming {
		if p.codexLiveItemID != "" && itemID != "" && itemID != p.codexLiveItemID {
			return false
		}
		if p.codexLiveItemID == "" && itemID != "" {
			p.codexLiveItemID = itemID
		}
		return true
	}
	if p.partial.Len() > 0 && p.codexLiveItemID != "" && itemID != "" && itemID == p.codexLiveItemID {
		return false
	}
	p.partial.Reset()
	p.codexLiveItemID = itemID
	p.codexLivePhase = ""
	p.codexStreaming = true
	p.codexPriorTools = nil
	p.deltaSentItemID = ""
	p.lastDelta = time.Time{}
	return true
}

// CodexMessageEnded records the completed message snapshot (updating partial for reconnect/handover),
// records its phase and already-started tools, and marks the message no longer actively streaming.
// Returns (false, "") for a stale or duplicate completion from an older item.
func (p *Process) CodexMessageEnded(itemID, phase, text string) (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if itemID != "" && p.codexCompletedItems[itemID] {
		return false, ""
	}
	if p.codexStreaming && p.codexLiveItemID != "" && itemID != "" && itemID != p.codexLiveItemID {
		return false, ""
	}
	resolvedID := cmp.Or(itemID, p.codexLiveItemID)
	if resolvedID != "" {
		if p.codexCompletedItems == nil {
			p.codexCompletedItems = map[string]bool{}
		}
		p.codexCompletedItems[resolvedID] = true
	}
	p.partial.Reset()
	if text != "" {
		p.partial.WriteString(text)
		p.codexLiveItemID = resolvedID
		p.codexLivePhase = phase
		p.codexPriorTools = maps.Clone(p.codexStartedTools)
		p.deltaSent = text
		p.deltaSentItemID = resolvedID
	} else {
		p.codexLiveItemID = ""
		p.codexLivePhase = ""
		p.codexPriorTools = nil
		p.deltaSentItemID = ""
	}
	p.codexStreaming = false
	p.lastActive = time.Now()
	if text == "" {
		return true, ""
	}
	return true, p.codexLiveItemID
}

// CodexClearCompletedLiveOnToolStart records a non-message turn item as started and clears a completed
// non-final-answer message's retained live preview. Actively streaming messages and completed final_answer
// replies are preserved.
func (p *Process) CodexClearCompletedLiveOnToolStart(toolItemID string) (had bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastActive = time.Now()
	if toolItemID != "" {
		if p.codexStartedTools == nil {
			p.codexStartedTools = map[string]bool{}
		}
		p.codexStartedTools[toolItemID] = true
	}
	if p.codexStreaming || p.codexLivePhase == "final_answer" {
		return false
	}
	had = p.partial.Len() > 0 || p.codexLiveItemID != ""
	if had {
		p.partial.Reset()
		p.codexLiveItemID, p.codexLivePhase, p.deltaSentItemID = "", "", ""
		p.codexPriorTools = nil
	}
	return had
}

// CodexClearCompletedLiveOnToolEnd clears a completed non-final-answer message when a non-message turn item
// completes without a prior item/started (missed start). Tools that already started before the live message
// completed, actively streaming messages, and completed final_answer replies are never cleared.
func (p *Process) CodexClearCompletedLiveOnToolEnd(toolItemID string) (had bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastActive = time.Now()
	wasPrior := toolItemID != "" && p.codexPriorTools[toolItemID]
	if toolItemID != "" {
		delete(p.codexStartedTools, toolItemID)
		delete(p.codexPriorTools, toolItemID)
	}
	if p.codexStreaming || p.codexLivePhase == "final_answer" || wasPrior {
		return false
	}
	had = p.partial.Len() > 0 || p.codexLiveItemID != ""
	if had {
		p.partial.Reset()
		p.codexLiveItemID, p.codexLivePhase, p.deltaSentItemID = "", "", ""
		p.codexPriorTools = nil
	}
	return had
}

// CodexTurnEnded takes a turn/completed in; recovering: a recovery goes on with the turn. manual: a compaction asked for
// ran in it. turnOK mirrors the node's own verdict so the native suggestion sampler is told the same condition.
func (p *Process) CodexTurnEnded(recovering, completed bool, failure, kind string) (manual, turnOK bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	interrupted := p.turnInterrupted // before finishTurnLocked clears turn state
	if !recovering {
		p.finishTurnLocked()
	}
	turnOK = completed && failure == "" && !recovering && !interrupted
	p.supervisionDecisions.Finish(turnOK)
	p.turnError, p.turnErrorKind = failure, kind
	p.turnInterrupted = false
	p.lastActive = time.Now()
	p.partial.Reset()
	p.resetCodexLiveLocked()
	manual = p.manual
	p.manual, p.compacting = false, false
	return manual, turnOK
}

// Heard notes a notification of thread and turn as activity, and says which thread c is on.
func (c *CodexConn) Heard(thread, turn string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.noteTurnActivityLocked(thread, turn)
	return c.threadID
}

// PlanUpdated takes the plan of a turn of c's thread in, and says whether it changed.
func (c *CodexConn) PlanUpdated(thread, turn string, params json.RawMessage) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return thread != "" && thread == c.threadID && codexdaemon.ChecklistTurn(turn, c.turnID, c.endedTurnID) && c.checklist.Update(params)
}

// PlanGone: the thread went back to before its plan.
func (c *CodexConn) PlanGone() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checklist = codexdaemon.Checklist{}
}

// ThreadGone: thread was closed or archived, so nothing confirmed about it holds.
func (c *CodexConn) ThreadGone(thread string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if thread != "" && thread == c.threadID {
		c.queueCache.Retire()
		c.policy = nodekit.CodexPolicy{}
		c.permissions.Invalidate()
	}
}

// SettingsChanged takes in settings someone else changed. A policy among them invalidates the thread acknowledgement.
func (c *CodexConn) SettingsChanged(ev W123CodexNotification) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ev.Settings().HasPolicy() {
		c.policy = nodekit.CodexPolicy{}
		if ev.ThreadID() != "" && ev.ThreadID() == c.threadID {
			c.permissions.ApplySettings(ev.Settings())
			c.configuredEffort = ev.Settings().Effort()
		}
	}
	c.speedModel = ev.Settings().ModelOr(c.speedModel)
	if tier := transcript.CodexServiceTier(ev.Settings().ServiceTier()); tier != "" {
		c.serviceTier = tier
		c.serviceTierRevision++
	}
}

// MatchesTurn reports whether turnID belongs to the active turn (or is empty).
// Notifications from an ended turn or a different active turn return false.
func (c *CodexConn) MatchesTurn(turnID string) bool {
	if turnID == "" {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turnID != "" {
		return turnID == c.turnID
	}
	return turnID != c.endedTurnID
}

// TurnStarted: turn runs on c. False for one that already ended: its late notice does not make it active again.
func (c *CodexConn) TurnStarted(thread, turn string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if CodexTurnStartedRevivesEnded(turn, c.endedTurnID) {
		return false
	}
	c.turnID = turn
	c.loop.Reset()
	c.noteTurnActivityLocked(thread, turn)
	return true
}

// TurnEnded: turn completed.
func (c *CodexConn) TurnEnded(turn string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if turn != "" {
		c.endedTurnID = turn
	}
	if c.turnID == turn {
		c.turnID = ""
		c.policy.EndTurn()
	}
}

// ChangesFiles notes the paths a file change item is about, for its approval card.
func (c *CodexConn) ChangesFiles(item string, paths []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[item] = slices.Clone(paths)
}

func (c *CodexConn) ItemEnded(item string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.files, item)
	delete(c.boundaryApprovals, item)
}

// AnsweredElsewhere drops the phone's question for request, whose answer came some other way.
func (c *CodexConn) AnsweredElsewhere(request string) {
	c.mu.Lock()
	cancel := c.asks[request]
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *CodexConn) noteTurnActivityLocked(thread, turn string) {
	if thread != "" && thread == c.threadID && turn != "" && turn == c.turnID {
		c.p.Printed()
	}
}
