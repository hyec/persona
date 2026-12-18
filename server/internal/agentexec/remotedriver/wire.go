package remotedriver

import (
	"github.com/nwverse/persona/server/internal/agentexec"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/sessionhost"
)

// Typed JSON-RPC payloads for the bridge. Every field is a concrete type; the
// Driver never builds a map[string]any request. The session.* shapes reuse the
// agentexec value types so the bridge is isomorphic with in-process drivers;
// the driver.* SPI shapes are the W7 incremental namespace.

type startWire struct {
	Plan  agentexec.LaunchPlan  `json:"plan"`
	Start agentexec.StartParams `json:"start"`
}

type bindingWire struct {
	Binding agentexec.Binding `json:"binding"`
}

type startResultWire struct {
	Binding agentexec.Binding `json:"binding"`
}

type sendWire struct {
	Binding  agentexec.Binding  `json:"binding"`
	Delivery agentexec.Delivery `json:"delivery"`
}

type sendResultWire struct {
	Status proto.MessageSendStatus `json:"status"`
}

type sessionsResultWire struct {
	Sessions []proto.Session `json:"sessions"`
}

type invokeWire struct {
	Plan      agentexec.LaunchPlan `json:"plan"`
	Params    proto.ModelRunParams `json:"params"`
	AgyBacked bool                 `json:"agy_backed,omitempty"`
}

type invokeResultWire struct {
	Answer proto.ModelRunAnswer `json:"answer"`
}

type usageWire struct {
	Launcher proto.Launcher `json:"launcher"`
}

type usageResultWire struct {
	Accounts []proto.UsageNodeAccount `json:"accounts"`
}

type checkpointResultWire struct {
	Hosted sessionhost.Hosted `json:"hosted"`
}

type restoreWire struct {
	Hosted sessionhost.Hosted `json:"hosted"`
}
