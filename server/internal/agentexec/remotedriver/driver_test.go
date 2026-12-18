package remotedriver

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/agentexec"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/sessionhost"
	"github.com/nwverse/persona/server/internal/wireids"
)

type recordedCall struct {
	method string
	params any
}

type fakeConn struct {
	mu      sync.Mutex
	calls   []recordedCall
	info    Info
	done    chan struct{}
	handler func(ctx context.Context, method string, params, out any) error
	block   chan struct{}
}

func newFakeConn() *fakeConn { return &fakeConn{done: make(chan struct{})} }

func (f *fakeConn) Call(ctx context.Context, method string, params, out any) error {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{method: method, params: params})
	block, handler := f.block, f.handler
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if handler != nil {
		return handler(ctx, method, params, out)
	}
	return nil
}

func (f *fakeConn) Done() <-chan struct{} { return f.done }
func (f *fakeConn) Info() Info            { return f.info }
func (f *fakeConn) closeDone()            { close(f.done) }
func (f *fakeConn) snapshot() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCall(nil), f.calls...)
}

func allCaps() Capabilities {
	return Capabilities{start: true, send: true, interrupt: true, stop: true, discover: true, modelInvoke: true, usage: true, checkpoint: true, restore: true}
}

func testBinding() agentexec.Binding {
	return agentexec.Binding{
		SessionID: wireids.SessionID("sess-1"), Launcher: "traex",
		Adapter: agentexec.AdapterKey{Family: agentexec.Family("traex"), Protocol: agentexec.Protocol("cli")},
	}
}

// echoHandler fills each typed result the Driver decodes.
func echoHandler(_ context.Context, method string, _ any, out any) error {
	switch o := out.(type) {
	case *startResultWire:
		o.Binding = testBinding()
	case *sendResultWire:
		o.Status = proto.MessageSendStatus("delivered")
	case *sessionsResultWire:
		o.Sessions = []proto.Session{{SessionID: "sess-1"}}
	case *invokeResultWire:
		o.Answer = proto.ModelRunAnswer{Text: "ok"}
	case *usageResultWire:
		o.Accounts = []proto.UsageNodeAccount{{}}
	case *checkpointResultWire:
		o.Hosted = sessionhost.Hosted{Runtime: "traex"}
	}
	return nil
}

// TestDriverForwardsTypedCalls proves every capability reaches the Conn as a
// typed request on the documented method and the typed response maps back.
func TestDriverForwardsTypedCalls(t *testing.T) {
	conn := newFakeConn()
	conn.handler = echoHandler
	d := New(conn, allCaps())
	ctx := context.Background()

	if got, err := d.Start(ctx, agentexec.LaunchPlan{}, agentexec.StartParams{Initial: agentexec.Delivery{Text: "hi"}}); err != nil || got.SessionID != "sess-1" {
		t.Fatalf("Start = %+v, %v", got, err)
	}
	if status, err := d.Send(ctx, testBinding(), agentexec.Delivery{Text: "go"}); err != nil || status != "delivered" {
		t.Fatalf("Send = %q, %v", status, err)
	}
	if err := d.Interrupt(ctx, testBinding()); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	if err := d.Stop(ctx, testBinding()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if sessions, err := d.Discover(ctx); err != nil || len(sessions) != 1 || sessions[0].SessionID != "sess-1" {
		t.Fatalf("Discover = %+v, %v", sessions, err)
	}
	if answer, err := d.Invoke(ctx, agentexec.ModelInvokeRequest{Params: proto.ModelRunParams{}}); err != nil || answer.Text != "ok" {
		t.Fatalf("Invoke = %+v, %v", answer, err)
	}
	if accounts, err := d.ReadUsage(ctx, proto.Launcher{Name: "traex"}); err != nil || len(accounts) != 1 {
		t.Fatalf("ReadUsage = %+v, %v", accounts, err)
	}
	if hosted, err := d.Checkpoint(ctx, testBinding()); err != nil || hosted.Runtime != "traex" {
		t.Fatalf("Checkpoint = %+v, %v", hosted, err)
	}
	if restored, err := d.Restore(ctx, sessionhost.Hosted{Runtime: "traex"}); err != nil || restored.SessionID != "sess-1" {
		t.Fatalf("Restore = %+v, %v", restored, err)
	}

	calls := conn.snapshot()
	want := []string{"session.start", "session.send", "session.interrupt", "session.close", "runtime.sessions", "driver.invoke", "driver.usage", "driver.checkpoint", "driver.restore"}
	if len(calls) != len(want) {
		t.Fatalf("calls = %d, want %d: %+v", len(calls), len(want), calls)
	}
	for i, m := range want {
		if calls[i].method != m {
			t.Errorf("call %d method = %q, want %q", i, calls[i].method, m)
		}
	}
	// Every request is a concrete typed struct; never a map[string]any.
	for i, c := range calls {
		if _, isMap := c.params.(map[string]any); isMap {
			t.Fatalf("call %d (%s) params is map[string]any: %#v", i, c.method, c.params)
		}
	}
	if _, ok := calls[0].params.(startWire); !ok {
		t.Fatalf("Start params type = %T, want startWire", calls[0].params)
	}
	if _, ok := calls[5].params.(invokeWire); !ok {
		t.Fatalf("Invoke params type = %T, want invokeWire", calls[5].params)
	}
}

// TestDriverMissingCapabilityUnsupported proves the local gate fails closed
// before touching the Conn and yields the typed unsupported code.
func TestDriverMissingCapabilityUnsupported(t *testing.T) {
	conn := newFakeConn()
	d := New(conn, Capabilities{}) // every bit false
	ctx := context.Background()

	cases := []struct {
		name string
		run  func() error
	}{
		{"start", func() error { _, e := d.Start(ctx, agentexec.LaunchPlan{}, agentexec.StartParams{}); return e }},
		{"send", func() error { _, e := d.Send(ctx, testBinding(), agentexec.Delivery{}); return e }},
		{"interrupt", func() error { return d.Interrupt(ctx, testBinding()) }},
		{"stop", func() error { return d.Stop(ctx, testBinding()) }},
		{"discover", func() error { _, e := d.Discover(ctx); return e }},
		{"invoke", func() error { _, e := d.Invoke(ctx, agentexec.ModelInvokeRequest{}); return e }},
		{"usage", func() error { _, e := d.ReadUsage(ctx, proto.Launcher{}); return e }},
		{"checkpoint", func() error { _, e := d.Checkpoint(ctx, testBinding()); return e }},
		{"restore", func() error { _, e := d.Restore(ctx, sessionhost.Hosted{}); return e }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			var uns *UnsupportedError
			if !errors.As(err, &uns) {
				t.Fatalf("want *UnsupportedError, got %T: %v", err, err)
			}
			if !errors.Is(err, ErrUnsupported) || uns.Code() != CodeUnsupported {
				t.Fatalf("unsupported error not typed correctly: %v", err)
			}
			if uns.remote {
				t.Fatalf("local gate must not mark Remote")
			}
		})
	}
	if calls := conn.snapshot(); len(calls) != 0 {
		t.Fatalf("gate must not call Conn, got %d calls", len(calls))
	}
}

// TestDriverRemoteUnsupported maps a peer unsupported code to the typed error.
func TestDriverRemoteUnsupported(t *testing.T) {
	conn := newFakeConn()
	conn.handler = func(context.Context, string, any, any) error {
		return &rpc.Error{Code: CodeUnsupported, Message: "no driver.invoke"}
	}
	d := New(conn, allCaps())
	_, err := d.Invoke(context.Background(), agentexec.ModelInvokeRequest{})
	var uns *UnsupportedError
	if !errors.As(err, &uns) || !uns.remote {
		t.Fatalf("want remote UnsupportedError, got %T: %v", err, err)
	}
}

// TestDriverClosedTransportIsAway maps a closed rpc transport to runtime_away.
func TestDriverClosedTransportIsAway(t *testing.T) {
	conn := newFakeConn()
	conn.handler = func(context.Context, string, any, any) error { return rpc.ErrClosed }
	d := New(conn, allCaps())
	err := d.Stop(context.Background(), testBinding())
	var away *AwayError
	if !errors.As(err, &away) {
		t.Fatalf("want *AwayError, got %T: %v", err, err)
	}
	if !errors.Is(err, ErrRuntimeAway) || away.Code() != CodeRuntimeAway {
		t.Fatalf("away error not typed correctly: %v", err)
	}
}

// TestDriverDoneUnblocks proves a connection that vanishes while a Call is in
// flight returns runtime_away instead of hanging.
func TestDriverDoneUnblocks(t *testing.T) {
	conn := newFakeConn()
	release := make(chan struct{})
	conn.block = release
	d := New(conn, allCaps())

	done := make(chan error, 1)
	go func() { _, err := d.Discover(context.Background()); done <- err }()
	conn.closeDone() // peer vanished
	select {
	case err := <-done:
		var away *AwayError
		if !errors.As(err, &away) {
			t.Fatalf("want *AwayError after Done, got %T: %v", err, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Driver hung after Conn.Done closed")
	}
	close(release) // let the blocked fake Call unwind
}

// TestDriverContextCanceled returns the context error without wrapping away.
func TestDriverContextCanceled(t *testing.T) {
	conn := newFakeConn()
	d := New(conn, allCaps())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.Discover(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}
