package a2ahop

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/dispatchcap"
	"github.com/nwverse/persona/server/internal/assistant/dispatchlimit"
	"github.com/nwverse/persona/server/internal/assistant/launch/launchadapt"
	"github.com/nwverse/persona/server/internal/assistant/relaypriority"
	"github.com/nwverse/persona/server/internal/assistant/spaceprofile/spaceprofileadapt"
	"github.com/nwverse/persona/server/internal/assistant/spacework"
	"github.com/nwverse/persona/server/internal/assistant/toolscope"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/collabwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	a2aSubmitted = "submitted"
	a2aWorking   = "working"
	a2aInput     = "input_required"
	a2aAuth      = "auth_required"
	a2aComplete  = "completed"
	a2aFailed    = "failed"
	a2aCanceled  = "canceled"
	a2aQueued    = relaypriority.A2AQueued
	a2aSending   = relaypriority.A2ASending
	a2aDelivered = relaypriority.A2ADelivered
	a2aUncertain = relaypriority.A2AUncertain
	a2aExpired   = "unconfirmed"
	a2aDiscarded = "discarded"
	a2aMaxText   = 12000
	a2aMaxEvents = 96
)

var (
	errA2AUnavailable    = errors.New("A2A is unavailable for this session")
	errA2ANotFound       = errors.New("A2A task not found")
	errA2AConflict       = errors.New("A2A task changed, retry with the same message_id")
	errA2ACancel         = errors.New("the A2A task cannot be canceled while its turn may be running")
	errA2AInvalid        = errors.New("invalid A2A request")
	errA2ADuplicate      = errors.New("message_id already identifies a different A2A message")
	errA2ATrackDir       = fmt.Errorf("%w: an assistant or space root folder cannot host an A2A Agent; choose a project folder or a subdirectory under the space's work directory for cwd", errA2AUnavailable)
	errA2ALaunchDisabled = fmt.Errorf("%w: starting new A2A subagent sessions is disabled by configuration", errA2AUnavailable)
)

// Exported sentinels share identity with the package-internal errors so the
// root package can keep its historical errA2A* names as bridge variables.
var (
	ErrA2AUnavailable    = errA2AUnavailable
	ErrA2ANotFound       = errA2ANotFound
	ErrA2AConflict       = errA2AConflict
	ErrA2ACancel         = errA2ACancel
	ErrA2AInvalid        = errA2AInvalid
	ErrA2ADuplicate      = errA2ADuplicate
	ErrA2ATrackDir       = errA2ATrackDir
	ErrA2ALaunchDisabled = errA2ALaunchDisabled
)

func a2aLaunchEffective(launch *Launch) (string, string) {
	if launch == nil {
		return "", ""
	}
	if launch.Resolved != nil {
		return cmp.Or(launch.Resolved.LegacyLauncher, launch.Launcher), cmp.Or(launch.Resolved.EffectiveModel(), launch.Model)
	}
	return launch.Launcher, launch.Model
}

type a2aStore interface {
	A2ACreate(context.Context, db.A2ARow) (*db.A2ARow, error)
	A2ARequest(context.Context, string, string) (*db.A2ARow, error)
	A2AGet(context.Context, string) (*db.A2ARow, error)
	A2AList(context.Context, string, string, string, string, string, string, bool, *time.Time, int) ([]db.A2ARow, error)
	A2ACount(context.Context, string, string, string, string, string, *time.Time) (int, error)
	A2AUpdate(context.Context, *db.A2ARow, time.Time, *time.Time) (bool, error)
	A2AClaim(context.Context, int) ([]db.A2ARow, error)
	A2AReady(context.Context, string, string) error
	A2ADispatches(context.Context, string, string, string, time.Time) ([]db.A2ARow, error)
	A2ALaunchesForTargets(context.Context, string, []string) ([]db.A2ARow, error)
}

type a2aRef = assistantwire.A2AEndpoint

type a2aCaller struct {
	Ref   a2aRef
	Owner string
}

type a2aEvent = assistantwire.A2AEvent

type a2aSendMeta struct {
	Priority        string `json:"personaPriority,omitempty"`
	OwnerAuthorized bool   `json:"personaOwnerAuthorized,omitempty"`
	Interrupt       bool   `json:"personaInterrupt,omitempty"`
}

type a2aSendOpts struct {
	Priority        string
	OwnerAuthorized bool
	Interrupt       bool
	// ConfirmPeer runs only for a new tool request to an existing session, with the resolved, sendable row.
	ConfirmPeer func(proto.Session) error
	// PrepareLaunch runs only for a new subagent launch after target validation, dedupe, and permission checks,
	// outside the admission lock, to resolve the launch plan, grant delegated read scopes, and confirm with the user.
	PrepareLaunch func(Device, *a2aLaunch) error
}

type a2aContinueOpts struct {
	ExpectedTarget  *a2aRef
	ExpectedContext string
	CheckSendPolicy bool
	Confirm         func(target a2aRef) error
}

type dispatchStart struct {
	Store a2aStore
	Task  *a2aTask
}

type a2aBody struct {
	Wake              bool       `json:"wake"`
	Events            []a2aEvent `json:"events"`
	Launch            *a2aLaunch `json:"launch,omitempty"`
	Disconnected      bool       `json:"disconnected,omitempty"`
	TargetClosed      bool       `json:"target_closed,omitempty"`
	Hop               int        `json:"hop,omitempty"`
	HopAnswer         bool       `json:"hop_answer,omitempty"`
	Priority          string     `json:"priority,omitempty"`
	OwnerAuthorized   bool       `json:"owner_authorized,omitempty"`
	Interrupt         bool       `json:"interrupt,omitempty"`
	PriorityQueue     bool       `json:"priority_queue,omitempty"`
	UrgentInterrupt   bool       `json:"urgent_interrupt,omitempty"`
	QueueAlertMinutes int        `json:"queue_alert_minutes,omitempty"`
	QueueAlerted      bool       `json:"queue_alerted,omitempty"`
	QueueAlertSeq     int        `json:"queue_alert_seq,omitempty"`
	PreemptedAt       time.Time  `json:"preempted_at,omitzero"`
	// AuthStale fingerprints the turn end and reply seen before an approval; that reply must not complete the task.
	AuthStale string `json:"auth_stale,omitempty"`
	// AuthClearAt is when the stale reply was first observed without the card, allowing resume before explicit failure.
	AuthClearAt time.Time `json:"auth_clear_at,omitzero"`
	// AuthInteractions are the permission/question cards whose resolution may resume this task. Empty means legacy or
	// unattributed cards: their pending state is conservatively followed at session scope.
	AuthInteractions []string `json:"auth_interactions,omitempty"`
	// AuthCardsCaptured prevents later unrelated-turn cards from joining this auth episode.
	AuthCardsCaptured bool `json:"auth_cards_captured,omitempty"`
	// ContentTaint carries transitive external content taint provenance across A2A hops and restarts.
	ContentTaint *proto.ContentTaint `json:"content_taint,omitzero"`
}

type a2aLaunch struct {
	ReadRequest    json.RawMessage                   `json:"read_scopes,omitempty"`
	CWD            string                            `json:"cwd"`
	Worktree       string                            `json:"worktree,omitempty"`
	Launcher       string                            `json:"launcher,omitempty"`
	Runtime        string                            `json:"runtime,omitempty"`
	Channel        string                            `json:"channel,omitempty"`
	Model          string                            `json:"model,omitempty"`
	Effort         string                            `json:"effort,omitempty"`
	Speed          string                            `json:"speed,omitempty"`
	Capability     string                            `json:"capability,omitempty"`
	Tier           string                            `json:"tier,omitempty"` // the Agent preset the caller named; a retry by message_id names it too
	Resolved       *assistantwire.ResolvedLaunchWire `json:"resolved,omitempty"`
	PermissionMode string                            `json:"permission_mode,omitempty"`
	// CallerCeiling/Source capture the authority resolved in the originating request, including its live source
	// permission, before asynchronous delivery runs without that request context.
	CallerCeiling       string `json:"caller_ceiling,omitempty"`
	CallerCeilingSource string `json:"caller_ceiling_source,omitempty"`
	Pending             bool   `json:"pending"`
	Dispatch            bool   `json:"dispatch,omitempty"`
	Subagent            bool   `json:"subagent,omitempty"`
	Branch              string `json:"branch,omitempty"`
	Title               string `json:"title,omitempty"`
	PromptHash          string `json:"prompt_hash,omitempty"`
}

// TaskBody is the exported alias of the decoded A2A task body. The task embeds
// it under this exported name so the root package can construct tasks in its
// white-box tests; the defined type stays unexported for the record ratchet.
type TaskBody = a2aBody

type a2aTask struct {
	db.A2ARow
	TaskBody
}

func (t *a2aTask) Target() a2aRef { return a2aRef{t.TargetMachine, t.TargetSession} }
func (t *a2aTask) Source() a2aRef { return a2aRef{t.SourceMachine, t.SourceSession} }

func (t *a2aTask) Participant(c a2aCaller) bool {
	return t.Owner == c.Owner || c.Ref != (a2aRef{}) && t.Target() == c.Ref
}

func (t *a2aTask) Append(e a2aEvent) {
	t.Events = relaypriority.WithEvent(t.Events, e, time.Now().UTC())
	if e.State != "" {
		t.State = e.State
	}
}

// View projects the task into the wire read model. It is exported because the
// root A2A tool/HTTP adapters (which remain in the root package this stage)
// read the same projection through the shared task alias.
func (t *a2aTask) View() a2aTaskView {
	out := a2aTaskView{ID: t.ID, Context: t.Context, Source: t.Source(), Target: t.Target(), State: t.State, Queued: t.State == a2aQueued,
		Priority: t.Priority, OwnerAuthorized: t.OwnerAuthorized, Interrupt: t.Interrupt, QueueAlerted: t.QueueAlerted,
		Events: t.Events, Disconnected: t.Disconnected}
	if r := t.Launch; r != nil && r.Resolved != nil {
		out.Capability = dispatchcap.DisplayCapability(r.Resolved.Capability, r.Resolved.LegacyMode)
		out.PermissionMode, out.Notices = r.Resolved.LegacyMode, r.Resolved.Notices
	}
	relaypriority.SetWaiting(&out, time.Now())
	return out
}

func DecodeA2A(row *db.A2ARow, err error) (*a2aTask, error) {
	if row == nil || err != nil {
		return nil, err
	}
	t := &a2aTask{A2ARow: *row}
	if err := json.Unmarshal(row.Body, &t.TaskBody); err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Engine) A2AConfig(ctx context.Context) assistantwire.A2AConfig {
	cfg := s.hello(ctx)
	if cfg.Assistant.Standby {
		return assistantwire.A2AConfig{Machines: []string{}}
	}
	return cfg.Agents.A2A
}

func (s *Engine) A2AStore() (a2aStore, error) {
	st, ok := s.store().(a2aStore)
	if !ok || st == nil {
		return nil, errA2AUnavailable
	}
	return st, nil
}

func (s *Engine) A2AMachineAllowed(ctx context.Context, cfg assistantwire.A2AConfig, machine string) bool {
	if machine == "" || cfg.Machines != nil && !slices.Contains(cfg.Machines, machine) ||
		s.machinePending(ctx, machine) {
		return false
	}
	return s.machineKnown(ctx, machine)
}

// dispatchRetry: messageID names a dispatch this Agent asked for already (admitDispatchA2A answers it and matches the
// tier it named then), so its tier is not resolved again.
func (s *Engine) DispatchRetry(ctx context.Context, from a2aRef, messageID string) bool {
	if messageID == "" {
		return false
	}
	st, err := s.A2AStore()
	if err != nil {
		return false
	}
	row, err := st.A2ARequest(ctx, a2aSessionCaller(from).Owner, messageID)
	return err == nil && row != nil
}

// Persona binds callers to Node-attested sessions and keeps discovery and delivery
// within the owning manager's confirmed computers. Peer discovery and unsolicited
// peer sends exclude subagents; A2A-launched subagents remain eligible as the target
// endpoint of their own launch task (A2ATaskEndpointAllowed / a2aToolAllowed).
func (s *Engine) A2AAllowed(ctx context.Context, cfg assistantwire.A2AConfig, ref a2aRef) bool {
	return s.A2AEndpointAllowed(ctx, cfg, ref, false)
}

func (s *Engine) A2AEndpointAllowed(ctx context.Context, cfg assistantwire.A2AConfig, ref a2aRef, allowSubagent bool) bool {
	if ref.Session == "" || !s.A2AMachineAllowed(ctx, cfg, ref.Machine) || s.conversationAvailable(ctx, ref.Machine, ref.Session) != nil {
		return false
	}
	if machine := s.logicalExecutionMachine(ctx, ref.Machine, ref.Session); machine != ref.Machine && !s.A2AMachineAllowed(ctx, cfg, machine) {
		return false
	}
	if !allowSubagent && s.isA2ASubagent(ctx, ref) {
		return false
	}
	if row, ok := s.nodeSession(ref.Machine, ref.Session); ok {
		visible := relaypriority.A2ADiscoverable(row)
		if allowSubagent {
			visible = relaypriority.A2AEndpointVisible(row)
		}
		if !visible || s.hiddenByDirectory(ref.Machine, row) {
			return false
		}
	}
	if row, ok, _ := s.archivedRow(ctx, ref.Machine, ref.Session); ok && row.Archived {
		return false
	}
	_, guest, err := s.guestOf(ctx, ref.Machine, ref.Session)
	return err == nil && !guest
}

// A2ATaskEndpointAllowed permits an A2A-launched subagent to act as the target endpoint
// of its own launch task, while keeping peer discovery closed to subagents.
func (s *Engine) A2ATaskEndpointAllowed(ctx context.Context, cfg assistantwire.A2AConfig, ref a2aRef, t *a2aTask) bool {
	allowSubagent := t != nil && t.Launch != nil && t.Target() == ref
	return s.A2AEndpointAllowed(ctx, cfg, ref, allowSubagent)
}

// a2aToolAllowed checks whether ref may invoke A2A tools (peers and A2A-launched subagents reporting or reading their
// own task).
func (s *Engine) A2AToolAllowed(ctx context.Context, cfg assistantwire.A2AConfig, ref a2aRef) bool {
	return s.A2AEndpointAllowed(ctx, cfg, ref, s.isA2ASubagent(ctx, ref))
}

// a2aSessionRow is ref as its computer lists it (the node's cached row, else asked), with the hub's Assistant flag
// (a2aDecorated). A conversation calling its own tools before its computer has listed it (its first turn) uses the
// directory its node attested with the call (callerCwd).
func (s *Engine) A2ASessionRow(ctx context.Context, ref a2aRef) (proto.Session, bool) {
	if row, ok := s.nodeSession(ref.Machine, ref.Session); ok {
		return s.A2ADecorated(row), true
	}
	if row, ok := s.session(ctx, ref.Machine, ref.Session); ok {
		return s.A2ADecorated(row), true
	}
	if cwd := s.callerCwd(ctx, ref.Machine, ref.Session); cwd != "" {
		return s.A2ADecorated(proto.Session{SessionID: ref.Session, MachineID: ref.Machine, Cwd: cwd}), true
	}
	return proto.Session{}, false
}

// a2aDecorated is row with the Assistant flag the hub's own lists carry (isAssistantRow): a node lists only the
// directory, so its rows say Assistant=false for every assistant conversation, a space's included.
func (s *Engine) A2ADecorated(row proto.Session) proto.Session {
	if !row.LogicalPlaceholder {
		row.Assistant = s.isAssistantRow(row)
	}
	return row
}

// a2aSpaceOf returns ref's space slug ("" for main/ordinary sessions).
func (s *Engine) A2ASpaceOf(ctx context.Context, ref a2aRef) string {
	if ref.Session == "" {
		return ""
	}
	if row, ok := s.A2ASessionRow(ctx, ref); ok && runSpace(row) != "" {
		return runSpace(row)
	}
	sp, _ := s.selfSpace(ctx, ref.Session)
	return sp
}

func (s *Engine) A2ATargetHiddenByPrivacy(ctx context.Context, from, to a2aRef) bool {
	targetSpace := s.A2ASpaceOf(ctx, to)
	return targetSpace != "" && targetSpace != s.A2ASpaceOf(ctx, from) && s.trackPolicy(ctx, targetSpace).DenyMainRead
}

func a2aTaskSendable(session proto.Session, t *a2aTask, to a2aRef) bool {
	if t != nil && t.Launch != nil && t.Target() == to {
		return relaypriority.A2AEndpointSendable(session)
	}
	return relaypriority.A2ASendable(session)
}

func (s *Engine) A2ASession(ctx context.Context, cfg assistantwire.A2AConfig, ref a2aRef) (proto.Session, error) {
	if !s.A2AAllowed(ctx, cfg, ref) {
		return proto.Session{}, s.A2AEndpointRefusal(ctx, cfg, ref)
	}
	list, err := s.sessions(ctx, ref.Machine)
	for _, sess := range list {
		sess = s.A2ADecorated(sess)
		if sess.SessionID != ref.Session {
			continue
		}
		if relaypriority.A2ASendable(sess) {
			return sess, nil
		}
		if !sess.IsSubagent && (runSpace(sess) == "" || !s.trackPolicy(ctx, runSpace(sess)).DenyMainRead) && !sess.HiddenByDirectory() && !s.hiddenByDirectory(ref.Machine, sess) {
			if sess.IsDeleted() {
				return proto.Session{}, fmt.Errorf("%w: the receiving session was deleted", errA2AUnavailable)
			}
			if sess.Archived {
				return proto.Session{}, fmt.Errorf("%w: the receiving session is archived", errA2AUnavailable)
			}
		}
		return proto.Session{}, errA2ANotFound
	}
	if errors.Is(err, apierr.ErrOffline) {
		return proto.Session{}, fmt.Errorf("%w: the receiving computer is offline", errA2AUnavailable)
	}
	return proto.Session{}, errA2ANotFound
}

func (s *Engine) A2ASessionsOn(ctx context.Context, machine string) []proto.Session {
	list, _ := s.sessions(ctx, machine)
	for i := range list {
		list[i] = s.A2ADecorated(list[i])
	}
	return list
}

func (s *Engine) A2ASave(ctx context.Context, st a2aStore, t *a2aTask) error {
	raw, err := json.Marshal(t.TaskBody)
	if err != nil {
		return err
	}
	t.Body = raw
	next := relaypriority.A2ANextCheck(
		t.State == a2aQueued, relaypriority.A2ATerminal(t.State),
		slices.ContainsFunc(t.Events, a2aActiveDelivery),
		slices.ContainsFunc(t.Events, func(e a2aEvent) bool { return e.Kind != "message" && a2aActiveDelivery(e) }),
		t.UrgentInterrupt && t.Interrupt && relaypriority.IsUrgent(t.Priority, t.OwnerAuthorized) && t.PreemptedAt.IsZero(),
		!t.QueueAlerted && t.Wake && t.SourceSession != "",
		t.Created, time.Now(), t.QueueAlertMinutes,
	)
	status := t.Created
	for i := len(t.Events) - 1; i >= 0; i-- {
		if t.Events[i].State != "" {
			status = t.Events[i].At
			break
		}
	}
	ok, err := st.A2AUpdate(ctx, &t.A2ARow, status, next)
	if err != nil {
		return err
	}
	if !ok {
		return errA2AConflict
	}
	if relaypriority.A2ATerminal(t.State) || t.State == a2aInput || t.State == a2aAuth {
		s.A2ASignal()
	}
	return nil
}

func a2aActiveDelivery(e a2aEvent) bool {
	return e.Delivery == a2aQueued || e.Delivery == a2aSending || e.Delivery == a2aUncertain
}

// EarlierDeliveryPending is the A2A receipt seq gate (C): a later event waits while an earlier same-task event is queued/sending.
func EarlierDeliveryPending(t *a2aTask, i int) bool {
	return relaypriority.EarlierPending(t.Events, i)
}

func (s *Engine) A2AValidateSendOpts(ctx context.Context, c a2aCaller, opts a2aSendOpts) (a2aSendOpts, error) {
	callerIsMain := c.Ref.Session != "" && c.Ref.Session == s.settings(ctx).Main
	callerIsOwnerDevice := strings.HasPrefix(c.Owner, "device:")
	norm, err := relaypriority.ValidateA2A(opts.Priority, opts.OwnerAuthorized, opts.Interrupt, callerIsMain, callerIsOwnerDevice)
	if err != nil {
		return a2aSendOpts{}, fmt.Errorf("%w: %v", errA2AInvalid, err)
	}
	opts.Priority = norm
	return opts, nil
}

func ValidateLaunchTarget(s *Engine, ctx context.Context, cfg assistantwire.A2AConfig, caller, to a2aRef, contextID string, launch *a2aLaunch) (Device, error) {
	if caller.Session == "" || to.Session != "" || contextID != "" {
		return Device{}, errA2AInvalid
	}
	dev, ok := s.machineByName(ctx, to.Machine)
	callerSpace := s.A2ASpaceOf(ctx, caller)
	autoSpaceWorkdir := false
	if launch.CWD == "" && ok && callerSpace != "" && callerSpace != SpaceHealth && !s.trackPolicy(ctx, callerSpace).DenyMainRead {
		if track, tracked := s.spaceTrack(ctx, callerSpace); tracked {
			track.Config = spaceprofileadapt.WithDefaultWorkdirRoot(track.Config)
			launch.CWD = spacework.SpaceWorkdir(spacework.SpaceDir(dev.DataDir, dev.Home, track.DirName), track.Config.WorkDirRoot, "")
			autoSpaceWorkdir = launch.CWD != ""
		}
	}
	cwd, perm, err := relaypriority.ValidateA2ALaunchParams(caller.Session, to.Machine, to.Session, contextID, launch.CWD, launch.PermissionMode, dev.ID, dev.Home, ok && s.A2AMachineAllowed(ctx, cfg, to.Machine), errA2AInvalid, errA2AUnavailable)
	if err != nil {
		return Device{}, err
	}
	launch.CWD, launch.PermissionMode, launch.Subagent = spacework.NormalizeCwd(cwd, dev.Home), perm, true
	if callerSpace != "" {
		cat := s.workdirCatalog(ctx, dev)
		_, verdict := cat.JudgeWorkdirForCaller(launch.CWD, callerSpace)
		if verdict.Rejected() {
			return Device{}, errA2ATrackDir
		}
	}
	if s.agentWorkdirBlocked(ctx, dev, launch.CWD) {
		return Device{}, errA2ATrackDir
	}
	if autoSpaceWorkdir {
		if err := s.EnsureSpaceWorkdir(ctx, dev, callerSpace, launch.CWD); err != nil {
			return Device{}, err
		}
	}
	return dev, nil
}

// ensureSpaceWorkdir creates an omitted A2A target below the Space through the node's managed Space-workspace
// operation, which makes it 0700 and rejects symbolic links. The isolated sibling cwd allocated by that operation is
// not used by A2A; the launch continues in the returned Space target directory.
func (s *Engine) EnsureSpaceWorkdir(ctx context.Context, dev Device, space, cwd string) error {
	track, _ := s.spaceTrack(ctx, space)
	if _, err := s.prepareSpace(ctx, dev.ID, space); err != nil {
		return fmt.Errorf("%w: %v", errA2AUnavailable, err)
	}
	spaceDir := spacework.SpaceDir(dev.DataDir, dev.Home, track.DirName)
	rel := strings.TrimPrefix(cwd, spaceDir+"/")
	if spaceDir == "" || rel == cwd || rel == "" || strings.HasPrefix(rel, "../") {
		return errA2ATrackDir
	}
	err := s.call(ctx, dev.ID, nodeproto.MethodWorkspaceSpacePrepare, nodeproto.SpaceWorkspaceRequest{
		TodoID: nodeproto.ScratchID(spacework.A2AWorkspaceID(space)), Slug: space, SpaceDir: spaceDir, TargetSubpath: rel,
	}, new(nodeproto.SpaceWorkspaceResult))
	if err != nil {
		return fmt.Errorf("%w: %v", errA2AUnavailable, err)
	}
	return nil
}

// commitNewTask is the single atomic A2A task creation boundary shared by A2AStart and AdmitDispatch.
// It marshals the task body, creates the row (or resolves a concurrent same-request retry via CheckRetry),
// and indexes subagent launches. createdNew reports whether this call persisted a brand-new row rather than
// returning an idempotent retry.
func (s *Engine) commitNewTask(ctx context.Context, st a2aStore, t *a2aTask, checkTo a2aRef, requestContext, checkText string, wake bool, launch *a2aLaunch, opts a2aSendOpts) (*a2aTask, bool, error) {
	raw, err := json.Marshal(t.TaskBody)
	if err != nil {
		return nil, false, err
	}
	t.Body = raw
	created, err := DecodeA2A(st.A2ACreate(ctx, t.A2ARow))
	out, err := CheckRetry(created, err, checkTo, requestContext, checkText, wake, launch, opts)
	if err != nil || out == nil {
		return out, false, err
	}
	if out.Launch != nil {
		s.recordA2ASubagent(out)
	}
	return out, out.ID == t.ID, nil
}

func (s *Engine) A2AStart(ctx context.Context, st a2aStore, cfg assistantwire.A2AConfig, c a2aCaller, to a2aRef, id, contextID, text string, wake bool, launch *a2aLaunch, sendOpts ...a2aSendOpts) (*a2aTask, error) {
	if !relaypriority.ValidA2AID(id) || !relaypriority.ValidA2AText(text) || contextID != "" && !relaypriority.ValidA2AID(contextID) {
		return nil, errA2AInvalid
	}
	var opts a2aSendOpts
	if len(sendOpts) > 0 {
		var err error
		if opts, err = s.A2AValidateSendOpts(ctx, c, sendOpts[0]); err != nil {
			return nil, err
		}
	}
	if to == c.Ref {
		return nil, errA2AInvalid
	}
	// Concurrent retries may share an approval. Compare only the context supplied by the caller.
	requestContext := contextID
	if launch != nil {
		explicitCallerCeiling := launch.CallerCeiling != ""
		dev, err := ValidateLaunchTarget(s, ctx, cfg, c.Ref, to, contextID, launch)
		if err != nil {
			return nil, err
		}
		requestedPermissionMode := launch.PermissionMode
		// Check for an idempotent retry BEFORE validating current launch toggle, caller permission,
		// model resolution, or user confirmation, so a caller recovering from a lost launch reply
		// is never blocked by later policy/mode changes or re-prompted.
		if old, err := DecodeA2A(st.A2ARequest(ctx, c.Owner, id)); old != nil || err != nil {
			return CheckRetry(old, err, to, requestContext, text, wake, launch, opts)
		}
		if !cfg.LaunchAllowed() {
			return nil, errA2ALaunchDisabled
		}
		if !explicitCallerCeiling {
			launch.CallerCeiling, launch.CallerCeilingSource = s.callerCapabilityCeiling(ctx, c.Ref.Machine, c.Ref.Session)
		}
		if requestedPermissionMode != "" {
			if launch.PermissionMode, err = s.A2ALaunchPermissionMode(ctx, c.Ref, requestedPermissionMode); err != nil {
				return nil, err
			}
		}
		if opts.PrepareLaunch != nil {
			if err := opts.PrepareLaunch(dev, launch); err != nil {
				return nil, err
			}
			// Re-check for an idempotent retry before revalidating live launch policy so a
			// concurrent caller that raced through PrepareLaunch for an already-committed
			// request still gets its task back even if policy tightened afterward.
			if old, err := DecodeA2A(st.A2ARequest(ctx, c.Owner, id)); old != nil || err != nil {
				return CheckRetry(old, err, to, requestContext, text, wake, launch, opts)
			}
			// PrepareLaunch may block waiting for user confirmation; revalidate launch
			// enablement, target policy, caller ceiling, and launch permission mode against
			// live state before acquiring the admission lock and committing.
			liveCfg := s.A2AConfig(ctx)
			if !cfg.LaunchAllowed() || !liveCfg.LaunchAllowed() {
				return nil, errA2ALaunchDisabled
			}
			if liveCfg.Machines != nil && !s.A2AMachineAllowed(ctx, liveCfg, to.Machine) {
				return nil, errA2AUnavailable
			}
			if _, err := ValidateLaunchTarget(s, ctx, cfg, c.Ref, to, contextID, launch); err != nil {
				return nil, err
			}
			if !explicitCallerCeiling {
				launch.CallerCeiling, launch.CallerCeilingSource = s.callerCapabilityCeiling(ctx, c.Ref.Machine, c.Ref.Session)
			}
			if requestedPermissionMode != "" {
				if launch.PermissionMode, err = s.A2ALaunchPermissionMode(ctx, c.Ref, requestedPermissionMode); err != nil {
					return nil, err
				}
			}
			if err := s.checkResolvedLaunchCeiling(ctx, launch); err != nil {
				return nil, err
			}
		}
		s.admit.Lock()
		defer s.admit.Unlock()
		if old, err := DecodeA2A(st.A2ARequest(ctx, c.Owner, id)); old != nil || err != nil {
			return CheckRetry(old, err, to, requestContext, text, wake, launch, opts)
		}
		to.Session = newStartSessionID()
		if !s.A2AEndpointAllowed(ctx, cfg, to, true) {
			return nil, errA2AUnavailable
		}
		if err := s.checkDispatchCapacity(ctx, c.Ref, time.Now(), dispatchlimit.SurfaceA2A); err != nil {
			return nil, err
		}
		effLauncher, effModel := a2aLaunchEffective(launch)
		if err := s.d.AdmitA2AStopLoss(ctx, c.Ref, to, effLauncher, effModel); err != nil {
			return nil, err
		}
		taskID := randomHex(16)
		if err := s.d.AdmitA2ALaunchBudget(ctx, c.Ref, taskID); err != nil {
			return nil, err
		}
		alertMins := 0
		if d := cfg.QueueAlertAfter(); d > 0 && wake && c.Ref.Session != "" {
			alertMins = int(d / time.Minute)
		}
		ct := s.d.PropagateA2ATaint(ctx, c.Ref, nil, text, true)
		t := a2aTask{A2ARow: db.A2ARow{ID: taskID, Owner: c.Owner, Request: id, Context: randomHex(16),
			TargetMachine: to.Machine, TargetSession: to.Session, SourceMachine: c.Ref.Machine, SourceSession: c.Ref.Session},
			TaskBody: a2aBody{Wake: wake, Launch: launch,
				Priority: opts.Priority, OwnerAuthorized: opts.OwnerAuthorized, Interrupt: opts.Interrupt,
				PriorityQueue: cfg.PriorityQueueEnabled(), UrgentInterrupt: cfg.UrgentInterruptEnabled(), QueueAlertMinutes: alertMins,
				ContentTaint: ct}}
		t.Append(a2aEvent{ID: id, Kind: "message", Text: text, State: a2aSubmitted, Delivery: a2aQueued})
		out, createdNew, err := s.commitNewTask(ctx, st, &t, to, requestContext, text, wake, launch, opts)
		if err == nil && createdNew {
			s.A2ASignal()
		}
		return out, err
	}
	if s.A2ATargetHiddenByPrivacy(ctx, c.Ref, to) {
		return nil, errA2AUnavailable
	}
	if !s.A2AEndpointAllowed(ctx, cfg, to, false) {
		return nil, s.A2AEndpointRefusal(ctx, cfg, to)
	}
	if old, err := DecodeA2A(st.A2ARequest(ctx, c.Owner, id)); old != nil || err != nil {
		return CheckRetry(old, err, to, requestContext, text, wake, nil, opts)
	}
	if c.Ref.Session != "" && !s.A2AAllowed(ctx, cfg, c.Ref) {
		return nil, errA2AUnavailable
	}
	targetSess, err := s.A2ASession(ctx, cfg, to)
	if err != nil {
		if errors.Is(err, errA2ANotFound) && s.A2ATargetMachineOffline(ctx, to) {
			return nil, fmt.Errorf("%w: the receiving computer is offline", errA2AUnavailable)
		}
		return nil, err
	}
	if contextID == "" {
		contextID = randomHex(16)
	} else if rows, err := st.A2AList(ctx, c.Owner, to.Machine, to.Session, contextID, "", "", false, nil, 1); err != nil {
		return nil, err
	} else if len(rows) == 0 {
		return nil, errA2ANotFound
	}
	if opts.ConfirmPeer != nil {
		if err := opts.ConfirmPeer(targetSess); err != nil {
			return nil, err
		}
	}
	now := s.a2aWakes.clock()
	hop, hopAnswer, err := s.A2ACheckHop(ctx, c.Ref, to)
	if err != nil {
		return nil, err
	}
	probe := a2aTask{
		A2ARow:   db.A2ARow{Owner: c.Owner, TargetMachine: to.Machine, TargetSession: to.Session, SourceMachine: c.Ref.Machine, SourceSession: c.Ref.Session},
		TaskBody: a2aBody{Wake: wake, Priority: opts.Priority, OwnerAuthorized: opts.OwnerAuthorized, Interrupt: opts.Interrupt, UrgentInterrupt: cfg.UrgentInterruptEnabled()},
	}
	initialReason, disconnected, err := s.A2APlanDelivery(ctx, &probe, targetSess, now)
	if err != nil {
		return nil, err
	}
	alertMins := 0
	if d := cfg.QueueAlertAfter(); d > 0 && wake && c.Ref.Session != "" {
		alertMins = int(d / time.Minute)
	}
	if err := s.d.AdmitA2AStopLoss(ctx, c.Ref, to, cmp.Or(targetSess.Launcher, targetSess.Agent), targetSess.Model); err != nil {
		return nil, err
	}
	taskID := randomHex(16)
	ct := s.d.PropagateA2ATaint(ctx, c.Ref, nil, text, false)
	t := a2aTask{A2ARow: db.A2ARow{ID: taskID, Owner: c.Owner, Request: id, Context: contextID,
		TargetMachine: to.Machine, TargetSession: to.Session, SourceMachine: c.Ref.Machine, SourceSession: c.Ref.Session},
		TaskBody: a2aBody{Wake: wake, Disconnected: disconnected, Hop: hop, HopAnswer: hopAnswer,
			Priority: opts.Priority, OwnerAuthorized: opts.OwnerAuthorized, Interrupt: opts.Interrupt,
			PriorityQueue: cfg.PriorityQueueEnabled(), UrgentInterrupt: cfg.UrgentInterruptEnabled(), QueueAlertMinutes: alertMins,
			ContentTaint: ct}}
	t.Append(a2aEvent{ID: id, Kind: "message", Text: text, State: a2aSubmitted, Delivery: a2aQueued, DeliveryReason: initialReason})
	out, createdNew, err := s.commitNewTask(ctx, st, &t, to, requestContext, text, wake, nil, opts)
	if err == nil && createdNew {
		if hopAnswer {
			s.A2AConsumeHopAnswer(ctx, c.Ref.Session)
		}
		if out.Wake && c.Ref.Machine != "" && c.Ref.Session != "" && to.Session != "" {
			// Retiring the sender's pending agent_send wait avoids a duplicate turn-end wake
			// when an outside session replies directly through a2a_send (#16407).
			s.dismissAgentSendReplyTarget(to.Session, SessionRef{MachineID: c.Ref.Machine, SessionID: c.Ref.Session}, s.a2aWakes.clock())
		}
		s.A2ASignal()
	}
	return out, err
}

// AdmitDispatch answers a retry by requestID with its task, or admits a new dispatch_start launch
// under the shared A2A admission lock and atomically commits its A2A task record with Delivery=sending.
// Managers without an A2A store still enforce capacity, online, refusal, stop-loss and budget checks,
// then return (nil, false, nil) so the legacy dispatch path continues.
func (s *Engine) AdmitDispatch(ctx context.Context, from a2aRef, target, requestID, prompt string, launch a2aLaunch, now time.Time, refused error, surface string) (*dispatchStart, bool, error) {
	digest := sha256.Sum256([]byte(prompt))
	launch.PromptHash = hex.EncodeToString(digest[:])
	s.admit.Lock()
	defer s.admit.Unlock()

	st, storeErr := s.A2AStore()
	caller := a2aSessionCaller(from)
	if storeErr == nil && requestID != "" {
		row, err := DecodeA2A(st.A2ARequest(ctx, caller.Owner, requestID))
		if row != nil || err != nil {
			cfg := s.A2AConfig(ctx)
			if !s.A2AToolAllowed(ctx, cfg, from) || row != nil && !s.A2ATaskEndpointAllowed(ctx, cfg, row.Target(), row) {
				return nil, false, errA2AUnavailable
			}
			launch.Dispatch, launch.Subagent = true, true
			row, err = CheckRetry(row, err, a2aRef{Machine: target}, "", prompt, true, &launch)
			return &dispatchStart{Store: st, Task: row}, true, err
		}
	}
	if err := s.checkDispatchCapacity(ctx, from, now, surface); err != nil {
		return nil, false, err
	}
	if dev, ok := s.machineByName(ctx, target); !ok || !dev.Online && !dev.Reachable {
		return nil, false, fmt.Errorf("%s is offline; nothing was started", target)
	}
	if refused != nil {
		return nil, false, refused
	}
	var to a2aRef
	if storeErr == nil {
		to = a2aRef{Machine: target, Session: newStartSessionID()}
		cfg := s.A2AConfig(ctx)
		if !s.A2AToolAllowed(ctx, cfg, from) || !s.A2AEndpointAllowed(ctx, cfg, to, true) {
			return nil, false, errA2AUnavailable
		}
		if requestID == "" {
			requestID = randomHex(16)
		}
		if !relaypriority.ValidA2AID(requestID) {
			return nil, false, errA2AInvalid
		}
	}
	effLauncher, effModel := a2aLaunchEffective(&launch)
	if err := s.d.AdmitA2AStopLoss(ctx, from, a2aRef{Machine: target}, effLauncher, effModel); err != nil {
		return nil, false, err
	}
	taskID := randomHex(16)
	if err := s.d.AdmitA2ALaunchBudget(ctx, from, taskID); err != nil {
		return nil, false, err
	}
	if storeErr != nil {
		// Managers without the A2A store retain the legacy dispatch path.
		return nil, false, nil
	}
	launch.Dispatch, launch.Pending, launch.Subagent = true, true, true
	attempted := time.Now().UTC()
	ct := s.d.PropagateA2ATaint(ctx, from, nil, prompt, true)
	task := a2aTask{
		A2ARow: db.A2ARow{ID: taskID, Owner: caller.Owner, Request: requestID, Context: randomHex(16),
			TargetMachine: to.Machine, TargetSession: to.Session, SourceMachine: from.Machine, SourceSession: from.Session},
		TaskBody: a2aBody{Wake: true, Launch: &launch, ContentTaint: ct},
	}
	task.Append(a2aEvent{ID: requestID, Kind: "message", Text: relaypriority.CleanText(prompt), State: a2aSubmitted, Delivery: a2aSending, Attempted: attempted})
	row, createdNew, err := s.commitNewTask(ctx, st, &task, to, "", prompt, true, &launch, a2aSendOpts{})
	if err != nil {
		return nil, false, err
	}
	return &dispatchStart{Store: st, Task: row}, !createdNew, nil
}

func PermissionRank(mode string) (int, bool) { return relaypriority.PermissionRank(mode) }

func (s *Engine) A2ALaunchPermissionMode(ctx context.Context, caller a2aRef, requested string) (string, error) {
	proof := devicewire.SourcePermissionFrom(ctx)
	mode, err := relaypriority.ResolveLaunchPermissionMode(requested, proof.Valid(), proof.Session, caller.Session, proof.Class, errA2AInvalid)
	if err != nil || mode == "plan" {
		return mode, err
	}
	if ceiling, source := s.callerCapabilityCeiling(ctx, caller.Machine, caller.Session); !dispatchcap.Covers(ceiling, dispatchcap.ModeRequiredCeiling(mode)) {
		why := launchadapt.CeilingSourceText(string(s.lang(ctx)), source).Text
		return "", fmt.Errorf("%w: %s", errA2AInvalid, i18n.T(s.lang(ctx), "assistant-execution.refusal_mode_exceeds_ceiling", i18n.Args{"requested": requested, "ceiling": ceiling, "source": why}))
	}
	return mode, nil
}

// checkResolvedLaunchCeiling verifies that a launch plan resolved before user
// confirmation still fits within the caller's refreshed live capability ceiling.
func (s *Engine) checkResolvedLaunchCeiling(ctx context.Context, launch *a2aLaunch) error {
	if launch == nil || launch.Resolved == nil || launch.CallerCeiling == "" {
		return nil
	}
	exceeded := ""
	if capLevel := strings.TrimSpace(launch.Resolved.Capability); capLevel != "" && !dispatchcap.Covers(launch.CallerCeiling, capLevel) {
		exceeded = capLevel
	} else if mode := strings.TrimSpace(launch.Resolved.LegacyMode); mode != "" && mode != "plan" && !dispatchcap.Covers(launch.CallerCeiling, dispatchcap.ModeRequiredCeiling(mode)) {
		exceeded = mode
	}
	if exceeded == "" {
		return nil
	}
	why := launchadapt.CeilingSourceText(string(s.lang(ctx)), launch.CallerCeilingSource).Text
	return fmt.Errorf("%w: %s", errA2AInvalid, i18n.T(s.lang(ctx), "assistant-execution.refusal_mode_exceeds_ceiling", i18n.Args{"requested": exceeded, "ceiling": launch.CallerCeiling, "source": why}))
}

func CheckRetry(t *a2aTask, err error, to a2aRef, contextID, text string, wake bool, launch *a2aLaunch, sendOpts ...a2aSendOpts) (*a2aTask, error) {
	if err != nil {
		return nil, err
	}
	if t == nil || len(t.Events) == 0 {
		return nil, errA2ANotFound
	}
	var opts a2aSendOpts
	if len(sendOpts) > 0 {
		opts = sendOpts[0]
	}
	targetMatches := t.Target() == to && t.Launch == nil && launch == nil
	textMatches := t.Events[0].Text == text
	if t.Launch != nil && launch != nil {
		targetMatches = t.TargetMachine == to.Machine && t.Launch.CWD == launch.CWD && t.Launch.Launcher == launch.Launcher &&
			t.Launch.Runtime == launch.Runtime && t.Launch.Channel == launch.Channel && t.Launch.Model == launch.Model &&
			t.Launch.Effort == launch.Effort && t.Launch.Speed == launch.Speed && t.Launch.Capability == launch.Capability &&
			t.Launch.PermissionMode == launch.PermissionMode && t.Launch.Dispatch == launch.Dispatch && t.Launch.Branch == launch.Branch
		targetMatches = targetMatches && toolscope.SameRequest(t.Launch.ReadRequest, launch.ReadRequest) && t.Launch.Tier == launch.Tier // the tier as named, not what it resolved to
		if t.Launch.Dispatch {
			textMatches = t.Launch.PromptHash == launch.PromptHash
		}
	}
	if !targetMatches || contextID != "" && t.Context != contextID || !textMatches || t.Wake != wake ||
		t.Priority != opts.Priority || t.OwnerAuthorized != opts.OwnerAuthorized || t.Interrupt != opts.Interrupt {
		return nil, errA2ADuplicate
	}
	return t, nil
}

func (s *Engine) A2AGet(ctx context.Context, st a2aStore, cfg assistantwire.A2AConfig, c a2aCaller, id string) (*a2aTask, error) {
	t, err := DecodeA2A(st.A2AGet(ctx, id))
	if err != nil {
		return nil, err
	}
	if t == nil || !t.Participant(c) || !s.A2ATaskVisible(ctx, cfg, c, t) {
		return nil, errA2ANotFound
	}
	return t, nil
}

func (s *Engine) A2ATaskVisible(ctx context.Context, cfg assistantwire.A2AConfig, c a2aCaller, t *a2aTask) bool {
	if !GroupVisible(t.Owner, c.Owner, t.Events) || t.SourceSession != "" && !s.A2ATaskEndpointAllowed(ctx, cfg, t.Source(), t) {
		return false
	}
	return s.A2ATaskEndpointAllowed(ctx, cfg, t.Target(), t) ||
		t.Owner == c.Owner && s.A2AMachineAllowed(ctx, cfg, t.TargetMachine) &&
			(t.TargetClosed || relaypriority.A2ATerminal(t.State) && s.A2AEndpointClosed(ctx, cfg, t.Target()))
}

func (s *Engine) A2AMutate(ctx context.Context, st a2aStore, cfg assistantwire.A2AConfig, c a2aCaller, id string, change func(*a2aTask) (bool, error)) (*a2aTask, error) {
	for range 5 {
		t, err := s.A2AGet(ctx, st, cfg, c, id)
		if err != nil {
			return nil, err
		}
		changed, err := change(t)
		if err != nil || !changed {
			return t, err
		}
		if err = s.A2ASave(ctx, st, t); !errors.Is(err, errA2AConflict) {
			return t, err
		}
	}
	return nil, errA2AConflict
}

func AppendOnce(t *a2aTask, ev a2aEvent) (bool, error) {
	for _, old := range t.Events {
		if old.ID == ev.ID {
			if old.Kind != ev.Kind || old.Text != ev.Text || old.State != ev.State {
				return false, errA2ADuplicate
			}
			return false, nil
		}
	}
	limit := a2aMaxEvents - 2
	if relaypriority.A2ATerminal(ev.State) {
		limit = a2aMaxEvents
	}
	if relaypriority.A2ATerminal(t.State) || len(t.Events) >= limit {
		return false, fmt.Errorf("%w: task is closed or its history is full", errA2AInvalid)
	}
	t.Append(ev)
	return true, nil
}

func Return(t *a2aTask, ev a2aEvent) a2aEvent {
	if t.SourceSession != "" && t.Wake && ev.Kind == "status" {
		ev.Delivery = a2aQueued
	}
	return ev
}

func (s *Engine) A2AContinueWithPlan(ctx context.Context, t *a2aTask, id, text string) (bool, error) {
	if !relaypriority.ValidA2AID(id) || !relaypriority.ValidA2AText(text) || slices.ContainsFunc(t.Events, func(e a2aEvent) bool { return e.ID == id }) || t.State != a2aInput {
		return Continue(t, id, text)
	}
	var reason string
	var disconnected bool
	to := t.Target()
	if s.A2ATargetMachineOffline(ctx, to) {
		reason, disconnected = a2aComputerOfflineWaitingReason, true
	} else if sess, ok, err := s.sessionNow(ctx, to.Machine, to.Session); err == nil && ok {
		var planErr error
		reason, disconnected, planErr = s.A2APlanDelivery(ctx, t, s.A2ADecorated(sess), s.a2aWakes.clock())
		if planErr != nil {
			return false, planErr
		}
	} else if errors.Is(err, apierr.ErrOffline) {
		reason, disconnected = a2aComputerOfflineWaitingReason, true
	}
	changed, err := Continue(t, id, text)
	if err != nil || !changed {
		return changed, err
	}
	if ct := s.d.PropagateA2ATaint(ctx, t.Source(), nil, text, t.Launch != nil); ct.Active() {
		t.ContentTaint = proto.MergeContentTaint(t.ContentTaint, ct)
	}
	if reason != "" {
		t.Events[len(t.Events)-1].DeliveryReason = reason
	}
	if disconnected {
		t.Disconnected = true
	}
	return true, nil
}

// A2AContinueTask is the unified dedupe, policy, one-shot confirmation, atomic CAS commit, and
// post-commit signal boundary for continuing an existing A2A task from either a2a_send or HTTP RPC.
func (s *Engine) A2AContinueTask(ctx context.Context, st a2aStore, cfg assistantwire.A2AConfig, c a2aCaller, taskID, id, text string, opts a2aContinueOpts) (*a2aTask, error) {
	if opts.ExpectedTarget != nil && !relaypriority.ValidA2AID(taskID) {
		return nil, errA2AInvalid
	}
	t, err := s.A2AGet(ctx, st, cfg, c, taskID)
	if err != nil {
		return nil, err
	}
	if t.Owner != c.Owner || (opts.ExpectedTarget != nil && t.Target() != *opts.ExpectedTarget) {
		return nil, errA2ANotFound
	}
	if opts.ExpectedContext != "" && opts.ExpectedContext != t.Context {
		return nil, errA2AInvalid
	}
	if t.State == a2aInput && relaypriority.ValidA2AID(id) && relaypriority.ValidA2AText(text) &&
		!slices.ContainsFunc(t.Events, func(e a2aEvent) bool { return e.ID == id }) {
		// An answer that would be sent, not a retry of one already sent (Continue).
		if opts.CheckSendPolicy {
			if err := s.a2aCanSendMessage(ctx, c.Ref, t.Target(), text); err != nil {
				return nil, err
			}
		}
		if opts.Confirm != nil {
			if err := opts.Confirm(t.Target()); err != nil {
				return nil, err
			}
		}
	}
	committed := false
	out, err := s.A2AMutate(ctx, st, cfg, c, taskID, func(cur *a2aTask) (bool, error) {
		if cur.Owner != c.Owner || (opts.ExpectedTarget != nil && cur.Target() != *opts.ExpectedTarget) {
			return false, errA2ANotFound
		}
		if opts.ExpectedContext != "" && opts.ExpectedContext != cur.Context {
			return false, errA2AInvalid
		}
		if opts.CheckSendPolicy {
			if err := s.a2aCanSendMessage(ctx, c.Ref, cur.Target(), text); err != nil {
				return false, err
			}
		}
		changed, err := s.A2AContinueWithPlan(ctx, cur, id, text)
		if err == nil {
			committed = changed
		}
		return changed, err
	})
	if err == nil && committed {
		s.A2ASignal()
	}
	return out, err
}

// Report records a recipient's progress or status report on t, clearing any in-flight or queued
// message receipt as appropriate and enforcing idempotency by event id.
func Report(t *a2aTask, sender a2aRef, id, state, text string) (bool, error) {
	if sender != t.Target() {
		return false, errA2ANotFound
	}
	if !relaypriority.ValidA2AID(id) || !relaypriority.ValidA2AText(text) {
		return false, errA2AInvalid
	}
	kind := "status"
	switch state {
	case "progress":
		kind, state = "progress", ""
	case a2aInput, a2aComplete, a2aFailed:
	default:
		return false, fmt.Errorf("%w: state must be progress, input_required, completed or failed", errA2AInvalid)
	}
	ev := Return(t, a2aEvent{ID: id, Kind: kind, State: state, Text: text})
	if !slices.ContainsFunc(t.Events, func(e a2aEvent) bool { return e.ID == id }) {
		for i := len(t.Events) - 1; i >= 0; i-- {
			e := &t.Events[i]
			if e.Kind != "message" {
				continue
			}
			// A report from the verified recipient can arrive ahead of the send's acknowledgment.
			if e.Delivery == a2aSending || e.Delivery == a2aUncertain {
				e.Delivery = a2aDelivered
				t.DiscardStaleQueueAlert()
			}
			if e.Delivery == a2aQueued && relaypriority.A2ATerminal(state) {
				// A verified recipient may clear undelivered work. Do not
				// fabricate a receipt or leave its input eligible for delivery.
				e.Delivery = a2aDiscarded
			} else if e.Delivery != a2aDelivered {
				return false, fmt.Errorf("%w: request is still queued; report failed or completed to clear it", errA2AInvalid)
			}
			if t.State == a2aSubmitted && kind == "progress" {
				t.Append(a2aEvent{ID: randomHex(16), Kind: "status", State: a2aWorking})
			}
			break
		}
	}
	return AppendOnce(t, ev)
}

func Continue(t *a2aTask, id, text string) (bool, error) {
	if !relaypriority.ValidA2AID(id) || !relaypriority.ValidA2AText(text) {
		return false, errA2AInvalid
	}
	ev := a2aEvent{ID: id, Kind: "message", Text: text, State: a2aSubmitted, Delivery: a2aQueued}
	if slices.ContainsFunc(t.Events, func(e a2aEvent) bool { return e.ID == id }) {
		return AppendOnce(t, ev)
	}
	if t.State != a2aInput {
		if relaypriority.A2ATerminal(t.State) {
			return false, fmt.Errorf("%w: task is %s and not waiting for an answer; start a new task without task_id (optionally reusing context_id) to send a follow-up", errA2AInvalid, t.State)
		}
		return false, fmt.Errorf("%w: task is %s and not waiting for an answer", errA2AInvalid, t.State)
	}
	return AppendOnce(t, ev)
}

func Cancel(t *a2aTask) (bool, error) {
	if t.State == a2aCanceled {
		return false, nil
	}
	if t.State == a2aInput {
		t.Append(a2aEvent{ID: randomHex(16), Kind: "status", State: a2aCanceled})
		return true, nil
	}
	if t.State != a2aSubmitted && t.State != a2aQueued {
		return false, errA2ACancel
	}
	if e := relaypriority.LastRequest(t.Events); e != nil && e.Delivery == a2aQueued {
		e.Delivery = a2aDiscarded
		t.Append(a2aEvent{ID: randomHex(16), Kind: "status", State: a2aCanceled})
		return true, nil
	}
	return false, errA2ACancel
}

// CancelReleased marks a running or waiting A2A task canceled after custody.Release(stop) stopped its target
// session (design section 3.3.4 / G2). Already terminal tasks are left unchanged.
func CancelReleased(t *a2aTask) (bool, error) {
	if t.State == a2aCanceled {
		return false, nil
	}
	if relaypriority.A2ATerminal(t.State) {
		return false, errA2ACancel
	}
	for i := range t.Events {
		if t.Events[i].Delivery == a2aQueued {
			t.Events[i].Delivery = a2aDiscarded
		}
	}
	t.Append(a2aEvent{ID: randomHex(16), Kind: "status", State: a2aCanceled})
	return true, nil
}

// DispatchCollabTurn is reachable only through the manager host. Both kinds
// of recipient use A2A's idle-only delivery and correlated answer observer.
func (s *Engine) DispatchCollabTurn(ctx context.Context, req collabwire.TurnDispatchRequest, live func(context.Context) error) (collabwire.TurnDispatchOutput, error) {
	st, err := s.A2AStore()
	if err != nil {
		return collabwire.TurnDispatchOutput{}, err
	}
	allow := func(ctx context.Context, to a2aRef, persona bool) bool {
		cfg := s.A2AConfig(ctx)
		row, err := s.A2ASession(ctx, cfg, to)
		return err == nil && row.Assistant == persona && (row.Manager == "" || row.Manager == s.managerID()) &&
			!s.isAside(ctx, to.Session) && !s.justMeNow(to.Machine, to.Session) && !s.outwardReader(ctx, to.Machine, to.Session) &&
			!s.A2ATargetHiddenByPrivacy(ctx, a2aRef{}, to) && !s.sessionSpacePolicyBlocked(ctx, to.Machine, to.Session) &&
			s.a2aCanSendMessage(ctx, a2aRef{}, to, req.Prompt) == nil
	}
	start := func(owner, request string, to a2aRef) (string, error) {
		// A recovered row may already have crossed the network. Its old
		// approval cannot be attached to a new worker.
		if old, err := st.A2ARequest(ctx, owner, request); err != nil || old != nil {
			return "", errA2ADuplicate
		}
		t, err := s.A2AStart(ctx, st, s.A2AConfig(ctx), a2aCaller{Owner: owner}, to, request, "", req.Prompt, false, nil)
		if err != nil {
			return "", err
		}
		if t.Owner != owner || t.Request != request || t.Target() != to || t.Source() != (a2aRef{}) {
			return "", errA2ANotFound
		}
		return t.ID, nil
	}
	read := func(ctx context.Context, owner, id string) (a2aTaskView, error) {
		t, err := s.A2AGet(ctx, st, s.A2AConfig(ctx), a2aCaller{Owner: owner}, id)
		if err != nil || t.Owner != owner {
			return a2aTaskView{}, errA2ANotFound
		}
		return t.View(), nil
	}
	discard := func(owner, id string) {
		keep, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, _ = s.A2AMutate(keep, st, s.A2AConfig(keep), a2aCaller{Owner: owner}, id, Cancel)
	}
	return s.a2aWakes.groups.Dispatch(ctx, req, live, s.assistantConversation, allow, start, read, discard)
}
