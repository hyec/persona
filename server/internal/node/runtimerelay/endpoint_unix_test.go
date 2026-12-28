//go:build !windows

package runtimerelay

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestValidateEndpointPathBoundary(t *testing.T) {
	if maxUnixSocketPath != 103 {
		t.Fatalf("maxUnixSocketPath = %d, want 103 (macOS sun_path is 104 bytes including the NUL terminator)", maxUnixSocketPath)
	}
	if err := validateEndpointPath(""); err != nil {
		t.Fatalf("empty path rejected: %v", err)
	}
	if err := validateEndpointPath(strings.Repeat("a", 103)); err != nil {
		t.Fatalf("103-byte path rejected: %v", err)
	}
	if err := validateEndpointPath(strings.Repeat("a", 104)); err == nil {
		t.Fatal("104-byte path accepted")
	}
}

// exactUnixSocketPath returns a socket path of exactly length bytes inside a
// fresh directory under /tmp.
func exactUnixSocketPath(t *testing.T, length int) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "rtl")
	if err != nil {
		t.Fatalf("temp dir under /tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	nameLen := length - len(dir) - 1
	if nameLen <= 0 || nameLen > 255 {
		t.Fatalf("temp dir %q leaves no room for a %d-byte socket path", dir, length)
	}
	path := filepath.Join(dir, strings.Repeat("s", nameLen))
	if len(path) != length {
		t.Fatalf("constructed path length = %d, want %d", len(path), length)
	}
	return path
}

func TestStartBindsExactMaxUnixSocketPath(t *testing.T) {
	path := exactUnixSocketPath(t, 103)
	auth := NewAuthority()
	relay, _, err := Start(Config{
		extID:      "ext.exactpath",
		socketPath: path,
		target:     newEchoPipeTarget().dial(),
		auth:       auth,
	})
	if err != nil {
		t.Fatalf("Start at %d-byte path: %v", len(path), err)
	}
	info, err := os.Stat(path)
	if err != nil {
		_ = relay.Close()
		t.Fatalf("stat bound socket: %v", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		_ = relay.Close()
		t.Fatalf("bound path is not a socket: mode=%v", info.Mode())
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		_ = relay.Close()
		t.Fatalf("socket perm = %o, want 0600", perm)
	}
	client, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		_ = relay.Close()
		t.Fatalf("dial exact-limit socket: %v", err)
	}
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		_ = client.Close()
		_ = relay.Close()
		t.Fatal(err)
	}
	if _, err := client.Write([]byte("ok")); err != nil {
		_ = client.Close()
		_ = relay.Close()
		t.Fatalf("client write: %v", err)
	}
	got := make([]byte, 2)
	if _, err := io.ReadFull(client, got); err != nil {
		_ = client.Close()
		_ = relay.Close()
		t.Fatalf("client read: %v", err)
	}
	_ = client.Close()
	if !bytes.Equal(got, []byte("ok")) {
		_ = relay.Close()
		t.Fatalf("echo = %q, want ok", got)
	}
	if err := relay.Close(); err != nil {
		t.Fatalf("relay close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("socket still present after close: %v", err)
	}
}

func TestStartRejectsPathOverUnixLimit(t *testing.T) {
	path := exactUnixSocketPath(t, 104)
	auth := NewAuthority()
	relay, ticket, err := Start(Config{
		extID:      "ext.overpath",
		socketPath: path,
		target:     newEchoPipeTarget().dial(),
		auth:       auth,
	})
	if err == nil {
		_ = relay.Close()
		t.Fatalf("Start at %d-byte path succeeded with ticket %q", len(path), ticket)
	}
	if relay != nil || ticket != "" {
		t.Fatalf("Start returned relay=%v ticket=%q on path error", relay, ticket)
	}
	if !strings.Contains(err.Error(), "exceeds") || !strings.Contains(err.Error(), "103") {
		t.Fatalf("over-limit error = %q, want the 103-byte limit message", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("over-limit path created an endpoint: %v", err)
	}
	if _, ok := auth.ActiveGrant("ext.overpath"); ok {
		t.Fatal("failed Start registered a grant")
	}
}

func TestStartRejectsOverlongSocketPath(t *testing.T) {
	auth := NewAuthority()
	target := newEchoPipeTarget()
	relay, ticket, err := Start(Config{
		extID:      "ext.longpath",
		socketPath: strings.Repeat("p", maxUnixSocketPath+1),
		target:     target.dial(),
		auth:       auth,
	})
	if err == nil {
		_ = relay.Close()
		t.Fatalf("Start with overlong socket path succeeded with ticket %q", ticket)
	}
	if relay != nil || ticket != "" {
		t.Fatalf("Start returned relay=%v ticket=%q on path error", relay, ticket)
	}
	if _, ok := auth.ActiveGrant("ext.longpath"); ok {
		t.Fatal("failed Start registered a grant")
	}
}

// startUnixEchoHost serves an echo endpoint on a Unix socket for DialEndpoint
// tests. Connections are closed when the test ends.
func startUnixEchoHost(t *testing.T, path string) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen host %s: %v", path, err)
	}
	var connsMu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		connsMu.Lock()
		defer connsMu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			connsMu.Lock()
			conns = append(conns, c)
			connsMu.Unlock()
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 512)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						if _, werr := c.Write(buf[:n]); werr != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()
}

func TestDialEndpointRoundTrip(t *testing.T) {
	dir := shortDir(t)
	hostPath := filepath.Join(dir, "host.sock")
	startUnixEchoHost(t, hostPath)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := DialEndpoint(ctx, hostPath)
	if err != nil {
		t.Fatalf("DialEndpoint: %v", err)
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	payload := []byte("relay-endpoint-round-trip")
	if _, err := c.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("echo = %q, want %q", got, payload)
	}

	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if c2, err := DialEndpoint(canceled, hostPath); err == nil {
		_ = c2.Close()
		t.Fatal("DialEndpoint with canceled context succeeded")
	}
	if c3, err := DialEndpoint(ctx, filepath.Join(dir, "missing.sock")); err == nil {
		_ = c3.Close()
		t.Fatal("DialEndpoint to missing socket succeeded")
	}
}

func TestRelayThroughDialEndpointTarget(t *testing.T) {
	dir := shortDir(t)
	hostPath := filepath.Join(dir, "host.sock")
	startUnixEchoHost(t, hostPath)
	sock := filepath.Join(dir, "relay.sock")
	pool := NewPool(4)
	relay, _, err := Start(Config{
		extID:      "ext.dialtarget",
		socketPath: sock,
		target: func(ctx context.Context) (net.Conn, error) {
			return DialEndpoint(ctx, hostPath)
		},
		auth: NewAuthority(),
		pool: pool,
	})
	if err != nil {
		t.Fatalf("Start relay: %v", err)
	}
	defer relay.Close()

	client, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	payload := []byte("through-dial-endpoint")
	if _, err := client.Write(payload); err != nil {
		t.Fatalf("client write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(client, got); err != nil {
		t.Fatalf("client read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("echo = %q, want %q", got, payload)
	}
	if err := relay.Close(); err != nil {
		t.Fatalf("relay close: %v", err)
	}
	if pool.active() != 0 {
		t.Fatalf("pool active after close = %d, want 0", pool.active())
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("relay socket still present after close: %v", err)
	}
	if _, err := os.Stat(hostPath); err != nil {
		t.Fatalf("host socket should stay untouched: %v", err)
	}
}
