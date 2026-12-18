package remotedriver

import (
	"context"

	"github.com/nwverse/persona/server/internal/agentexec"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/sessionhost"
)

// RPC method names. The session.* names are the established runtime.sock
// protocol; the driver.* names are the optional W7 SPI namespace (design
// §3.3). A peer that lacks a driver.* method answers unsupported.
const (
	methodStart      = "session.start"
	methodSend       = "session.send"
	methodInterrupt  = "session.interrupt"
	methodStop       = "session.close"
	methodDiscover   = "runtime.sessions"
	methodInvoke     = "driver.invoke"
	methodUsage      = "driver.usage"
	methodCheckpoint = "driver.checkpoint"
	methodRestore    = "driver.restore"
)

// Driver implements the agentexec capability interfaces by translating each
// call to one typed JSON-RPC request over a single Conn. One Driver is bound to
// one hello'd connection; the W7-2c registry owns its lifetime.
type Driver struct {
	conn Conn
	caps Capabilities
}

// New builds a Driver for conn with the capabilities advertised by hello.
func New(conn Conn, caps Capabilities) *Driver {
	return &Driver{conn: conn, caps: caps}
}

// Capabilities returns the gated capability set this Driver advertises.
func (d *Driver) Capabilities() Capabilities { return d.caps }

// Info returns the underlying connection metadata.
func (d *Driver) Info() Info { return d.conn.Info() }

// Compile-time proof that Driver is the full isomorphic capability set.
var (
	_ agentexec.Starter      = (*Driver)(nil)
	_ agentexec.Sender       = (*Driver)(nil)
	_ agentexec.Interrupter  = (*Driver)(nil)
	_ agentexec.Stopper      = (*Driver)(nil)
	_ agentexec.ModelInvoker = (*Driver)(nil)
	_ agentexec.Discoverer   = (*Driver)(nil)
	_ agentexec.UsageReader  = (*Driver)(nil)
	_ agentexec.Checkpointer = (*Driver)(nil)
	_ agentexec.Restorer     = (*Driver)(nil)
)

// Start implements agentexec.Starter.
func (d *Driver) Start(ctx context.Context, plan agentexec.LaunchPlan, p agentexec.StartParams) (agentexec.Binding, error) {
	var out startResultWire
	if err := d.call(ctx, CapStart, methodStart, startWire{Plan: plan, Start: p}, &out); err != nil {
		return agentexec.Binding{}, err
	}
	return out.Binding, nil
}

// Send implements agentexec.Sender.
func (d *Driver) Send(ctx context.Context, b agentexec.Binding, delivery agentexec.Delivery) (proto.MessageSendStatus, error) {
	var out sendResultWire
	if err := d.call(ctx, CapSend, methodSend, sendWire{Binding: b, Delivery: delivery}, &out); err != nil {
		return "", err
	}
	return out.Status, nil
}

// Interrupt implements agentexec.Interrupter.
func (d *Driver) Interrupt(ctx context.Context, b agentexec.Binding) error {
	return d.call(ctx, CapInterrupt, methodInterrupt, bindingWire{Binding: b}, &struct{}{})
}

// Stop implements agentexec.Stopper.
func (d *Driver) Stop(ctx context.Context, b agentexec.Binding) error {
	return d.call(ctx, CapStop, methodStop, bindingWire{Binding: b}, &struct{}{})
}

// Invoke implements agentexec.ModelInvoker. The node-side ModelRunHost and
// timeout are local execution concerns and are not sent: the remote runtime
// performs the isolated invocation under its own deadline.
func (d *Driver) Invoke(ctx context.Context, req agentexec.ModelInvokeRequest) (proto.ModelRunAnswer, error) {
	var out invokeResultWire
	wire := invokeWire{Plan: req.Plan, Params: req.Params, AgyBacked: req.AgyBacked}
	if err := d.call(ctx, CapModelInvoke, methodInvoke, wire, &out); err != nil {
		return proto.ModelRunAnswer{}, err
	}
	return out.Answer, nil
}

// Discover implements agentexec.Discoverer.
func (d *Driver) Discover(ctx context.Context) ([]proto.Session, error) {
	var out sessionsResultWire
	if err := d.call(ctx, CapDiscover, methodDiscover, struct{}{}, &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

// ReadUsage implements agentexec.UsageReader.
func (d *Driver) ReadUsage(ctx context.Context, launcher proto.Launcher) ([]proto.UsageNodeAccount, error) {
	var out usageResultWire
	if err := d.call(ctx, CapUsage, methodUsage, usageWire{Launcher: launcher}, &out); err != nil {
		return nil, err
	}
	return out.Accounts, nil
}

// Checkpoint implements agentexec.Checkpointer.
func (d *Driver) Checkpoint(ctx context.Context, b agentexec.Binding) (sessionhost.Hosted, error) {
	var out checkpointResultWire
	if err := d.call(ctx, CapCheckpoint, methodCheckpoint, bindingWire{Binding: b}, &out); err != nil {
		return sessionhost.Hosted{}, err
	}
	return out.Hosted, nil
}

// Restore implements agentexec.Restorer.
func (d *Driver) Restore(ctx context.Context, hosted sessionhost.Hosted) (agentexec.Binding, error) {
	var out startResultWire
	if err := d.call(ctx, CapRestore, methodRestore, restoreWire{Hosted: hosted}, &out); err != nil {
		return agentexec.Binding{}, err
	}
	return out.Binding, nil
}

// call enforces the capability gate, races the transport against conn close
// and ctx cancellation so a dead peer can never hang the Driver, and classifies
// the resulting error into the typed family.
func (d *Driver) call(ctx context.Context, capName, method string, params, out any) error {
	if !d.caps.Has(capName) {
		return newUnsupported(capName, method)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ch := make(chan error, 1)
	go func() { ch <- d.conn.Call(ctx, method, params, out) }()
	select {
	case err := <-ch:
		return classify(method, err)
	case <-d.conn.Done():
		return newAway(method, nil)
	case <-ctx.Done():
		return ctx.Err()
	}
}
