package federation

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/bus"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/pgdocker"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// Managers (docs/assistant/managers.md): every bus identity of role manager is one, all equal, each a whole
// assistant. The hub keeps the roster (bus_identities, migration 0419: name, its token's hash, where it said it runs,
// when it was last connected), the one-time install codes a new manager trades for its token, and which manager
// answers what belongs to none (the default, at first the assistant the hub starts). This file owns the HTTP layer
// of the roster, the unauthenticated join and the install scripts; the Hub supplies roster/store/lifecycle
// collaborators as narrow function ports in ManagerDeps.

// InstallScriptPath is the path prefix of GET /i/<code>; the route literal itself stays in RegisterManagerInstallRoutes
// so the route guard reads the pattern exactly.
const InstallScriptPath = "/i/"

// ManagerInfo is one manager as GET /api/v1/managers has it. The root aliases the same record for its roster core
// and white-box tests.
type ManagerInfo = managerInfo

type managerInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Online  bool   `json:"online"`
	Default bool   `json:"default,omitempty"`
	// Builtin: the assistant this hub starts beside itself; it cannot be removed (hub.json assistant.external).
	Builtin bool `json:"builtin,omitempty"`
	// Hide (the built-in manager only): the user asked to keep it out of the switcher while it is not used (PATCH
	// {"hide"}). Hidden: that is in effect, and the apps leave it out of the switcher. Not while it is the default, owns
	// a machine or has something in its inbox that needs the user: a machine that falls back to it (its manager
	// removed) shows it again by itself (#9055).
	Hide           bool   `json:"hide,omitempty"`
	Hidden         bool   `json:"hidden,omitempty"`
	Host           string `json:"host,omitempty"`
	MachineUID     string `json:"machine_uid,omitempty"`
	OS             string `json:"os,omitempty"`
	Arch           string `json:"arch,omitempty"`
	Deploy         string `json:"deploy,omitempty"`
	Version        string `json:"version,omitempty"`
	PendingRestart bool   `json:"pending_restart,omitempty"`
	// Switch is the manager's switch object (manager-handover.md §11), redacted: codes and counts only.
	Switch   *assistantwire.RedactedSwitchStatus `json:"switch,omitempty"`
	Since    *time.Time                          `json:"since,omitempty"`     // connected since (online only)
	LastSeen *time.Time                          `json:"last_seen,omitempty"` // last connected (offline: "last synced")
	// Installing: made with POST /api/v1/managers, its code not traded yet; until when the code is good (a time past:
	// it expired, and POST …/code gives a new one). Dropped db.ManagerInstallKept after it expired.
	Installing *time.Time `json:"installing,omitempty"`
	// NeedsUpdate: it is online with a build from before manager.json (no config.own in its hello): the hello no
	// longer carries the manager's defaults, so it runs on its built-in ones until it is updated.
	NeedsUpdate bool `json:"needs_update,omitempty"`
	// InboxNeedsYou: how many open items of its inbox are in "Needs you", as it last said on this connection
	// (inbox.needs_you). Absent: not known (it is away or being installed, a build from before it reported one, or
	// its stored items could not be read).
	InboxNeedsYou        *int  `json:"inbox_needs_you,omitempty"`
	InboxUnreadNeedsYou  *int  `json:"inbox_unread_needs_you,omitempty"`
	InboxHasOpenHandoffs *bool `json:"inbox_has_open_handoffs,omitempty"`
	// Main and MainMachineID identify the main conversation and its routing machine from the manager's latest
	// manager.snapshot, which the hub keeps across reconnects by that manager until its next snapshot.
	// These are cold-start hints. GET /api/v1/assistant is authoritative.
	Main          string `json:"main,omitempty"`
	MainMachineID string `json:"main_machine_id,omitempty"`
	// CountsView: it is online and its manager.hello named the counts view (assistantwire.CapabilityCountsView), so
	// the apps draw its counts from the view it tells (counts_view.go). Absent while it is offline: an app keeps the
	// view it has (D13 of docs/plans/plan-derived-counts.md).
	CountsView bool `json:"counts_view,omitempty"`
	// IntegrationsProjectionV1 is the connected assistant's read-only settings projection.
	IntegrationsProjectionV1 bool `json:"integrations_projection_v1,omitempty"`
	CapabilitiesCatalogV1    bool `json:"capabilities_catalog_v1,omitempty"`
	FeedTail                 bool `json:"feed_tail,omitempty"`
	// Report false explicitly so reconnects can withdraw a feature and clients can distinguish older hubs.
	AssistantNewSegment     bool `json:"assistant_new_segment"`
	AssistantSegments       bool `json:"assistant_segments"`
	AssistantDirectionClear bool `json:"assistant_direction_clear"`
	AssistantTimelineV1     bool `json:"assistant_timeline_v1"`
	// UIPlacementsV1 is this manager's private placement read/write support on its current connection.
	UIPlacementsV1 bool `json:"ui_placements_v1,omitempty"`
	// TasksContractsV1 is this manager's active Core Task contract.
	TasksContractsV1 bool `json:"tasks_contracts_v1,omitempty"`
	// TasksWriteRoutesV1 is this manager's active Core Task command surface.
	TasksWriteRoutesV1   bool `json:"tasks_write_routes_v1,omitempty"`
	TasksInboxV1         bool `json:"tasks_inbox_v1,omitempty"`
	TasksDecisionLaterV1 bool `json:"tasks_decision_later_v1,omitempty"`
	// TasksSearchV1: this manager's Task list takes `q` (assistantwire.CapabilityTaskSearch).
	TasksSearchV1 bool `json:"tasks_search_v1,omitempty"`
	// TasksSummaryV2: this manager's TaskSummary carries the quiet and priority scalars (assistantwire.CapabilityTaskSummaryV2).
	TasksSummaryV2 bool `json:"tasks_summary_v2,omitempty"`
	// TasksConversationFilter: this manager scopes Task lists and counts by related_conversation_id.
	TasksConversationFilter bool `json:"tasks_conversation_filter_v1,omitempty"`
	// TasksRoundsV1: this manager serves GET /api/v1/tasks/{id}/rounds (assistantwire.CapabilityTaskRounds).
	TasksRoundsV1 bool `json:"tasks_rounds_v1,omitempty"`
	// TasksWriteAckV2: this manager's TaskWritten receipt carries the v2 scalars due_at/priority/project/cancelled_at
	// (assistantwire.CapabilityTaskWriteAckV2), so a mixed-version fleet can be negotiated per manager (#34745, W2-S2).
	TasksWriteAckV2 bool `json:"tasks_write_ack_v2,omitempty"`
	// ExtensionInfoAccessScoped signals support for per-Assistant extension trust on the live connection.
	ExtensionInfoAccessScoped bool `json:"extension_info_access_scoped,omitempty"`
	// ModuleFeatures lists the connected assistant's "modules" marker and active "module.<id>" flags.
	ModuleFeatures []string `json:"module_features,omitempty"`
	// SessionsContentSearch: online and named devicewire.ContentSearchCapability, so this manager's
	// GET /api/v1/sessions/content-search fans sessions.search out to its own computers (#757 step 2 PR D).
	SessionsContentSearch bool `json:"sessions_content_search,omitempty"`
}

// ApplyManagerCapabilities projects an online manager's own reported bus capabilities onto its roster entry.
// Offline or installing managers skip this step so omitted capability fields stay absent on the wire.
func ApplyManagerCapabilities(m *ManagerInfo, caps []string) {
	m.NeedsUpdate = !slices.Contains(caps, assistantwire.CapabilityConfigOwn)
	m.CountsView = slices.Contains(caps, assistantwire.CapabilityCountsView)
	m.IntegrationsProjectionV1 = slices.Contains(caps, assistantwire.CapabilityIntegrationsProjection)
	m.CapabilitiesCatalogV1 = slices.Contains(caps, assistantwire.CapabilityCatalogV1)
	m.FeedTail = slices.Contains(caps, assistantwire.CapabilityFeedTail)
	m.ExtensionInfoAccessScoped = slices.Contains(caps, assistantwire.CapabilityExtensionInfoAccessScoped)
	m.AssistantNewSegment = slices.Contains(caps, assistantwire.CapabilityAssistantNewSegment)
	m.AssistantSegments = slices.Contains(caps, assistantwire.CapabilityAssistantSegments)
	m.AssistantDirectionClear = slices.Contains(caps, assistantwire.CapabilityAssistantDirectionClear)
	m.AssistantTimelineV1 = slices.Contains(caps, assistantwire.CapabilityAssistantTimelineV1)
	m.UIPlacementsV1 = slices.Contains(caps, assistantwire.CapabilityUIPlacementsV1)
	m.SessionsContentSearch = slices.Contains(caps, devicewire.ContentSearchCapability)
}

// ManagerBotConflict identifies the managers sharing a bot, without exposing the bot's account ID to clients.
type ManagerBotConflict = managerBotConflict

type managerBotConflict struct {
	Platform string   `json:"platform"`
	Managers []string `json:"managers"`
}

// ManagerScript is what the install script is made of; the root aliases it for its script tests.
type ManagerScript = managerScript

type managerScript struct {
	ID, Name, Hub, Code, Fingerprint string
	DL                               string // where the publisher's binaries are (the build's update URL); "" none
	// Version and Sums are the published release the hub last read (latest.json: its version, and each download's
	// sha256 by archive name): the script checks the download against these, which came from the hub (over its
	// pinned TLS port when the command used it), not against a SHA256SUMS from the same place as the download.
	Version string
	Sums    map[string]string
	// HubVersion is this hub's own, to say so when the published release is another.
	HubVersion string
	// Edition is the hub's edition (the zero value: the full build). The script downloads that edition's personad:
	// the core's is served as core-<archive>, checked against core-SHA256SUMS when the hub had no sums.
	Edition nodeproto.Edition
}

// ManagerDeps binds the manager roster, join and install routes to the Hub's store, lifecycle and permission
// state. Every collaborator is a narrow function port the root supplies; the alias keeps the concrete deps
// unexported, matching the other Hub route packages' ratchet shape.
type ManagerDeps = managerDeps

type managerDeps struct {
	// Roster and settings.
	List              func(ctx context.Context) ([]ManagerInfo, error)
	DefaultOwner      func(ctx context.Context) string
	BotConflicts      func(roster []ManagerInfo) []ManagerBotConflict
	HasStore          func() bool
	NewManagerID      func(ctx context.Context) (string, error)
	NewInstallCode    func(ctx context.Context, id, name string) (string, time.Time, error)
	ManagerByID       func(ctx context.Context, id string) (ManagerInfo, error)
	RenameIdentity    func(ctx context.Context, id, name string) error
	MarkBuiltinCustom func(ctx context.Context) error
	SetDefault        func(ctx context.Context, id string) error
	SetBuiltinHidden  func(ctx context.Context, hidden bool) error
	OwnsMachine       func(id string) bool

	// Side effects and projections.
	Commands func(r *http.Request, id, code string) map[string]string
	// RestartManager owns the manager restart bus call and its supervised-child handling (admin_machines.go).
	RestartManager           func(w http.ResponseWriter, r *http.Request)
	MoveMachine              func(ctx context.Context, machineID, id string) (string, error)
	MoveSource               func(ctx context.Context, source, from, id string) (string, error)
	DevicesOwner             func() string
	UIPlacementsOwner        func() string
	RemovingManager          func(fn func() error) error
	HoldLinkSwitch           func(ctx context.Context, id string) (func(), error)
	KeepsAnyKnown            func(ctx context.Context, id string) (keeps, known bool)
	ReleaseDedicatedMachines func(ctx context.Context, id string) error
	RevokeToken              func(ctx context.Context, id string) error
	ReleaseMachines          func(ctx context.Context, id string)
	ForgetManagerState       func(id string)
	PushNodeFeatures         func(id string)
	ManagerUpdated           func(id string)
	ManagersChanged          func()
	WriteAddMachineErr       func(w http.ResponseWriter, err error)
	Logf                     func(format string, args ...any)

	// Sentinels the handlers map to HTTP codes.
	ErrInstallCode          error
	ErrNoManager            error
	ErrNotMovable           error
	ErrUnknownManager       error
	ErrOwnersUnknown        error
	ErrKeeperAway           error
	ErrLinkSwitchInProgress error
	ErrKeepsMachines        error
	ErrMoveOffline          error
	ErrSourceInDoubt        error

	// Request source, plaintext policy and failure rate limiting shared by the join and the install script.
	SourceKey            func(r *http.Request) string
	IsPublicSource       func(r *http.Request) bool
	AllowPublicPlaintext func() bool
	ProxyHTTPS           func(r *http.Request) bool
	RateRetry            func(key string, now time.Time) time.Duration
	RateFail             func(key string, now time.Time)
	SecurityError        func(w http.ResponseWriter, r *http.Request, status int, code string, failures int)
	VoidPlaintextCode    func(ctx context.Context, key, code string)

	// Join-specific lifecycle and redemption.
	DRQuarantined      func() bool
	DRErrorCode        func() string
	QuiesceBegin       func() bool
	QuiesceEnd         func()
	BuiltinJoinRefused func(r *http.Request, code string, builtin bool) (status int, errCode string, err error)
	RedeemCode         func(ctx context.Context, code string) (id, name, token string, err error)
	HubID              func() string
	TLSPins            func() (port int, fp, fpNext string)

	// Install-script lookup and build/release data.
	CodeValid         func(code string) bool
	LookupInstallCode func(ctx context.Context, codeHash string) (*db.ManagerInstallCode, error)
	ManagerImage      func() string
	Release           func(ctx context.Context) (version string, sums map[string]string)
	Build             func() (edition nodeproto.Edition, version string)
	UpdateURL         func() string
	Address           func(r *http.Request) (base, fp string)
}

type managerNameRequest struct {
	Name string `json:"name"`
}

type managerDefaultRequest struct {
	Name    *string `json:"name"`
	Default *bool   `json:"default"`
	Hide    *bool   `json:"hide"`
}

type managerMachineRequest struct {
	MachineID string `json:"machine_id"`
}

type managerSourceRequest struct {
	Source string `json:"source"`
	From   string `json:"from"`
}

type managerJoinRequest struct {
	Code string `json:"code"`
	// Builtin: the joiner binds the built-in manager's own service (persona-manager join --builtin). A code
	// is traded only by the join of its kind: the built-in manager's by that one, every other by the others.
	Builtin bool `json:"builtin,omitempty"`
}

type managerListResponse struct {
	Managers     []ManagerInfo        `json:"managers"`
	Default      string               `json:"default"`
	BotConflicts []ManagerBotConflict `json:"bot_conflicts,omitempty"`
}

type managerCreatedResponse struct {
	Manager   ManagerInfo       `json:"manager"`
	Code      string            `json:"code"`
	ExpiresAt time.Time         `json:"expires_at"`
	Commands  map[string]string `json:"commands"`
}

type managerCodeResponse struct {
	Code      string            `json:"code"`
	ExpiresAt time.Time         `json:"expires_at"`
	Commands  map[string]string `json:"commands"`
}

type managerResponse struct {
	Manager ManagerInfo `json:"manager"`
}

type machineMovedResponse struct {
	MachineID string `json:"machine_id"`
	Manager   string `json:"manager"`
	From      string `json:"from"`
}

type sourceMovedResponse struct {
	Source  string `json:"source"`
	Manager string `json:"manager"`
	From    string `json:"from"`
}

type managerDeletedResponse struct {
	OK bool `json:"ok"`
}

type managerJoinResponse struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Token  string `json:"token"`
	HubID  string `json:"hub_id"`
	FP     string `json:"fp,omitempty"`
	FPNext string `json:"fp_next,omitempty"`
}

// managerName checks and trims a manager's display name.
func managerName(s string) (string, error) {
	return textfmt.ValidateName(s)
}

// RegisterManagerRoutes mounts the roster's authenticated endpoints on the protected api mux, at the same point
// as the root's former h.managerRoutes call. Reading is open to every signed-in device; changing it needs a full
// device (the mux's allowed() chain).
func RegisterManagerRoutes(api *http.ServeMux, d ManagerDeps) {
	api.HandleFunc("POST /api/v1/managers/{id}/restart", d.RestartManager)
	api.HandleFunc("GET /api/v1/managers", func(w http.ResponseWriter, r *http.Request) {
		list, err := d.List(r.Context())
		if err != nil {
			if writeClientClosedRequest(w, r) {
				return
			}
			writeErr(w, http.StatusServiceUnavailable, err)
			return
		}
		resp := managerListResponse{Managers: list, Default: d.DefaultOwner(r.Context())}
		if conflicts := d.BotConflicts(list); len(conflicts) > 0 {
			resp.BotConflicts = conflicts
		}
		writeJSON(w, resp)
	})
	// New manager: a name → its id and a one-time install code (ten minutes). It shows in the roster as installing
	// until the code is traded (POST /api/v1/bus/join).
	api.HandleFunc("POST /api/v1/managers", func(w http.ResponseWriter, r *http.Request) {
		var req managerNameRequest
		if err := decodeJSONBody(w, r, &req, 4<<10); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		name, err := managerName(req.Name)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if !d.HasStore() {
			writeErr(w, http.StatusServiceUnavailable, errors.New("no database"))
			return
		}
		id, err := d.NewManagerID(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		code, until, err := d.NewInstallCode(r.Context(), id, name)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		d.Logf("managers: [%s] made, waiting for its install", id)
		d.ManagersChanged()
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, managerCreatedResponse{Manager: ManagerInfo{ID: id, Name: name, Installing: &until}, Code: code, ExpiresAt: until,
			Commands: d.Commands(r, id, code)})
	})
	// A new install code for a manager there is: to install it again somewhere else (the old token stops working
	// once the code is traded), or a fresh one for a pending install whose code ran out.
	api.HandleFunc("POST /api/v1/managers/{id}/code", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		info, ok := d.findManager(w, r, id)
		if !ok {
			return
		}
		if info.Builtin {
			writeErrCode(w, http.StatusConflict, "builtin_manager", errors.New("the hub runs this manager itself"))
			return
		}
		code, until, err := d.NewInstallCode(r.Context(), id, info.Name)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, managerCodeResponse{Code: code, ExpiresAt: until, Commands: d.Commands(r, id, code)})
	})
	// {"name"?, "default"?: true, "hide"?}: rename it, make it the default, keep the built-in one out of the switcher
	// while it is not used (#9055).
	api.HandleFunc("PATCH /api/v1/managers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req managerDefaultRequest
		if err := decodeJSONBody(w, r, &req, 4<<10); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		info, ok := d.findManager(w, r, id)
		if !ok {
			return
		}
		if info.Installing != nil {
			writeErrCode(w, http.StatusConflict, "installing", errors.New("this manager is not installed yet"))
			return
		}
		if req.Hide != nil {
			if !info.Builtin {
				writeErr(w, http.StatusBadRequest, errors.New("only the built-in assistant can be hidden"))
				return
			}
			// Hidden only while it is not used: not the default (nor made it now), owning no machine.
			if *req.Hide && (info.Default || req.Default != nil && *req.Default || d.OwnsMachine(id)) {
				writeErrCode(w, http.StatusConflict, "builtin_in_use", errors.New("the built-in assistant is the default or has a computer"))
				return
			}
		}
		if req.Name != nil {
			name, err := managerName(*req.Name)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			if err := d.RenameIdentity(r.Context(), id, name); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			// Record that the built-in assistant's name was an explicit owner choice, so the roster projection
			// never re-localizes it — even if the owner chose the same literal as the seeded default.
			if info.Builtin {
				if err := d.MarkBuiltinCustom(r.Context()); err != nil {
					writeErr(w, http.StatusInternalServerError, err)
					return
				}
			}
		}
		previous := "" // the default before this request: its prompts stop naming the sign-in identity
		if req.Default != nil {
			if !*req.Default {
				writeErr(w, http.StatusBadRequest, errors.New("make another manager the default instead"))
				return
			}
			if previous = d.DefaultOwner(r.Context()); previous == id {
				previous = ""
			}
			if err := d.SetDefault(r.Context(), id); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
		}
		if req.Hide != nil {
			if err := d.SetBuiltinHidden(r.Context(), *req.Hide); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
		}
		d.ManagersChanged()
		if req.Default != nil {
			go d.PushNodeFeatures("")
		}
		if req.Name != nil || req.Default != nil {
			d.ManagerUpdated(id) // its prompts name the assistant (Hello.AssistantName)
		}
		if previous != "" {
			d.ManagerUpdated(previous)
		}
		info, _ = d.ManagerByID(r.Context(), id)
		writeJSON(w, managerResponse{Manager: info})
	})
	// Move one of hub.json's machines to this manager ({"machine_id"}): the old one lets it go, this one connects it.
	api.HandleFunc("POST /api/v1/managers/{id}/machines", func(w http.ResponseWriter, r *http.Request) {
		var req managerMachineRequest
		if err := decodeJSONBody(w, r, &req, 4<<10); err != nil || req.MachineID == "" {
			writeBodyErr(w, err, errors.New("machine_id is required"))
			return
		}
		id := r.PathValue("id")
		if _, ok := d.installedManager(w, r, id); !ok {
			return
		}
		from, err := d.MoveMachine(r.Context(), req.MachineID, id)
		switch {
		case errors.Is(err, d.ErrNotMovable):
			writeErrCode(w, http.StatusBadRequest, "not_movable", err)
		case errors.Is(err, d.ErrUnknownManager): // removed meanwhile
			writeErrCode(w, http.StatusNotFound, "no_manager", err)
		case errors.Is(err, d.ErrOwnersUnknown):
			writeErrCode(w, http.StatusServiceUnavailable, "owners_unknown", err)
		case errors.Is(err, d.ErrKeeperAway): // the manager that keeps it, or the one it goes to, is away (machines_kept.go)
			writeErrCode(w, http.StatusServiceUnavailable, "assistant_offline", err)
		case errors.Is(err, d.ErrLinkSwitchInProgress): // 409 link_switch_in_progress (link_switch.go)
			d.WriteAddMachineErr(w, err)
		case err != nil:
			writeErr(w, http.StatusInternalServerError, err)
		default:
			writeJSON(w, machineMovedResponse{MachineID: req.MachineID, Manager: id, From: from})
		}
	})
	// Move a source ({"source": "mail:<account>", "from"?: its manager, the default when not said}) to this manager.
	api.HandleFunc("POST /api/v1/managers/{id}/sources", func(w http.ResponseWriter, r *http.Request) {
		var req managerSourceRequest
		if err := decodeJSONBody(w, r, &req, 4<<10); err != nil || req.Source == "" {
			writeBodyErr(w, err, errors.New("source is required"))
			return
		}
		id := r.PathValue("id")
		if _, ok := d.installedManager(w, r, id); !ok {
			return
		}
		from := cmp.Or(req.From, d.DefaultOwner(r.Context()))
		if _, ok := d.installedManager(w, r, from); !ok {
			return
		}
		if from == id {
			writeJSON(w, sourceMovedResponse{Source: req.Source, Manager: id, From: from})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		src, err := d.MoveSource(ctx, req.Source, from, id)
		var coded *rpc.Error
		switch {
		case errors.Is(err, d.ErrMoveOffline):
			writeErrCode(w, http.StatusServiceUnavailable, assistantwire.CodeAssistantOffline, err)
		case errors.Is(err, d.ErrUnknownManager): // removed meanwhile
			writeErrCode(w, http.StatusNotFound, "no_manager", err)
		case errors.Is(err, d.ErrSourceInDoubt): // the new one may have it: moving it again finds out
			writeErrCode(w, http.StatusBadGateway, "source_in_doubt", err)
		case src == "" && errors.As(err, &coded) && coded.Code == extwire.CodeNoSource:
			writeErrCode(w, http.StatusNotFound, coded.Code, err)
		case src == "" && errors.As(err, &coded) && (coded.Code == extwire.CodeSourceExists || coded.Code == extwire.CodeSourceKind):
			writeErrCode(w, http.StatusConflict, coded.Code, err)
		case src != "" && err != nil: // the new one has it; the old one may still too
			writeErrCode(w, http.StatusBadGateway, "source_not_released", err)
		case err != nil:
			writeErr(w, http.StatusBadGateway, err)
		default:
			writeJSON(w, sourceMovedResponse{Source: src, Manager: id, From: from})
		}
	})
	// Revoke a manager's token and connection, or call off a pending install.
	api.HandleFunc("DELETE /api/v1/managers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		info, ok := d.findManager(w, r, id)
		if !ok {
			return
		}
		switch {
		case info.Builtin:
			writeErrCode(w, http.StatusConflict, "builtin_manager", errors.New("the hub runs this manager itself"))
			return
		case info.Default:
			writeErrCode(w, http.StatusConflict, "default_manager", errors.New("make another manager the default first"))
			return
		case id == d.DevicesOwner():
			writeErrCode(w, http.StatusConflict, "devices_owner", i18n.Err("hub-admin_machines.devices_owner"))
			return
		case id == d.UIPlacementsOwner():
			writeErrCode(w, http.StatusConflict, "ui_placements_owner", i18n.Err("hub-admin_machines.ui_placements_owner"))
			return
		}
		// Installed or not, its codes and then its identity go in one transaction (DeleteBusIdentity): a join that
		// commits while this runs leaves no manager behind, and one connected meanwhile is hung up. A manager never
		// installed has no identity (false): calling it off is still a 200. Once the moves to or from it under way
		// are done; the ones after find it gone (ownership_moves.go).
		drop := r.URL.Query().Get("drop_machines") == "1"
		err := d.RemovingManager(func() error {
			// Not while one of its computers switches, and none begins until it is removed (link_switch.go).
			release, err := d.HoldLinkSwitch(r.Context(), id)
			if err != nil {
				return err
			}
			defer release()
			// What it keeps in its own list is in its manager.json only (machines_kept.go): moved away first, or
			// dropped on purpose. Checked with the moves held off, from a record that was read.
			if keeps, known := d.KeepsAnyKnown(r.Context(), id); !drop && (keeps || !known) {
				if !known {
					return d.ErrOwnersUnknown
				}
				return d.ErrKeepsMachines
			}
			if err := d.ReleaseDedicatedMachines(r.Context(), id); err != nil {
				return err
			}
			if err := d.RevokeToken(r.Context(), id); err != nil {
				return err
			}
			d.ReleaseMachines(r.Context(), id) // its machines go back to the carrier, their sessions with them (ownership_moves.go)
			d.ForgetManagerState(id)           // what it reported, its cards too (manager_state.go)
			return nil
		})
		switch {
		case errors.Is(err, d.ErrLinkSwitchInProgress): // 409 link_switch_in_progress
			d.WriteAddMachineErr(w, err)
			return
		case errors.Is(err, d.ErrKeepsMachines):
			writeErrCode(w, http.StatusConflict, "keeps_machines", i18n.Err("hub-admin_machines.keeps_machines"))
			return
		case errors.Is(err, d.ErrOwnersUnknown):
			writeErrCode(w, http.StatusServiceUnavailable, "owners_unknown", err)
			return
		case err != nil:
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		d.Logf("managers: [%s] removed", id)
		d.ManagersChanged()
		writeJSON(w, managerDeletedResponse{OK: true})
	})
}

// findManager is ManagerByID for a handler: false once it answered (404, 503).
func (d ManagerDeps) findManager(w http.ResponseWriter, r *http.Request, id string) (ManagerInfo, bool) {
	m, err := d.ManagerByID(r.Context(), id)
	switch {
	case errors.Is(err, d.ErrNoManager):
		writeErrCode(w, http.StatusNotFound, "no_manager", fmt.Errorf("no manager %q", clip(id, 64)))
		return m, false
	case err != nil:
		writeErr(w, http.StatusServiceUnavailable, err)
		return m, false
	}
	return m, true
}

// installedManager is findManager for a manager that is installed (not waiting for its install code).
func (d ManagerDeps) installedManager(w http.ResponseWriter, r *http.Request, id string) (ManagerInfo, bool) {
	m, ok := d.findManager(w, r, id)
	if ok && m.Installing != nil {
		writeErrCode(w, http.StatusConflict, "installing", errors.New("this manager is not installed yet"))
		return m, false
	}
	return m, ok
}

// RegisterManagerJoinRoute mounts the one route a new manager reaches without a credential: it trades its install
// code for its bus token (`personad manager join`). Outside the apps' auth, like the bus itself; failures count
// towards the source's limit, as a bad token does.
func RegisterManagerJoinRoute(mux *http.ServeMux, d ManagerDeps) {
	mux.HandleFunc("POST "+bus.JoinPath, func(w http.ResponseWriter, r *http.Request) {
		if d.IsPublicSource(r) && r.TLS == nil && !d.AllowPublicPlaintext() && !d.ProxyHTTPS(r) {
			// The token would cross the internet in the clear, and the code it would be traded for just did: refused,
			// and the code voided.
			var req managerJoinRequest
			if b, err := io.ReadAll(io.LimitReader(r.Body, 1<<10)); err == nil {
				_ = json.Unmarshal(b, &req)
			}
			refusePlaintext(w, r, strings.TrimSpace(req.Code), d)
			return
		}
		key := d.SourceKey(r)
		if retry := d.RateRetry(key, time.Now()); retry > 0 {
			retryAfter(w, retry)
			d.SecurityError(w, r, http.StatusTooManyRequests, "rate_limited", 0)
			return
		}
		// Trading a code issues a bus token in the hub's database, before the
		// code is spent: refused while in DR quarantine safe mode or paused for a snapshot.
		if d.DRQuarantined() {
			writeErrCode(w, http.StatusServiceUnavailable, d.DRErrorCode(), errors.New("hub is in disaster-recovery quarantine safe mode"))
			return
		}
		if !d.QuiesceBegin() {
			writeErr(w, http.StatusServiceUnavailable, i18n.Err("hub-selfupdate.err_quiesced"))
			return
		}
		defer d.QuiesceEnd()
		var req managerJoinRequest
		if err := decodeJSONBody(w, r, &req, 1<<10); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		// The built-in manager's code (`persona-hub manager-code`) binds a service on this hub's machine: traded only
		// from a loopback or private address, and only while the hub no longer starts the built-in manager itself (its
		// child would go on next to the service). Refused before the code is spent.
		if status, code, err := d.BuiltinJoinRefused(r, strings.TrimSpace(req.Code), req.Builtin); status != 0 {
			if code == "" { // the store did not answer: said in the log, not to a caller without a credential
				d.Logf("managers: could not look an install code up: %v", err)
				writeErr(w, status, errJoinUnavailable)
			} else {
				writeErrCode(w, status, code, err)
			}
			return
		}
		id, name, tok, err := d.RedeemCode(r.Context(), strings.TrimSpace(req.Code))
		if errors.Is(err, d.ErrInstallCode) {
			d.RateFail(key, time.Now())
			writeErrCode(w, http.StatusUnauthorized, "bad_install_code", err)
			return
		}
		if err != nil { // the store's error (it may name the database, its user, its address): the log's, not the caller's
			d.Logf("managers: could not trade an install code: %v", err)
			writeErr(w, http.StatusServiceUnavailable, errJoinUnavailable)
			return
		}
		reply := managerJoinResponse{ID: id, Name: name, Token: tok, HubID: d.HubID()}
		if _, fp, fpNext := d.TLSPins(); fp != "" {
			reply.FP = fp
			if fpNext != "" {
				reply.FPNext = fpNext
			}
		}
		writeJSON(w, reply)
	})
}

// errJoinUnavailable is the safe 503 body for a code lookup/trade store failure; the store error itself is logged.
var errJoinUnavailable = errors.New("the hub cannot trade install codes right now: try again")

// refusePlaintext answers a request from the internet over plaintext that carries install code code (the join,
// /i/<code>): 403 tls_required, and the code voided (voidPlaintextCode). A source past its limit gets 429
// rate_limited first, as over TLS, and the store is not asked.
func refusePlaintext(w http.ResponseWriter, r *http.Request, code string, d ManagerDeps) {
	key := d.SourceKey(r)
	if retry := d.RateRetry(key, time.Now()); retry > 0 {
		retryAfter(w, retry)
		d.SecurityError(w, r, http.StatusTooManyRequests, "rate_limited", 0)
		return
	}
	d.VoidPlaintextCode(r.Context(), key, code)
	d.SecurityError(w, r, http.StatusForbidden, "tls_required", 0)
}

// retryAfter sets the Retry-After header the root limiter uses, with the same ceiling.
func retryAfter(w http.ResponseWriter, retry time.Duration) {
	seconds := max(1, int((retry+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", fmt.Sprintf("%d", seconds))
}

// writeClientClosedRequest is the root's 499 helper for the roster list's canceled read.
func writeClientClosedRequest(w http.ResponseWriter, r *http.Request) bool {
	// A 499 requires cancellation of the original request, even if a downstream operation was canceled.
	if r != nil && errors.Is(r.Context().Err(), context.Canceled) {
		w.WriteHeader(499)
		return true
	}
	return false
}

// RegisterManagerInstallRoutes mounts GET /i/<code> beside the join, outside the apps' auth.
func RegisterManagerInstallRoutes(mux *http.ServeMux, d ManagerDeps) {
	mux.HandleFunc("GET /i/{code}", func(w http.ResponseWriter, r *http.Request) { d.serveInstallScript(w, r, false) })
	// The same for a container: the manager and its own Postgres (managerDockerScript), when the hub knows its image.
	mux.HandleFunc("GET /i/{code}/docker", func(w http.ResponseWriter, r *http.Request) { d.serveInstallScript(w, r, true) })
}

// serveInstallScript answers GET /i/<code> (docker: …/docker) with its script.
func (d ManagerDeps) serveInstallScript(w http.ResponseWriter, r *http.Request, docker bool) {
	if d.IsPublicSource(r) && r.TLS == nil && !d.AllowPublicPlaintext() && !d.ProxyHTTPS(r) {
		// The code (and the script with it) would cross the internet in the clear: refused, and the code, which just
		// did, voided.
		refusePlaintext(w, r, r.PathValue("code"), d)
		return
	}
	key := d.SourceKey(r)
	if retry := d.RateRetry(key, time.Now()); retry > 0 {
		retryAfter(w, retry)
		d.SecurityError(w, r, http.StatusTooManyRequests, "rate_limited", 0)
		return
	}
	code := r.PathValue("code")
	if !d.HasStore() {
		http.Error(w, "no database", http.StatusServiceUnavailable)
		return
	}
	if !d.CodeValid(code) {
		d.RateFail(key, time.Now())
		http.Error(w, "echo 'persona: this install code is unknown, expired or used already' >&2; exit 1", http.StatusNotFound)
		return
	}
	c, err := d.LookupInstallCode(r.Context(), hashToken(code))
	if err != nil {
		http.Error(w, "the hub's database did not answer", http.StatusServiceUnavailable)
		return
	}
	if c == nil {
		d.RateFail(key, time.Now())
		http.Error(w, "echo 'persona: this install code is unknown, expired or used already: get a new one in the app' >&2; exit 1", http.StatusNotFound)
		return
	}
	base, fp := d.Address(r)
	var script string
	if docker {
		image := d.ManagerImage()
		if image == "" {
			http.Error(w, "echo 'persona: this hub does not know which image a manager container runs' >&2; exit 1", http.StatusNotFound)
			return
		}
		script = managerDockerScript(c.ManagerID, image, base, code, fp)
	} else {
		version, sums := d.Release(r.Context())
		edition, hubVersion := d.Build()
		script = managerInstallScript(managerScript{Edition: edition, ID: c.ManagerID, Name: c.Name, Hub: base, Code: code,
			Fingerprint: fp, DL: d.UpdateURL(), Version: version, Sums: sums,
			HubVersion: hubVersion})
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(script))
}

// curlPin is a pin (base64url of the key's sha256, no padding) as curl's --pinnedpubkey wants it (standard base64).
func curlPin(fp string) string {
	b, err := base64.RawURLEncoding.DecodeString(fp)
	if err != nil {
		return fp
	}
	return base64.StdEncoding.EncodeToString(b)
}

// CurlPin is the root forwarder for the curl --pinnedpubkey conversion.
func CurlPin(fp string) string { return curlPin(fp) }

// ShellWord quotes s for sh unless it is plain; the root forwards it for its proxy test.
func ShellWord(s string) string { return shellWord(s) }

// shellWord quotes s for sh unless it is plain.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-:@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// versionLabel is " <version>" for the script's comment, "" without one.
func versionLabel(v string) string {
	if v == "" || !shellSafeName(v) {
		return ""
	}
	return " " + v
}

// shellSafeName: s can go between single quotes and in a comment as it is (an archive name, a version).
func shellSafeName(s string) bool {
	return s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._+-") == ""
}

// shellSafeHex: s is a sha256 in lower-case hex.
func shellSafeHex(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}

// databaseEnvName is the variable a manager's container gets its database URL in (manager.databaseEnv).
const databaseEnvName = "PERSONA_MANAGER_DATABASE_URL"

// managerDockerScript is the POSIX sh script GET /i/<code>/docker answers (docs/assistant/managers.md, "Containers"): manager id
// in a container beside a Postgres container of its own, on a network of their own. Names: network persona-mgr-<id>,
// containers persona-mgr-<id> and persona-mgr-<id>-pg, volumes persona-mgr-<id>-home and persona-mgr-<id>-data.
//
// The database password is made up by the shell that runs it (the hub never knows it) and goes through the
// environment only (-e NAME with no value): never on a command line, where `ps` and the containers' Cmd would show it.
// It can run again: what is there is kept, and an existing database's password is read back (from its container, or
// from the manager's manager.json in its volume) instead of made up anew, which Postgres would not take.
func managerDockerScript(id, image, base, code, fp string) string {
	q := shellWord
	fpArgs := ""
	if fp != "" {
		fpArgs = " --fingerprint " + fp
	}
	return `#!/bin/sh
# Persona: run the manager ` + id + ` in Docker, beside a Postgres of its own (docs/assistant/managers.md, "Containers").
set -eu
N=` + q("persona-mgr-"+id) + `
ID=` + q(id) + `
IMAGE=` + q(image) + `
HUB=` + q(base) + `
CODE=` + q(code) + `
fail() { echo "persona manager: $*" >&2; exit 1; }
command -v docker >/dev/null 2>&1 || fail "needs docker"
docker info >/dev/null 2>&1 || fail "docker is not running, or this user may not use it"
docker network inspect "$N" >/dev/null 2>&1 || docker network create "$N" >/dev/null
pw=
if docker inspect "$N-pg" >/dev/null 2>&1; then
	pw=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$N-pg" | sed -n 's/^POSTGRES_PASSWORD=//p')
elif docker volume inspect "$N-data" >/dev/null 2>&1; then
	# Its database is there from before: the password is the one in its manager.json, when that volume is there too.
	pw=$(docker run --rm -v "$N-home:/home/persona/.persona" --entrypoint sh "$IMAGE" -c \
		"sed -n 's|.*postgres://` + pgdocker.User + `:\([0-9a-f]*\)@.*|\1|p' /home/persona/.persona/managers/$ID/manager.json" 2>/dev/null || true)
	[ -n "$pw" ] || fail "the volume $N-data holds a database whose password is gone: remove it (docker volume rm $N-data, its data with it) and run this again"
fi
[ -n "$pw" ] || pw=$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')
if ! docker inspect "$N-pg" >/dev/null 2>&1; then
	POSTGRES_PASSWORD=$pw docker run -d --name "$N-pg" --network "$N" --restart unless-stopped \
		-v "$N-data:/var/lib/postgresql" -e POSTGRES_USER=` + pgdocker.User + ` -e POSTGRES_DB=` + pgdocker.Database + ` -e POSTGRES_PASSWORD ` + pgdocker.Image + ` ` + strings.Join(pgdocker.ServerArgs, " ") + ` >/dev/null
fi
docker start "$N-pg" >/dev/null
if docker inspect "$N" >/dev/null 2>&1; then
	# One that never joined (no manager.json in its volume: the hub refused its code, and it waits for one) is made
	# again with this script's code; one that joined is started as it is, and so is one docker could not look into.
	joined=$(docker run --rm -v "$N-home:/home/persona/.persona" --entrypoint sh "$IMAGE" -c \
		"if [ -f /home/persona/.persona/managers/$ID/manager.json ]; then echo yes; else echo no; fi" 2>/dev/null || true)
	if [ "$joined" != no ]; then
		docker start "$N" >/dev/null
		echo "persona manager: $N was there already: started it"
		exit 0
	fi
	docker rm -f "$N" >/dev/null
	echo "persona manager: $N never joined the hub: making it again with this install code"
fi
` + databaseEnvName + `="postgres://` + pgdocker.User + `:$pw@$N-pg:5432/` + pgdocker.Database + `?sslmode=disable" docker run -d --name "$N" --network "$N" \
	--restart unless-stopped -v "$N-home:/home/persona/.persona" -e ` + databaseEnvName + ` "$IMAGE" \
	manager run --dir "/home/persona/.persona/managers/$ID" --join "$HUB" "$CODE"` + fpArgs + ` >/dev/null
echo "persona manager: started $N and its Postgres $N-pg (volumes $N-home, $N-data); logs: docker logs -f $N"
`
}

// ManagerInstallScript is the POSIX sh script GET /i/<code> answers. It uses the personad of this computer (the
// hub's own on the hub machine) or downloads the published release the way install.sh does, checked against the
// sha256 the hub put in the script (m.Sums; SHA256SUMS from the download site only when the hub had none), then joins
// and installs. Arguments after `sh -s --` go to the join (--dir, --database-url).
func ManagerInstallScript(m ManagerScript) string { return managerInstallScript(m) }

func managerInstallScript(m managerScript) string {
	script := fullManagerInstallScript(m)
	edition := m.Edition.OrFull()
	if edition == nodeproto.EditionFull {
		return script
	}
	// The same script, fetching the edition's own files: the names it checks stay the manifest's (File.Name).
	served := edition.Served("$archive")
	return strings.NewReplacer(
		`fetch "$DL/$archive" "$tmp/$archive" || fail "could not download $DL/$archive"`,
		`fetch "$DL/`+served+`" "$tmp/$archive" || fail "could not download $DL/`+served+`"`,
		`checking against $DL/SHA256SUMS" >&2`, `checking against $DL/`+edition.Served("SHA256SUMS")+`" >&2`,
		`fetch "$DL/SHA256SUMS" "$tmp/SHA256SUMS" || fail "could not download $DL/SHA256SUMS"`,
		`fetch "$DL/`+edition.Served("SHA256SUMS")+`" "$tmp/SHA256SUMS" || fail "could not download $DL/`+edition.Served("SHA256SUMS")+`"`,
		`want="$(awk -v n="$archive" '$2 == n || $2 == "*" n { print $1 }' "$tmp/SHA256SUMS")"`,
		`want="$(awk -v n="$archive" -v s="`+served+`" '$2 == n || $2 == "*" n || $2 == s || $2 == "*" s { print $1 }' "$tmp/SHA256SUMS")"`,
	).Replace(script)
}

// fullManagerInstallScript is the script for the full edition, byte for byte what it was before editions.
func fullManagerInstallScript(m managerScript) string {
	q := shellWord
	names := make([]string, 0, len(m.Sums))
	for n := range m.Sums {
		if shellSafeName(n) && shellSafeHex(m.Sums[n]) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var sums strings.Builder
	for _, n := range names {
		sums.WriteString(m.Sums[n] + "  " + n + "\n")
	}
	versionNote := ""
	if shellSafeName(m.Version) && shellSafeName(m.HubVersion) && m.Version != m.HubVersion {
		versionNote = "\techo \"persona manager: this hub runs " + m.HubVersion + "; installing the published " + m.Version + "\"\n"
	}
	name := strings.NewReplacer("\n", " ", "\r", " ").Replace(m.Name)
	fp := ""
	if m.Fingerprint != "" {
		fp = "--fingerprint " + m.Fingerprint
	}
	return `#!/bin/sh
# Persona: install the manager ` + q(name) + ` (` + m.ID + `) on this computer and connect it to the hub
# (docs/assistant/managers.md). Arguments after sh -s -- go to personad manager join: --dir <directory>, --database-url <url>.
set -eu
HUB=` + q(m.Hub) + `
CODE=` + q(m.Code) + `
DL=` + q(m.DL) + `
# The published downloads' sha256s, as the hub knows them (latest.json` + versionLabel(m.Version) + `); empty: the hub had none.
SUMS='` + sums.String() + `'
fail() { echo "persona manager: $*" >&2; exit 1; }

find_personad() {
	for c in "${PERSONA_HOME:-$HOME/.persona}/bin/personad" "$HOME/.persona/bin/personad"; do
		[ -x "$c" ] && { printf '%s\n' "$c"; return 0; }
	done
	command -v personad 2>/dev/null && return 0
	return 1
}

supports_manager_config() {
	capabilities=$("$1" manager capabilities --json 2>/dev/null) || return 1
	printf '%s\n' "$capabilities" | grep -Fq '"` + assistantwire.CapabilityConfigOwn + `"'
}

BIN="$(find_personad || true)"
if [ -n "$BIN" ] && ! supports_manager_config "$BIN"; then
	echo "persona manager: $BIN lacks config.own; downloading a compatible release before joining" >&2
	BIN=
fi
if [ -z "$BIN" ]; then
	[ -n "$DL" ] || fail "no compatible personad (requires config.own), and the hub does not know where to download it: update personad first (docs/operations/release.md), then run this again"
	case "$(uname -s)" in Linux) os=linux ;; Darwin) os=darwin ;; *) fail "no build for $(uname -s)" ;; esac
	case "$(uname -m)" in x86_64 | amd64) arch=amd64 ;; arm64 | aarch64) arch=arm64 ;; *) fail "no build for $(uname -m)" ;; esac
	if command -v curl >/dev/null 2>&1; then fetch() { curl -fsSL "$1" -o "$2"; }
	elif command -v wget >/dev/null 2>&1; then fetch() { wget -q "$1" -O "$2"; }
	else fail "needs curl or wget"; fi
	if command -v sha256sum >/dev/null 2>&1; then sum() { sha256sum "$1" | cut -d' ' -f1; }
	elif command -v shasum >/dev/null 2>&1; then sum() { shasum -a 256 "$1" | cut -d' ' -f1; }
	else fail "needs sha256sum or shasum to check the download"; fi
	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT
	archive="personad-$os-$arch.gz"
` + versionNote + `	if [ -n "$SUMS" ]; then
		printf '%s' "$SUMS" > "$tmp/SHA256SUMS"
	else
		echo "persona manager: the hub knows no checksums for the release: checking against $DL/SHA256SUMS" >&2
		fetch "$DL/SHA256SUMS" "$tmp/SHA256SUMS" || fail "could not download $DL/SHA256SUMS"
	fi
	fetch "$DL/$archive" "$tmp/$archive" || fail "could not download $DL/$archive"
	want="$(awk -v n="$archive" '$2 == n || $2 == "*" n { print $1 }' "$tmp/SHA256SUMS")"
	[ -n "$want" ] && [ "$(sum "$tmp/$archive")" = "$want" ] || fail "checksum mismatch for $archive: not installed. A release may have come out since the hub last checked: get the install command from the app again"
	gzip -dc "$tmp/$archive" > "$tmp/personad" && chmod 755 "$tmp/personad" || fail "could not unpack $archive"
	supports_manager_config "$tmp/personad" || fail "the published personad lacks config.own: publish or install an updated release, then run this again; the install code and existing binary are unchanged"
	dest="${PERSONA_HOME:-$HOME/.persona}/bin"
	mkdir -p "$dest"
	mv "$tmp/personad" "$dest/personad" || fail "could not install $archive"
	BIN="$dest/personad"
	echo "personad installed at $BIN"
fi
"$BIN" manager join "$HUB" "$CODE" ` + fp + ` --install "$@"
# A computer that runs a manager keeps its node on personad, which updates with the node: a node service (persona-link's
# systemd unit or launchd agent) that runs the device's own program, persona-node, moves back (docs/operations/link.md "The
# device's program").
# persona-link is where install.sh puts it, in the Persona Link Mac app, or on PATH.
find_link() {
	for c in "${PERSONA_HOME:-$HOME/.persona}/bin/persona-link" "$HOME/.persona/bin/persona-link" \
		"/Applications/Persona Link.app/Contents/Helpers/persona-link" "$HOME/Applications/Persona Link.app/Contents/Helpers/persona-link"; do
		[ -x "$c" ] && { printf '%s\n' "$c"; return 0; }
	done
	command -v persona-link 2>/dev/null && return 0
	return 1
}
for unit in "${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/personad-node.service" "$HOME/Library/LaunchAgents/com.persona.node.plist"; do
	[ -f "$unit" ] && grep -q '/persona-node[" <]' "$unit" || continue
	link="$(find_link || true)"
	if [ -n "$link" ]; then
		"$link" node switch --to personad || echo "persona manager: the node service still runs persona-node; run '$link' node switch --to personad" >&2
	else
		echo "persona manager: the node service runs persona-node, and this computer has no persona-link to move it to personad: install Persona Link (docs/operations/link.md), then run persona-link node switch --to personad" >&2
	fi
done
`
}
