package agentdelivery

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/turnrecovery"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/textfmt"
	"github.com/nwverse/persona/server/internal/turnerr"
)

// WorkTurn1SessionEligible classifies session c's turn error and applies all session-level
// fail-closed pre-conditions for automatic Turn-1 zero-progress 503/529 work-agent failover.
func WorkTurn1SessionEligible(c proto.Session, isReviewer, isMeeting bool) (upstreamClass, errText string, ok bool) {
	upstreamClass = turnerr.ClassifySessionUpstreamError(c)
	errText, _ = turnerr.LatestTurnError(c)
	ok = turnrecovery.WorkTurn1SessionPrecheck(c, upstreamClass, errText, isReviewer, isMeeting)
	return upstreamClass, errText, ok
}

// VerifyWorkTurn1Transcript fetches the authoritative transcript for (machine, sid) and verifies
// fail-closed that the session is still on Turn 1 with zero tool calls, zero images, and zero
// substantive assistant output. RPC errors, empty transcripts, and has_more==true all fail closed.
func VerifyWorkTurn1Transcript(
	ctx context.Context,
	call func(ctx context.Context, machine, method string, params any, out any) error,
	machine, sid, errText, lastText string,
) (userPrompt string, promptClipped, ok bool) {
	var res struct {
		Items   []proto.Item `json:"items"`
		HasMore bool         `json:"has_more"`
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := call(tctx, machine, assistantwire.DeviceSessionItems, map[string]any{
		"session_id":  sid,
		"turns":       2,
		"limit":       80,
		"lazy_images": true,
		"strict_read": true,
	}, &res); err != nil {
		return "", false, false
	}
	return turnrecovery.VerifyWorkTurn1ZeroProgress(res.Items, res.HasMore, errText, lastText)
}

// SelectWorkTurn1Backup enforces explicit-model/channel locks, records the failed candidate into
// the per-model short cooldown (without poisoning whole multi-model gateway health), and selects
// a distinct healthy backup candidate (preferring same-machine, detouring cross-machine only when
// canReroute permits).
func SelectWorkTurn1Backup(
	ctx context.Context,
	m *models.Component,
	machine string,
	sess proto.Session,
	resolved *assistantwire.ResolvedLaunchWire,
	rawTier, rawLauncher, rawModel, rawRuntime, rawChannel string,
	defaulted bool,
	req models.LaunchResolveReq,
	readonly bool,
	excludeFamilies []string,
	canReroute bool,
	altMachines func(ctx context.Context) []string,
) (targetMachine string, backupWire assistantwire.ResolvedLaunchWire, pick *models.TierPick, failedLauncher, failedModel, toLauncher, toModel, toEffort string, ok bool) {
	if m == nil {
		return "", assistantwire.ResolvedLaunchWire{}, nil, "", "", "", "", "", false
	}
	mp, hasPick, err := m.ReadModelPick(ctx, machine, sess.SessionID)
	if err != nil {
		return "", assistantwire.ResolvedLaunchWire{}, nil, "", "", "", "", "", false
	}
	var pickL, pickM, pickRt, pickCh string
	if hasPick {
		pickL, pickM, pickRt, pickCh = mp.Launcher, mp.Model, mp.Runtime, mp.Channel
	}
	if turnrecovery.WorkTurn1ExplicitlyLocked(resolved, rawTier, rawLauncher, rawModel, rawRuntime, rawChannel, defaulted, pickL, pickM, pickRt, pickCh, sess.ModelPick) {
		return "", assistantwire.ResolvedLaunchWire{}, nil, "", "", "", "", "", false
	}
	fbLauncher, fbModel := "", ""
	if resolved != nil {
		fbLauncher = cmp.Or(resolved.LegacyLauncher, resolved.Runtime)
		fbModel = resolved.EffectiveModel()
	}
	fbLauncher = cmp.Or(fbLauncher, rawLauncher)
	fbModel = cmp.Or(fbModel, rawModel)
	failedLauncher, failedModel = m.ObserveWorkTurn1UpstreamFailure(ctx, machine, sess, fbLauncher, fbModel, time.Time{})

	// 1. Prefer same-machine healthy backup (preserves WorkspaceResolved and avoids duplicate worktrees).
	wire, tp, toL, toM, toEff, found := m.ResolveWorkTurn1Backup(ctx, req, machine, failedLauncher, failedModel, readonly, excludeFamilies)
	if found {
		return machine, wire, tp, failedLauncher, failedModel, toL, toM, toEff, true
	}

	// 2. Only when flexible rerouting is explicitly permitted, probe eligible alternate machines.
	if !canReroute || altMachines == nil {
		return "", assistantwire.ResolvedLaunchWire{}, nil, failedLauncher, failedModel, "", "", "", false
	}
	for _, alt := range altMachines(ctx) {
		alt = strings.TrimSpace(alt)
		if alt == "" || alt == machine {
			continue
		}
		wire, tp, toL, toM, toEff, found = m.ResolveWorkTurn1Backup(ctx, req, alt, "", "", readonly, excludeFamilies)
		if found {
			return alt, wire, tp, failedLauncher, failedModel, toL, toM, toEff, true
		}
	}
	return "", assistantwire.ResolvedLaunchWire{}, nil, failedLauncher, failedModel, "", "", "", false
}

// BuildWorkTurn1AgentStartParams builds the replacement session.start params for an agent_start
// Turn-1 failover while preserving cwd, readonly enforcement, and compatible permission modes.
func BuildWorkTurn1AgentStartParams(
	todoID, title, cwd, prompt string,
	readonly bool,
	prev assistantwire.ResolvedLaunchWire,
	sess proto.Session,
	backup assistantwire.ResolvedLaunchWire,
	backupFit models.StartAgent,
) map[string]any {
	params := map[string]any{
		"cwd":              cwd,
		"tab_name":         title,
		"title":            title,
		"prompt":           prompt,
		"todo_creation_id": todoID,
		"model_source":     models.PlanModelSource(todoID, ""),
	}
	// A prompt-only Claude snapshot still limits what its replacement may inherit.
	if readonly || prev.Capability == "readonly" || backup.Capability == "readonly" {
		params["enforce_readonly"] = true
	} else if mode := backupFit.StartMode(cmp.Or(prev.LegacyMode, sess.PermissionMode)); mode != "" &&
		(mode != proto.ModeBypass || prev.Capability != "workspace" && backup.Capability != "workspace") {
		params["permission_mode"] = mode
	}
	if prev.BoundaryConstraints.Active() {
		params[proto.ParamBoundaryConstraints] = prev.BoundaryConstraints.Clone()
	}
	return params
}

// HasWorkTurn1FailoverDone reports whether (machine, sid) or any agent key linked to the same
// todo has already persisted Turn1FailoverDone in entries.
func HasWorkTurn1FailoverDone(entries map[[2]string]*db.SessionWork, machine, sid string, agentKeys [][2]string) bool {
	if e := entries[[2]string{machine, sid}]; e != nil && e.Turn1FailoverDone {
		return true
	}
	for _, k := range agentKeys {
		if e := entries[k]; e != nil && e.Turn1FailoverDone {
			return true
		}
	}
	return false
}

// MarkWorkTurn1FailoverEntry sets Turn1FailoverDone on e and, when retire is true, retires the
// old session's pending wake/card for turnAt so it cannot retry or settle as interrupted.
func MarkWorkTurn1FailoverEntry(e *db.SessionWork, turnAt, now time.Time, retire bool) {
	e.Turn1FailoverDone = true
	e.UpdatedAt = now.UTC()
	if !retire {
		return
	}
	ClearWake(e)
	e.InteractionID, e.Work.InteractionID = "", ""
	e.OwnerContinued = false
	e.Work.RetiredAt = now.UTC()
	if !turnAt.IsZero() {
		e.TurnAt = turnAt
		e.Work.RetiredTurnAt = turnAt.UTC()
	}
}

// PersistWorkTurn1Failover durably marks (machine, sid) with Turn1FailoverDone before mutating
// in-memory work state so DB write failures fail closed.
func PersistWorkTurn1Failover(
	ctx context.Context,
	machine, sid string,
	turnAt, now time.Time,
	retire bool,
	lockWrite func(context.Context) (func(), error),
	readEntry func() (db.SessionWork, bool),
	putDB func(context.Context, db.SessionWork) error,
	commitMem func(db.SessionWork),
	logf func(string, ...any),
) error {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), db.BackgroundWriteTimeout)
	defer cancel()
	unlock, err := lockWrite(wctx)
	if err != nil {
		return err
	}
	defer unlock()
	candidate, ok := readEntry()
	if !ok {
		candidate = db.SessionWork{MachineID: machine, SessionID: sid}
	}
	MarkWorkTurn1FailoverEntry(&candidate, turnAt, now, retire)
	if putDB != nil {
		if err := putDB(wctx, candidate); err != nil {
			logf("work: persist turn1 failover %s/%s: %v", machine, textfmt.Short(sid), err)
			return err
		}
	}
	commitMem(candidate)
	return nil
}

// RevertWorkTurn1FailoverEntry clears an uncommitted pre-retire Turn1Failover marker and turn
// retirement on e when owner activity aborted failover before stopping the old session.
func RevertWorkTurn1FailoverEntry(e *db.SessionWork, turnAt, now time.Time) bool {
	if e == nil || !e.Turn1FailoverDone {
		return false
	}
	if !turnAt.IsZero() && !e.Work.RetiredTurnAt.IsZero() && !SameTurn(turnAt, e.Work.RetiredTurnAt) {
		return false
	}
	e.Turn1FailoverDone = false
	e.Work.RetiredAt, e.Work.RetiredTurnAt = time.Time{}, time.Time{}
	e.UpdatedAt = now.UTC()
	return true
}

// RevertWorkTurn1Failover rolls back a pre-retire Turn1FailoverDone marker durably and in memory
// when owner activity arrived between commitBeforeLaunch and retireOld.
func RevertWorkTurn1Failover(
	ctx context.Context,
	machine, sid string,
	turnAt, now time.Time,
	lockWrite func(context.Context) (func(), error),
	readEntry func() (db.SessionWork, bool),
	putDB func(context.Context, db.SessionWork) error,
	commitMem func(db.SessionWork),
	logf func(string, ...any),
) error {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), db.BackgroundWriteTimeout)
	defer cancel()
	unlock, err := lockWrite(wctx)
	if err != nil {
		return err
	}
	defer unlock()
	candidate, ok := readEntry()
	if !ok || !RevertWorkTurn1FailoverEntry(&candidate, turnAt, now) {
		return nil
	}
	if putDB != nil {
		if err := putDB(wctx, candidate); err != nil {
			logf("work: revert turn1 failover %s/%s: %v", machine, textfmt.Short(sid), err)
			return err
		}
	}
	commitMem(candidate)
	return nil
}

// WorkTurn1PendingEntryState classifies the in-memory triage state for (machine, sid) when
// workTurn1FailoverPending decides whether settlement must wait: pending=true while triaging,
// blocked=true once failover ran, the turn retired, or triage already evaluated this turn.
func WorkTurn1PendingEntryState(c proto.Session, triaging bool, e *db.SessionWork, hasTried bool, triedTurn time.Time, retiredForTurn bool) (pending, blocked bool) {
	if triaging {
		return true, false
	}
	if e != nil && (e.Turn1FailoverDone || retiredForTurn || SameTurn(c.UpdatedAt, e.TurnAt) && (e.Work.Phase != "" || e.Work.By != "")) {
		return false, true
	}
	if hasTried && SameTurn(c.UpdatedAt, triedTurn) {
		return false, true
	}
	return false, false
}

// WorkTurn1HasBackupPending reports (without live node RPCs) whether session sess is unlocked
// for Turn-1 failover and has a configured tier/purpose backup or cross-machine reroute path.
func WorkTurn1HasBackupPending(
	ctx context.Context,
	m *models.Component,
	machine string,
	sess proto.Session,
	resolved *assistantwire.ResolvedLaunchWire,
	rawTier, rawLauncher, rawModel, rawRuntime, rawChannel string,
	defaulted, readonly, canReroute bool,
) bool {
	if m == nil {
		return false
	}
	mp, hasPick, err := m.ReadModelPick(ctx, machine, sess.SessionID)
	if err != nil {
		return false
	}
	var pickL, pickM, pickRt, pickCh string
	if hasPick {
		pickL, pickM, pickRt, pickCh = mp.Launcher, mp.Model, mp.Runtime, mp.Channel
	}
	if turnrecovery.WorkTurn1ExplicitlyLocked(resolved, rawTier, rawLauncher, rawModel, rawRuntime, rawChannel, defaulted, pickL, pickM, pickRt, pickCh, sess.ModelPick) {
		return false
	}
	preset := strings.TrimSpace(rawTier)
	if preset == "" && resolved != nil {
		preset = strings.TrimSpace(resolved.Preset)
	}
	return m.HasWorkTurn1BackupConfig(ctx, preset, readonly) || canReroute
}

// BuildWorkTurn1AgentStartReq builds the LaunchResolveReq for an agent_start Turn-1 failover.
func BuildWorkTurn1AgentStartReq(machine, cwd, todoID string, custody assistantwire.ResolvedLaunchWire, readonly bool) models.LaunchResolveReq {
	permMode := custody.LegacyMode
	if readonly {
		permMode = ""
	}
	return models.LaunchResolveReq{
		Draft: assistantwire.LaunchDraftInput{
			Machine: machine, Workdir: cwd, Preset: custody.Preset,
			Host: custody.Host, Speed: custody.Speed,
			Capability: custody.Capability, LegacyPermissionMode: permMode,
			ReadonlyWork: readonly, Todo: todoID,
		},
		EntryPoint: "agent_start", TaskDispatch: true, FailClosedReadonly: readonly,
		Caller: assistantwire.LaunchCallerInput{Ceiling: "full", Outbound: cmp.Or(strings.TrimSpace(custody.Outbound), "allowed")},
	}
}

// SelectWorkTurn1AgentStartBackup validates standalone agent_start custody and selects a backup.
func SelectWorkTurn1AgentStartBackup(
	ctx context.Context,
	m *models.Component,
	machine, todoID, todoPlanID, todoNotes, oldAgentCwd, userPrompt string,
	promptClipped bool,
	c proto.Session,
	custody assistantwire.ResolvedLaunchWire,
	origin string,
	hasCustody bool,
) (targetMachine string, backupWire assistantwire.ResolvedLaunchWire, failedL, failedM, toL, toM, toEff, prompt, cwd string, readonly, ok bool) {
	if !hasCustody || origin != "assistant_start" || todoPlanID != "" || promptClipped {
		return "", assistantwire.ResolvedLaunchWire{}, "", "", "", "", "", "", "", false, false
	}
	prompt = cmp.Or(strings.TrimSpace(userPrompt), strings.TrimSpace(todoNotes))
	cwd = cmp.Or(strings.TrimSpace(c.Cwd), strings.TrimSpace(custody.Workdir), strings.TrimSpace(oldAgentCwd))
	if prompt == "" || cwd == "" {
		return "", assistantwire.ResolvedLaunchWire{}, "", "", "", "", "", "", "", false, false
	}
	readonly = custody.Capability == "readonly"
	req := BuildWorkTurn1AgentStartReq(machine, cwd, todoID, custody, readonly)
	tm, bw, _, fl, fm, tl, tm2, te, found := SelectWorkTurn1Backup(
		ctx, m, machine, c, &custody, custody.Preset, custody.LegacyLauncher, custody.EffectiveModel(), custody.Runtime, custody.Channel, false, req, readonly, nil, false, nil)
	return tm, bw, fl, fm, tl, tm2, te, prompt, cwd, readonly, found
}

// RunWorkTurn1Failover executes the full fail-closed Turn-1 zero-progress 503/529 auto-failover
// pipeline once the caller has acquired the task-start claim and confirmed fresh eligibility:
// owner guard -> authoritative transcript verification -> owner guard -> backup selection + cooldown
// recording -> owner guard -> commit 1x marker before launch -> owner guard (with rollback on
// owner activity) -> stop/release old session -> launch replacement -> persist/notice or fail.
func RunWorkTurn1Failover(
	ctx context.Context,
	m *models.Component,
	lang i18n.Lang,
	machine string,
	c proto.Session,
	upstreamClass, errText string,
	call func(ctx context.Context, machine, method string, params any, out any) error,
	ownerGuard func() bool,
	selectTarget func(userPrompt string, promptClipped bool) (targetMachine string, backupWire assistantwire.ResolvedLaunchWire, failedL, failedM, toL, toM, toEff, prompt, cwd string, readonly, found bool),
	commitBeforeLaunch func(rec assistantwire.PlanTurn1Failover) bool,
	rollbackUnretired func(),
	retireOld func() error,
	onRetireErr func(err error),
	launch func(targetMachine string, backupWire assistantwire.ResolvedLaunchWire, failedL, failedM, toL, toM, toEff, prompt, cwd string, readonly bool) (newMid, newSID, actualToL, actualToM string, err error),
	onLaunchErr func(targetMachine string, err error),
	onSuccess func(newMid, newSID, notice string),
) bool {
	if ownerGuard != nil && !ownerGuard() {
		return false
	}
	userPrompt, promptClipped, ok := VerifyWorkTurn1Transcript(ctx, call, machine, c.SessionID, errText, c.LastText)
	if !ok {
		return false
	}
	if ownerGuard != nil && !ownerGuard() {
		return false
	}
	targetMachine, backupWire, failedL, failedM, toL, toM, toEff, prompt, cwd, readonly, found := selectTarget(userPrompt, promptClipped)
	if !found {
		return false
	}
	if ownerGuard != nil && !ownerGuard() {
		return false
	}
	rec := assistantwire.PlanTurn1Failover{
		FromMachine: machine, FromSession: c.SessionID,
		FromLauncher: failedL, FromModel: failedM,
		ToMachine: targetMachine, ToLauncher: toL, ToModel: toM,
		Reason: upstreamClass, At: time.Now().UTC(),
	}
	if !commitBeforeLaunch(rec) {
		return false
	}
	if ownerGuard != nil && !ownerGuard() {
		if rollbackUnretired != nil {
			rollbackUnretired()
		}
		return false
	}
	if err := retireOld(); err != nil {
		if onRetireErr != nil {
			onRetireErr(err)
		}
		return true
	}
	newMid, newSID, actualToL, actualToM, err := launch(targetMachine, backupWire, failedL, failedM, toL, toM, toEff, prompt, cwd, readonly)
	if err != nil {
		onLaunchErr(targetMachine, err)
		return true
	}
	notice := turnrecovery.WorkTurn1SwitchNotice(lang, failedL, failedM, cmp.Or(actualToL, toL), cmp.Or(actualToM, toM), upstreamClass)
	onSuccess(newMid, newSID, notice)
	return true
}
