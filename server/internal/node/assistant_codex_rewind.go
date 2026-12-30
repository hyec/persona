package node

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/node/agentexec/codex/codexresume"
	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
)

// Headless Codex Assistant conversation rewind (#18238).
//
// Codex Assistant sessions run `codex app-server` (one thread per conversation). Rewinding calls
// `thread/revert` (falling back to `thread/rollback` on -32601) with conversation-only semantics, verifies
// the remaining turn list via readback, and refreshes the rollout transcript so truncated turns disappear.
// TRAE CLI (`traex`) and other unsupported launchers stay refused (`capabilities.rewind = false`).

// codexAssistantRewindSupported reports whether a Codex assistant session row can advertise capabilities.rewind=true.
func (n *Node) codexAssistantRewindSupported(id, cwd string, st sessionState, pass *listRound) bool {
	return !n.assistantRewindForbidden(id, cwd, st, pass)
}

func (n *Node) rewindCodexAssistant(ctx context.Context, id string, o rewindOpts) (map[string]any, error) {
	defer n.assistantExec().Life().Take(id)()

	n.mu.Lock()
	p := n.processes.Session(id)
	recovering := n.recoveries().Of(id) != nil
	n.mu.Unlock()
	if recovering {
		return nil, rewindError(rewindBusy, "Wait for the session to become idle before rewinding.")
	}
	if p != nil && p.Alive() {
		if err := n.checkLiveAssistantDir(nodeassistant.RefTo(p)); err != nil {
			return nil, rewindError(rewindFailed, "%v", err)
		}
		refreshCodexTasks(ctx, p, false, false)
		other, cx, busy := p.StartedWith().Agent != "codex", p.Codex(), p.WorkingOrQueued()
		if other {
			return nil, rewindError(rewindUnsupported, "This assistant launcher does not support rewinding yet.")
		}
		if busy || cx == nil || cx.Turn() != "" {
			return nil, rewindError(rewindBusy, "Wait for Codex to become idle before rewinding.")
		}
	}

	resolved := o
	targetItemID := strings.TrimSpace(o.TargetItemID)
	if f, err := n.file(id); err == nil {
		if _, _, rerr := f.RefreshSpan(); rerr == nil {
			if o.ExpectedHistory != "" {
				if cur := f.End().History; cur != "" && cur != o.ExpectedHistory {
					return nil, rewindError(rewindMismatch, "The conversation changed before rewinding. Reload and try again.")
				}
			}
			if targetItemID != "" {
				prompt, occ, after, itemID, rerr := codexresume.ResolveItem(f, targetItemID)
				if rerr != nil {
					return nil, rerr
				}
				resolved.Prompt = prompt
				resolved.Occurrence = occ
				resolved.PromptsAfter = &after
				targetItemID = itemID
			}
		} else if targetItemID != "" && strings.TrimSpace(o.Prompt) == "" {
			return nil, rewindError(rewindFailed, "Could not read the Codex conversation history: %v", rerr)
		}
	} else if targetItemID != "" && strings.TrimSpace(o.Prompt) == "" {
		return nil, rewindError(rewindNothing, "There is no message to rewind to.")
	}

	rctx, cancel := context.WithTimeout(ctx, rewindTotalLimit)
	defer cancel()

	// Resume an idle-reaped Codex assistant process on demand so offline/at-rest threads can still be rewound.
	if p == nil || !p.Alive() {
		var st sessionState
		if n.state != nil {
			st, _ = n.state.get(id)
		}
		launcher := cmp.Or(st.Launcher, "codex")
		if err := n.ensureManaged(rctx, launcher); err != nil {
			return nil, rewindError(rewindFailed, "Could not resume the Codex assistant to rewind: %v", err)
		}
		execution := modelExecution{
			Source:                  st.ModelSource,
			Model:                   st.Model,
			Effort:                  st.ModelEffort,
			UseEffort:               st.ModelFingerprint != "",
			Fingerprint:             st.ModelFingerprint,
			IsMain:                  st.IsMain || n.policy.HasLaunch(id), // a kept boundary: its main process left it
			MainCompactWindow:       st.MainCompactWindow,
			ConfigDir:               st.ConfigDir,
			SupervisionInstructions: st.SupervisionInstructions,
			SupervisionRole:         st.SupervisionRole,
			StyleInstructions:       st.StyleInstructions,
			SystemPrompt:            st.SystemPrompt,
			Origin:                  st.Origin,
			OriginKnown:             st.OriginKnown,
			FollowsSetting:          st.FollowsSetting,
			PersistedModel:          st.Model != "",
		}
		if st.Opening.Frozen() {
			execution.FixedInstructions, execution.SupervisionInstructions, execution.SupervisionRole, execution.StyleInstructions, execution.SystemPrompt = st.Opening.Inputs().Parts()
			execution.OpeningFrozen = true
		} else if fixed, ok := nodeassistant.ReadPreparedInstructions(st.Cwd, true); ok {
			execution.FixedInstructions = fixed
		}
		if execution.PersistedModel && execution.Model != "" {
			n.sanitizePersistedModel(rctx, id, launcher, st, &execution, false, st.IsMain || st.FollowsSetting, "")
		}
		if execution.Effort != "" && validModesFor("codex", "", execution.Effort) != nil {
			execution.Effort = ""
		}
		spawned, err := n.spawnAssistantAppServer("codex", id, st.Cwd, launcher, true, false, n.codexPermissionMode(id), execution)
		if err != nil {
			return nil, rewindError(rewindFailed, "Could not resume the Codex assistant to rewind: %v", err)
		}
		p = spawned
	}

	cx, busy := p.Codex(), p.WorkingOrQueued()
	if cx == nil || busy || cx.Turn() != "" {
		return nil, rewindError(rewindBusy, "Wait for Codex to become idle before rewinding.")
	}
	rawID, _ := cx.Thread()
	if rawID == "" {
		return nil, rewindError(rewindFailed, "%v", errCodexAssistantThreadUnresolved)
	}

	var state struct {
		Thread remoteThreadData `json:"thread"`
	}
	if err := cx.Call(rctx, "thread/read", map[string]any{"threadId": rawID, "includeTurns": false}, &state); err != nil {
		return nil, rewindError(rewindFailed, "Could not read Codex thread status: %v", err)
	}
	if state.Thread.ID != "" && state.Thread.ID != rawID {
		return nil, rewindError(rewindMismatch, "The Codex conversation changed.")
	}
	if state.Thread.Status.Type == "active" {
		return nil, rewindError(rewindBusy, "Wait for Codex to become idle before rewinding.")
	}

	turns, err := codexresume.ReadTurns[codexRewindTurn](rctx, codexresume.CallerFunc(cx.Call), rawID, codexMethodMissing)
	if err != nil {
		return nil, rewindError(rewindFailed, "Could not read Codex turns: %v", err)
	}
	if len(turns) == 0 {
		return nil, rewindError(rewindNothing, "There is no message to rewind to.")
	}
	target, prompt, err := codexresume.PlanAssistantTarget(codexTurns(turns), codexresume.NewOptions(resolved.Prompt, resolved.Occurrence, resolved.PromptsAfter))
	if err != nil {
		return nil, err
	}

	var reverted struct {
		Thread remoteThreadData `json:"thread"`
	}
	err = cx.Call(rctx, "thread/revert", map[string]any{"threadId": rawID, "beforeTurnId": turns[target].ID}, &reverted)
	if codexMethodMissing(err) {
		err = cx.Call(rctx, "thread/rollback", map[string]any{"threadId": rawID, "numTurns": len(turns) - target}, &reverted)
	}
	if err != nil {
		return nil, rewindError(rewindFailed, "Codex refused to rewind: %v", err)
	}

	if reverted.Thread.ID != "" && reverted.Thread.ID != rawID {
		return nil, rewindError(rewindFailed, "Codex rewound the conversation and returned an unexpected history segment.")
	}
	if newPath := reverted.Thread.Path; newPath != "" {
		deadline := time.Now().Add(3 * time.Second)
		for {
			if _, whole := readRolloutMeta(newPath); whole {
				break
			}
			if time.Now().After(deadline) {
				return nil, rewindError(rewindFailed, "Codex rewound the conversation. Its new history segment is still synchronizing.")
			}
			select {
			case <-rctx.Done():
				return nil, rctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
		n.mu.Lock()
		oldPath := n.localTranscripts.Paths().Path(id)
		n.localTranscripts.Paths().Set(id, newPath, time.Now())
		if oldPath != newPath {
			n.localTranscripts.Files().Delete(id)
			delete(n.metas, oldPath)
		}
		n.mu.Unlock()
	}

	// Verify readback before publishing success.
	remaining, err := codexresume.ReadTurns[codexRewindTurn](rctx, codexresume.CallerFunc(cx.Call), rawID, codexMethodMissing)
	if err != nil {
		return nil, rewindError(rewindFailed, "Codex rewound the conversation. Could not verify its current history: %v", err)
	}
	if len(remaining) != target {
		return nil, rewindError(rewindFailed, "Codex history changed during rewind. Reload the conversation.")
	}
	for i := range remaining {
		if remaining[i].ID != turns[i].ID {
			return nil, rewindError(rewindFailed, "Codex history changed during rewind. Reload the conversation.")
		}
	}

	if n.codexAppHistoryDir() != "" {
		if source, ok := n.codexSource(id); ok {
			invalidateCodexPaginated(source.home)
			_ = n.refreshCodexAppHistory(id)
		}
	}
	n.mu.Lock()
	delete(n.ctxSent, id)
	n.mu.Unlock()
	p.Rewound()

	history := ""
	if f, ferr := n.file(id); ferr == nil {
		_ = n.refresh(id, f)
		history = f.End().History
	}
	n.emitDelta(id, "")
	n.notifySessionsSoon()

	res := map[string]any{
		"prompt":        prompt,
		"restore":       RestoreConversation,
		"code_restored": false,
		"input_cleared": true,
		"first_message": target == 0,
	}
	if history != "" {
		res["history"] = history
	}
	if targetItemID != "" {
		res["target_item_id"] = targetItemID
	}
	return res, nil
}
