package runtimerelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// echoPipeTarget dials a fresh in-memory pipe per upstream connection and
// echoes every byte back. It reports opened and closed upstream connections on
// buffered channels so tests can synchronize on events without sleeping.
type echoPipeTarget struct {
	active atomic.Int64
	opened chan struct{}
	closed chan struct{}
}

func newEchoPipeTarget() *echoPipeTarget {
	return &echoPipeTarget{opened: make(chan struct{}, 512), closed: make(chan struct{}, 512)}
}

func (e *echoPipeTarget) dial() func(context.Context) (net.Conn, error) {
	return func(context.Context) (net.Conn, error) {
		relaySide, serverSide := net.Pipe()
		e.active.Add(1)
		e.opened <- struct{}{}
		go func() {
			defer func() {
				_ = serverSide.Close()
				e.active.Add(-1)
				e.closed <- struct{}{}
			}()
			buf := make([]byte, 4096)
			for {
				n, err := serverSide.Read(buf)
				if n > 0 {
					if _, werr := serverSide.Write(buf[:n]); werr != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
		return relaySide, nil
	}
}

func waitEvent(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func TestRelayConcurrentDeliveryIsExact(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "deliver.sock")
	target := newEchoPipeTarget()
	pool := NewPool(16)
	relay, _, err := Start(Config{extID: "ext.deliver", socketPath: sock, target: target.dial(), auth: NewAuthority(), pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()

	const clients = 8
	const rounds = 4
	const payloadLen = 512
	start := make(chan struct{})
	errs := make(chan error, clients)
	var wg sync.WaitGroup
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(client int) {
			defer wg.Done()
			<-start
			c, err := net.DialTimeout("unix", sock, 5*time.Second)
			if err != nil {
				errs <- fmt.Errorf("client %d dial: %w", client, err)
				return
			}
			defer c.Close()
			if err := c.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
				errs <- fmt.Errorf("client %d deadline: %w", client, err)
				return
			}
			for round := 0; round < rounds; round++ {
				payload := make([]byte, payloadLen)
				for j := range payload {
					payload[j] = byte((client*53 + round*17 + j) % 251)
				}
				if _, err := c.Write(payload); err != nil {
					errs <- fmt.Errorf("client %d round %d write: %w", client, round, err)
					return
				}
				got := make([]byte, payloadLen)
				if _, err := io.ReadFull(c, got); err != nil {
					errs <- fmt.Errorf("client %d round %d read: %w", client, round, err)
					return
				}
				if !bytes.Equal(got, payload) {
					errs <- fmt.Errorf("client %d round %d echoed bytes differ", client, round)
					return
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if t.Failed() {
		return
	}
	if err := relay.Close(); err != nil {
		t.Fatalf("relay close: %v", err)
	}
	if pool.active() != 0 {
		t.Fatalf("pool active after close = %d, want 0", pool.active())
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("socket file still present after close: %v", err)
	}
}

func TestRelayCloseWhileClientsActive(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "active.sock")
	target := newEchoPipeTarget()
	pool := NewPool(16)
	auth := NewAuthority()
	relay, ticket, err := Start(Config{extID: "ext.active", socketPath: sock, target: target.dial(), auth: auth, pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()

	const clients = 4
	conns := make([]net.Conn, 0, clients)
	for i := 0; i < clients; i++ {
		c, err := net.DialTimeout("unix", sock, 5*time.Second)
		if err != nil {
			t.Fatalf("client %d dial: %v", i, err)
		}
		defer c.Close()
		conns = append(conns, c)
	}
	for i := 0; i < clients; i++ {
		waitEvent(t, target.opened, "upstream connection open")
	}

	results := make(chan error, clients)
	var wg sync.WaitGroup
	for i, c := range conns {
		wg.Add(1)
		go func(client int, conn net.Conn) {
			defer wg.Done()
			buf := make([]byte, 64)
			for {
				if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					results <- fmt.Errorf("client %d deadline: %w", client, err)
					return
				}
				if _, err := conn.Write(buf); err != nil {
					results <- err
					return
				}
				if _, err := io.ReadFull(conn, buf); err != nil {
					results <- err
					return
				}
			}
		}(i, c)
	}

	if err := relay.Close(); err != nil {
		t.Fatalf("relay close: %v", err)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("client goroutines did not finish after Relay.Close")
	}
	close(results)
	for err := range results {
		if err == nil {
			t.Fatal("client loop should have ended with an error after Relay.Close")
		}
	}
	if pool.active() != 0 {
		t.Fatalf("pool active after close = %d, want 0", pool.active())
	}
	if _, err := auth.Verify(ticket); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket after close = %v, want ErrTicket", err)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("socket file still present after close: %v", err)
	}
}

func TestRelayClientCloseClosesUpstream(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "clientclose.sock")
	target := newEchoPipeTarget()
	pool := NewPool(4)
	relay, _, err := Start(Config{extID: "ext.clientclose", socketPath: sock, target: target.dial(), auth: NewAuthority(), pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()

	client, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	waitEvent(t, target.opened, "upstream connection open")

	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatalf("client write: %v", err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(client, got); err != nil {
		t.Fatalf("client read echo: %v", err)
	}
	if string(got) != "ping" {
		t.Fatalf("echo = %q, want ping", got)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("client close: %v", err)
	}
	waitEvent(t, target.closed, "upstream connection close after client close")
	if err := relay.Close(); err != nil {
		t.Fatalf("relay close: %v", err)
	}
	if pool.active() != 0 {
		t.Fatalf("pool active after close = %d, want 0", pool.active())
	}
}

func TestRelayStartValidationErrors(t *testing.T) {
	dir := shortDir(t)
	target := newEchoPipeTarget()
	auth := NewAuthority()

	cases := []struct {
		name string
		cfg  Config
	}{
		{name: "missing extension", cfg: Config{socketPath: filepath.Join(dir, "a.sock"), target: target.dial(), auth: auth}},
		{name: "missing socket", cfg: Config{extID: "ext.x", target: target.dial(), auth: auth}},
		{name: "missing target", cfg: Config{extID: "ext.x", socketPath: filepath.Join(dir, "b.sock"), auth: auth}},
	}
	for _, tc := range cases {
		relay, ticket, err := Start(tc.cfg)
		if err == nil {
			if relay != nil {
				_ = relay.Close()
			}
			t.Fatalf("%s: Start succeeded with ticket %q", tc.name, ticket)
		}
		if relay != nil || ticket != "" {
			t.Fatalf("%s: Start returned relay=%v ticket=%q on error", tc.name, relay, ticket)
		}
	}
	if _, ok := auth.ActiveGrant("ext.x"); ok {
		t.Fatal("failed Start registered an active grant")
	}
	for _, name := range []string{"a.sock", "b.sock"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("failed Start left socket %s behind: %v", name, err)
		}
	}
}

func TestRelayStartRemovesStaleEndpoint(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "stale.sock")
	if err := os.WriteFile(sock, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	relay, _, err := Start(Config{extID: "ext.stale", socketPath: sock, target: newEchoPipeTarget().dial(), auth: NewAuthority()})
	if err != nil {
		t.Fatalf("Start over stale file: %v", err)
	}
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("stale file was not replaced by a socket: mode=%v", info.Mode())
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket perm = %o, want 0600", perm)
	}
	if err := relay.Close(); err != nil {
		t.Fatalf("relay close: %v", err)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("socket still present after close: %v", err)
	}
}

func TestRelayCloseConcurrentAndIdempotent(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "concurrent.sock")
	pool := NewPool(4)
	auth := NewAuthority()
	relay, ticket, err := Start(Config{extID: "ext.concurrent", socketPath: sock, target: newEchoPipeTarget().dial(), auth: auth, pool: pool})
	if err != nil {
		t.Fatal(err)
	}
	const closers = 8
	var wg sync.WaitGroup
	for i := 0; i < closers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := relay.Close(); err != nil {
				t.Errorf("concurrent close: %v", err)
			}
		}()
	}
	wg.Wait()
	if err := relay.Close(); err != nil {
		t.Fatalf("close after concurrent closes: %v", err)
	}
	if _, err := auth.Verify(ticket); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket after close = %v, want ErrTicket", err)
	}
	if pool.active() != 0 {
		t.Fatalf("pool active after close = %d, want 0", pool.active())
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("socket still present after close: %v", err)
	}

	var nilRelay *Relay
	if err := nilRelay.Close(); err != nil {
		t.Fatalf("nil relay close = %v, want nil", err)
	}
	if nilRelay.Renew(time.Minute) {
		t.Fatal("nil relay renew must report false")
	}
	if nilRelay.RenewUntil(time.Now().Add(time.Minute)) {
		t.Fatal("nil relay renewUntil must report false")
	}
}

func TestRelayRenewAfterClose(t *testing.T) {
	a, now := testAuthority(t)
	dir := shortDir(t)
	sock := filepath.Join(dir, "renew.sock")
	relay, ticket, err := Start(Config{
		extID: "ext.renew", installID: "i", revision: 1, socketPath: sock,
		target: newEchoPipeTarget().dial(), auth: a, now: func() time.Time { return *now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !relay.Renew(time.Minute) {
		t.Fatal("Renew on a live relay must report true")
	}
	if err := relay.Close(); err != nil {
		t.Fatalf("relay close: %v", err)
	}
	if relay.Renew(time.Minute) {
		t.Fatal("Renew after close must report false")
	}
	if relay.RenewUntil(now.Add(time.Hour)) {
		t.Fatal("RenewUntil after close must report false")
	}
	deadline := now.Add(2 * time.Hour)
	if got := relay.RenewDeadline(deadline); !got.Equal(deadline) {
		t.Fatalf("RenewDeadline after close = %v, want %v", got, deadline)
	}
	if _, err := a.Verify(ticket); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket after close = %v, want ErrTicket", err)
	}
}

func TestStartForPluginConfiguresEnvironment(t *testing.T) {
	dir := shortDir(t)
	target := newEchoPipeTarget()
	if relay, env, err := StartForPlugin("ext.plugin.env", "i", 1, dir, nil); err == nil || relay != nil || env != nil {
		t.Fatalf("StartForPlugin with nil target = (%v, %v, %v), want error", relay, env, err)
	}
	if relay, env, err := StartForPlugin("", "i", 1, dir, target.dial()); err == nil || relay != nil || env != nil {
		t.Fatalf("StartForPlugin without extension id = (%v, %v, %v), want error", relay, env, err)
	}

	relay, env, err := StartForPlugin("ext.plugin.env", "i", 1, dir, target.dial())
	if err != nil {
		t.Fatalf("StartForPlugin: %v", err)
	}
	defer relay.Close()
	sock := filepath.Join(dir, SocketName)
	if relay.SocketPath() != sock {
		t.Fatalf("SocketPath = %q, want %q", relay.SocketPath(), sock)
	}
	if len(env) != 2 {
		t.Fatalf("env entries = %q, want 2", env)
	}
	if env[0] != SocketEnv+"="+sock {
		t.Fatalf("env[0] = %q, want %q", env[0], SocketEnv+"="+sock)
	}
	if env[1] != TicketEnv+"="+relay.Ticket() || relay.Ticket() == "" {
		t.Fatalf("env[1] = %q, want ticket entry for non-empty ticket", env[1])
	}
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatalf("stat relay socket: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket perm = %o, want 0600", perm)
	}
	if _, err := DefaultAuthority.Verify(relay.Ticket()); err != nil {
		t.Fatalf("ticket minted by StartForPlugin did not verify: %v", err)
	}
	if err := relay.Close(); err != nil {
		t.Fatalf("relay close: %v", err)
	}
	if _, err := DefaultAuthority.Verify(relay.Ticket()); !errors.Is(err, ErrTicket) {
		t.Fatalf("ticket after close = %v, want ErrTicket", err)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("socket still present after close: %v", err)
	}
}

func writeInChunks(conn net.Conn, payload []byte, sizes []int) error {
	pos := 0
	for _, size := range sizes {
		if pos >= len(payload) {
			break
		}
		end := pos + size
		if end > len(payload) {
			end = len(payload)
		}
		if _, err := conn.Write(payload[pos:end]); err != nil {
			return err
		}
		pos = end
	}
	if pos < len(payload) {
		if _, err := conn.Write(payload[pos:]); err != nil {
			return err
		}
	}
	return nil
}

// TestServeConnDeliveryProperty sends arbitrary payloads in arbitrary chunk
// sizes in both directions through serveConn and requires exact, ordered
// delivery on each direction and a clean return after the client closes.
func TestServeConnDeliveryProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		c2u := rapid.SliceOfN(rapid.Byte(), 0, 192).Draw(t, "c2u")
		u2c := rapid.SliceOfN(rapid.Byte(), 0, 192).Draw(t, "u2c")
		chunksC := rapid.SliceOfN(rapid.IntRange(1, 48), 1, 8).Draw(t, "chunksC")
		chunksU := rapid.SliceOfN(rapid.IntRange(1, 48), 1, 8).Draw(t, "chunksU")

		clientSide, relayClient := net.Pipe()
		upRelay, upPeer := net.Pipe()
		defer clientSide.Close()
		defer upPeer.Close()
		deadline := time.Now().Add(10 * time.Second)
		_ = clientSide.SetDeadline(deadline)
		_ = upPeer.SetDeadline(deadline)

		r := &Relay{
			cfg:  Config{target: func(context.Context) (net.Conn, error) { return upRelay, nil }},
			done: make(chan struct{}),
		}
		serveDone := make(chan struct{})
		go func() {
			defer close(serveDone)
			r.serveConn(relayClient)
		}()

		errs := make(chan error, 4)
		var wg sync.WaitGroup
		wg.Add(4)
		go func() {
			defer wg.Done()
			if err := writeInChunks(clientSide, c2u, chunksC); err != nil {
				errs <- fmt.Errorf("client write: %w", err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := writeInChunks(upPeer, u2c, chunksU); err != nil {
				errs <- fmt.Errorf("upstream write: %w", err)
			}
		}()
		gotC2U := make([]byte, len(c2u))
		gotU2C := make([]byte, len(u2c))
		go func() {
			defer wg.Done()
			if _, err := io.ReadFull(upPeer, gotC2U); err != nil {
				errs <- fmt.Errorf("upstream read: %w", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := io.ReadFull(clientSide, gotU2C); err != nil {
				errs <- fmt.Errorf("client read: %w", err)
			}
		}()
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("%v", err)
		}
		if !bytes.Equal(gotC2U, c2u) {
			t.Fatalf("client->upstream bytes = %x, want %x", gotC2U, c2u)
		}
		if !bytes.Equal(gotU2C, u2c) {
			t.Fatalf("upstream->client bytes = %x, want %x", gotU2C, u2c)
		}

		_ = clientSide.Close()
		select {
		case <-serveDone:
		case <-time.After(5 * time.Second):
			t.Fatal("serveConn did not return after the client closed")
		}
	})
}
