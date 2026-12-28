package runtimerelay

import (
	"net"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newTestUnixListener(t *testing.T, path string) net.Listener {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen %s: %v", path, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func dialTestUnix(t *testing.T, path string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", path, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func trackedConnCount(l *boundedListener) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.connections)
}

func TestPoolCapacityAndDefaults(t *testing.T) {
	var nilPool *Pool
	if !nilPool.tryAcquire() {
		t.Fatal("nil pool must admit connections")
	}
	nilPool.release()
	if nilPool.active() != 0 {
		t.Fatalf("nil pool active = %d, want 0", nilPool.active())
	}

	for _, capacity := range []int{0, -1} {
		p := NewPool(capacity)
		if cap(p.slots) != GlobalConns {
			t.Fatalf("NewPool(%d) capacity = %d, want %d", capacity, cap(p.slots), GlobalConns)
		}
		if p.active() != 0 {
			t.Fatalf("NewPool(%d) active = %d, want 0", capacity, p.active())
		}
	}

	p := NewPool(3)
	for i := 0; i < 3; i++ {
		if !p.tryAcquire() {
			t.Fatalf("acquire %d within capacity failed", i)
		}
	}
	if p.tryAcquire() {
		t.Fatal("acquire beyond capacity succeeded")
	}
	if p.active() != 3 {
		t.Fatalf("active = %d, want 3", p.active())
	}
	p.release()
	if p.active() != 2 {
		t.Fatalf("active after release = %d, want 2", p.active())
	}
	if !p.tryAcquire() {
		t.Fatal("acquire after release failed")
	}
	for i := 0; i < 3; i++ {
		p.release()
	}
	if p.active() != 0 {
		t.Fatalf("active after draining = %d, want 0", p.active())
	}
}

func TestPoolConcurrentAcquireRelease(t *testing.T) {
	const capacity = 4
	p := NewPool(capacity)
	var held atomic.Int64
	const workers = 16
	const iters = 120
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				if p.tryAcquire() {
					if n := held.Add(1); n > capacity {
						t.Errorf("held slots = %d, over capacity %d", n, capacity)
					}
					runtime.Gosched()
					held.Add(-1)
					p.release()
				}
			}
		}()
	}
	wg.Wait()
	if p.active() != 0 {
		t.Fatalf("active after stress = %d, want 0", p.active())
	}
	if held.Load() != 0 {
		t.Fatalf("held after stress = %d, want 0", held.Load())
	}
}

func TestBoundedListenerAdmitsAndReleasesWithinBounds(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "b.sock")
	ln := newTestUnixListener(t, path)
	pool := NewPool(8)
	bl := newBoundedListener(ln, pool, 2)
	defer bl.Close()

	dialTestUnix(t, path)
	a1, err := bl.Accept()
	if err != nil {
		t.Fatalf("first accept: %v", err)
	}
	if _, ok := a1.(*relayConn); !ok {
		t.Fatalf("accept returned %T, want *relayConn", a1)
	}
	dialTestUnix(t, path)
	a2, err := bl.Accept()
	if err != nil {
		t.Fatalf("second accept: %v", err)
	}
	if pool.active() != 2 || trackedConnCount(bl) != 2 {
		t.Fatalf("after two admits active=%d tracked=%d, want 2/2", pool.active(), trackedConnCount(bl))
	}

	if err := a1.Close(); err != nil {
		t.Fatalf("close admitted conn: %v", err)
	}
	if pool.active() != 1 || trackedConnCount(bl) != 1 {
		t.Fatalf("after one close active=%d tracked=%d, want 1/1", pool.active(), trackedConnCount(bl))
	}
	// A second Close must not release the global slot again.
	if err := a1.Close(); err != nil {
		t.Fatalf("second close admitted conn: %v", err)
	}
	if pool.active() != 1 {
		t.Fatalf("double close changed active to %d, want 1", pool.active())
	}

	dialTestUnix(t, path)
	a3, err := bl.Accept()
	if err != nil {
		t.Fatalf("accept after release: %v", err)
	}
	if pool.active() != 2 || trackedConnCount(bl) != 2 {
		t.Fatalf("after re-admit active=%d tracked=%d, want 2/2", pool.active(), trackedConnCount(bl))
	}
	if err := a2.Close(); err != nil {
		t.Fatalf("close second admitted conn: %v", err)
	}
	if err := a3.Close(); err != nil {
		t.Fatalf("close third admitted conn: %v", err)
	}
	if pool.active() != 0 || trackedConnCount(bl) != 0 {
		t.Fatalf("after closing all active=%d tracked=%d, want 0/0", pool.active(), trackedConnCount(bl))
	}
}

func TestBoundedListenerRejectsOverPerCapWithoutLeakingSlot(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "cap.sock")
	ln := newTestUnixListener(t, path)
	pool := NewPool(8)
	bl := newBoundedListener(ln, pool, 2)

	dialTestUnix(t, path)
	a1, err := bl.Accept()
	if err != nil {
		t.Fatalf("first accept: %v", err)
	}
	dialTestUnix(t, path)
	a2, err := bl.Accept()
	if err != nil {
		t.Fatalf("second accept: %v", err)
	}
	if pool.active() != 2 {
		t.Fatalf("active = %d, want 2", pool.active())
	}

	extra := dialTestUnix(t, path)
	acceptErr := make(chan error, 1)
	go func() {
		_, err := bl.Accept()
		acceptErr <- err
	}()
	_ = extra.SetReadDeadline(time.Now().Add(3 * time.Second))
	if n, err := extra.Read(make([]byte, 1)); err == nil || n > 0 {
		t.Fatalf("over-cap connection was not closed: n=%d err=%v", n, err)
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("timed out waiting for over-cap connection to be closed")
	}
	if pool.active() != 2 || trackedConnCount(bl) != 2 {
		t.Fatalf("rejected connection leaked a slot: active=%d tracked=%d, want 2/2", pool.active(), trackedConnCount(bl))
	}

	if err := bl.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	select {
	case err := <-acceptErr:
		if err == nil {
			t.Fatal("Accept after Close must return an error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Accept did not return after Close")
	}
	if pool.active() != 0 || trackedConnCount(bl) != 0 {
		t.Fatalf("after Close active=%d tracked=%d, want 0/0", pool.active(), trackedConnCount(bl))
	}
	_ = a1.Close()
	_ = a2.Close()
}

func TestBoundedListenerRejectsOverGlobalCapWithoutLeakingSlot(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "global.sock")
	ln := newTestUnixListener(t, path)
	pool := NewPool(1)
	bl := newBoundedListener(ln, pool, 4)

	dialTestUnix(t, path)
	a1, err := bl.Accept()
	if err != nil {
		t.Fatalf("first accept: %v", err)
	}
	if pool.active() != 1 {
		t.Fatalf("active = %d, want 1", pool.active())
	}

	extra := dialTestUnix(t, path)
	acceptErr := make(chan error, 1)
	go func() {
		_, err := bl.Accept()
		acceptErr <- err
	}()
	_ = extra.SetReadDeadline(time.Now().Add(3 * time.Second))
	if n, err := extra.Read(make([]byte, 1)); err == nil || n > 0 {
		t.Fatalf("over-global connection was not closed: n=%d err=%v", n, err)
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("timed out waiting for over-global connection to be closed")
	}
	if pool.active() != 1 || trackedConnCount(bl) != 1 {
		t.Fatalf("rejected connection changed active=%d tracked=%d, want 1/1", pool.active(), trackedConnCount(bl))
	}

	if err := bl.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	select {
	case err := <-acceptErr:
		if err == nil {
			t.Fatal("Accept after Close must return an error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Accept did not return after Close")
	}
	if pool.active() != 0 {
		t.Fatalf("active after Close = %d, want 0", pool.active())
	}
	_ = a1.Close()
}

func TestBoundedListenerCloseClosesAdmittedAndIsIdempotent(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "close.sock")
	ln := newTestUnixListener(t, path)
	pool := NewPool(4)
	bl := newBoundedListener(ln, pool, 4)

	admitted := make([]net.Conn, 0, 3)
	for i := 0; i < 3; i++ {
		dialTestUnix(t, path)
		c, err := bl.Accept()
		if err != nil {
			t.Fatalf("accept %d: %v", i, err)
		}
		admitted = append(admitted, c)
	}
	if pool.active() != 3 || trackedConnCount(bl) != 3 {
		t.Fatalf("before close active=%d tracked=%d, want 3/3", pool.active(), trackedConnCount(bl))
	}

	if err := bl.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := bl.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if pool.active() != 0 || trackedConnCount(bl) != 0 {
		t.Fatalf("after close active=%d tracked=%d, want 0/0", pool.active(), trackedConnCount(bl))
	}
	for i, c := range admitted {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if n, err := c.Read(make([]byte, 1)); err == nil || n > 0 {
			t.Fatalf("admitted conn %d still open after Close: n=%d err=%v", i, n, err)
		} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Fatalf("timed out waiting for admitted conn %d to close", i)
		}
	}
	if _, err := bl.Accept(); err == nil {
		t.Fatal("Accept after Close must fail")
	}
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		_ = c.Close()
		t.Fatal("dial after listener Close must fail")
	}
}

func TestBoundedListenerDefaultsToPerPluginConns(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "default.sock")
	ln := newTestUnixListener(t, path)
	bl := newBoundedListener(ln, nil, 0)
	defer bl.Close()
	if bl.perCap != PerPluginConns {
		t.Fatalf("default perCap = %d, want %d", bl.perCap, PerPluginConns)
	}
	dialTestUnix(t, path)
	c, err := bl.Accept()
	if err != nil {
		t.Fatalf("accept with nil pool: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close admitted conn: %v", err)
	}
	if trackedConnCount(bl) != 0 {
		t.Fatalf("tracked = %d, want 0", trackedConnCount(bl))
	}
}

func TestRelayConnConcurrentCloseReleasesSlotOnce(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "once.sock")
	ln := newTestUnixListener(t, path)
	pool := NewPool(2)
	bl := newBoundedListener(ln, pool, 4)
	defer bl.Close()

	dialTestUnix(t, path)
	a1, err := bl.Accept()
	if err != nil {
		t.Fatalf("first accept: %v", err)
	}
	dialTestUnix(t, path)
	a2, err := bl.Accept()
	if err != nil {
		t.Fatalf("second accept: %v", err)
	}
	if pool.active() != 2 {
		t.Fatalf("active = %d, want 2", pool.active())
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = a1.Close()
		}()
	}
	wg.Wait()
	if pool.active() != 1 {
		t.Fatalf("concurrent close released slot more than once: active=%d, want 1", pool.active())
	}
	if err := a2.Close(); err != nil {
		t.Fatalf("close second conn: %v", err)
	}
	if pool.active() != 0 {
		t.Fatalf("active after closing both = %d, want 0", pool.active())
	}
}
