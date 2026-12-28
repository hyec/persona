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
	if err := validateEndpointPath(""); err != nil {
		t.Fatalf("empty path rejected: %v", err)
	}
	if err := validateEndpointPath(strings.Repeat("a", maxUnixSocketPath)); err != nil {
		t.Fatalf("path at limit rejected: %v", err)
	}
	if err := validateEndpointPath(strings.Repeat("a", maxUnixSocketPath+1)); err == nil {
		t.Fatal("path one byte over the limit accepted")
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
