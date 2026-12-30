//persona:layer application
package managerhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/server/internal/agents"
	"github.com/nwverse/persona/server/internal/approval"
	"github.com/nwverse/persona/server/internal/assistant/exttools"
	"github.com/nwverse/persona/server/internal/assistant/healthtell"
	"github.com/nwverse/persona/server/internal/assistant/meetingbook"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/collabwire"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/extension/hostmodule"
	"github.com/nwverse/persona/server/internal/extmgr"
	"github.com/nwverse/persona/server/internal/healthhost"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/recordingwire"
)

type LocalBus interface {
	Answer(context.Context, string, json.RawMessage) (json.RawMessage, error)
	TellLocal(string, json.RawMessage)
	Connected() bool
}

type Cards interface {
	AskCard(context.Context, proto.Interaction) (proto.Resolution, error)
	AskPreparedCard(context.Context, proto.Interaction, approval.Operation) (approval.Outcome, error)
}

type SecretFill interface {
	SecretFillReady(context.Context, string) error
	ApproveSecretFill(context.Context, string, string, string, string, []string, proto.SecretHandoffInput) (string, string, error)
}

type Recording interface {
	ServeSocket(http.ResponseWriter, *http.Request)
	RecordingCapture() recordingwire.Capture
}

type Assistant interface {
	DispatchCollabTurn(context.Context, collabwire.TurnDispatchRequest, func(context.Context) error) (collabwire.TurnDispatchOutput, error)
	Cards
	SecretFill
	Recording
}

type Peers struct {
	host       atomic.Pointer[generation]
	report     func(error)
	runDevices func(context.Context) error
	agentDirs  func(ctx context.Context, machine string) ([]proto.HiddenAgentDir, string, error)
	startGate  <-chan struct{}
}

// SetStartGate delays launching devices and extension hosts until ready closes (Stage-B post-Confirm).
func (peers *Peers) SetStartGate(ready <-chan struct{}) {
	if peers != nil {
		peers.startGate = ready
	}
}

type generation struct {
	devicePorts
	run func(context.Context) error
}

func New(opts devices.Options, report func(error)) (*Peers, *devices.Devices) {
	peers := &Peers{report: report}
	fleet := devices.New(peers.devices(opts))
	peers.runDevices, peers.agentDirs = fleet.Run, fleet.HiddenAgentDirs
	return peers, fleet
}

func (peers *Peers) NewExtensions(opts extmgr.Options, bus LocalBus, assistant Assistant) *extmgr.Manager {
	defer peers.contain()
	opts.Assistant, opts.AssistantEvent, opts.Connected = bus.Answer, bus.TellLocal, bus.Connected
	opts.DispatchCollabTurn = assistant.DispatchCollabTurn
	opts.Ask, opts.AskPrepared = assistant.AskCard, assistant.AskPreparedCard
	opts.SecretFillReady, opts.ApproveSecretFill = assistant.SecretFillReady, assistant.ApproveSecretFill
	opts.AssistantSocket = assistant.ServeSocket
	if policy, ok := assistant.(titlePolicy); ok {
		opts.KeepsChatTitle = keepsChatTitle(policy, peers.agentDirs)
	}
	opts.RecordingCapture = func() any { return assistant.RecordingCapture() }
	if bridge, ok := assistant.(interface{ RecordingBridge() any }); ok {
		opts.RecordingBridge = bridge.RecordingBridge
	}
	var recordingWriter *meetingbook.RecordingRuntime
	if runtime, ok := assistant.(interface {
		RecordingRuntime() *meetingbook.RecordingRuntime
	}); ok {
		recordingWriter = runtime.RecordingRuntime()
	}
	if opts.ClaimedModule == nil {
		if store, ok := opts.Store.(healthhost.OwnershipStore); ok {
			opts.ClaimedModule = healthhost.ClaimedModule(store)
		}
	}
	var healthManager *extmgr.Manager
	if opts.ClaimedModule != nil {
		managerID := opts.ManagerID
		if managerID == "" {
			managerID = assistantwire.AssistantID
		}
		healthSource := &healthMigrationManagerForwarder{current: &healthManager}
		opts.ClaimMigration = newHealthClaimMigrationService(managerID, opts.Store, healthSource, opts.Logf)
	}
	// The Health builtin-space policy is composed here; extmgr itself stays domain-neutral. The Manager is created
	// after the closures, so the policy binds to the live Manager through this forwarder.
	var healthSpace *healthtell.SpacePolicy
	// Keep the whole provider isolated even on a store without a claim policy.
	// Only the manager can admit a manifest offer against a verified claim.
	opts.HostSpaceBound = func(id, _ string) bool { return id == healthhost.ProviderID }
	opts.HostTools = func(extensionID string) []extmgr.HostToolDecl {
		if extensionID != healthhost.ProviderID {
			return nil
		}
		out := make([]extmgr.HostToolDecl, 0, len(healthhost.DeviceToolNames()))
		for _, name := range healthhost.DeviceToolNames() {
			access := "read"
			if healthhost.DeviceWriteTool(name) {
				access = "write"
			}
			out = append(out, extmgr.HostToolDecl{ID: hostmodule.HostToolID(name), Access: access})
		}
		return out
	}
	opts.HostSpaceAdmit = func(ctx context.Context, extensionID, toolID string, call exttools.SpaceCall, binding exttools.SpaceBinding) bool {
		if healthSpace == nil {
			return false
		}
		return healthSpace.Admit(ctx, extensionID, toolID, call, binding)
	}
	// The recording module owns its private bridges and run credentials; this
	// is the single composition registration the extension manager reaches
	// through the generic Runtime seam.
	var currentManager *extmgr.Manager
	AttachRecording(&opts, recordingWriter, func() *extmgr.Manager { return currentManager })
	healthManager = extmgr.New(opts)
	currentManager = healthManager
	host := healthManager
	healthSpace = healthtell.NewSpacePolicy(host)
	peers.host.Store(&generation{host, host.Run})
	return host
}

// titlePolicy is the assistant's policy on the title of a session (assistant.Service.TitlePolicy), the one its cards go by.
type titlePolicy interface {
	TitlePolicy(machine, session, cwd string) (row proto.Session, listed, known, kept bool)
}

// titleRulesWait bounds the read of a computer's folder rules, which is from memory but for the first one.
const titleRulesWait = 2 * time.Second

// keepsChatTitle is policy for the chats of the bots (agents.KeepsChatTitle): a title is kept back also where the policy
// cannot tell. A chat that a list has is judged as its card is, by what the list says of it; folder is for one no list has. It
// goes by the folder rules as they were read last, so they are read first; while that fails it cannot tell.
func keepsChatTitle(policy titlePolicy, rules func(ctx context.Context, machine string) ([]proto.HiddenAgentDir, string, error)) agents.KeepsChatTitle {
	return func(machine, session, folder string) bool {
		ctx, cancel := context.WithTimeout(context.Background(), titleRulesWait)
		defer cancel()
		if _, _, err := rules(ctx, machine); err != nil {
			return true
		}
		_, listed, known, kept := policy.TitlePolicy(machine, session, "")
		if !listed {
			_, _, known, kept = policy.TitlePolicy(machine, session, folder)
		}
		return kept || !known
	}
}

func (peers *Peers) contain() {
	if failure := recover(); failure != nil {
		peers.report(fmt.Errorf("extension host panic (%T)\n%s", failure, debug.Stack()))
	}
}

func (peers *Peers) Run(ctx context.Context, stop context.CancelFunc, assistant func(context.Context) error) error {
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var joined sync.WaitGroup
	defer func() {
		stop()
		cancel()
		joined.Wait()
	}()
	startPeers := func() {
		joined.Go(func() { _ = peers.runDevices(lifetime) })
		if current := peers.host.Load(); current != nil {
			joined.Go(func() {
				defer peers.contain()
				defer peers.host.CompareAndSwap(current, nil)
				err := current.run(lifetime)
				if lifetime.Err() == nil {
					if err == nil {
						err = errors.New("extension host exited unexpectedly")
					}
					peers.report(err)
				}
			})
		}
	}
	if peers.startGate == nil {
		startPeers()
	} else {
		joined.Go(func() {
			select {
			case <-peers.startGate:
				if lifetime.Err() == nil {
					startPeers()
				}
			case <-lifetime.Done():
			}
		})
	}
	return assistant(ctx)
}
