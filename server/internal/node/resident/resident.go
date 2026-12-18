// Package resident is the process-long (L1) kernel of a `personad node --attach`
// process. A Node (internal/node root package) is one logical hub connection
// (L2): it is replaced on every reconnect, while this kernel and the state it
// owns outlive the connection.
//
// W6-1 introduces only the structural skeleton and the thin connection seam. It
// changes no handoff timing, no assistantProc.owner semantics and no lock order.
// The concrete conversation tables and the hot-upgrade globals still live in the
// node root package; the generic containers here are the strongly typed,
// node-free primitives the root assembly binds them to. W6-2/W6-5 move the
// authorities and remove the package-level handles.
//
// Lock-order contract (unchanged by W6-1; every compound section must still take
// locks in this order):
//
//	Node.mu -> assistantKeeper.mu -> assistantrecovery.Registry.mu
//	Output.Order.mu -> Node.mu
//	Node.mu -> state.mu
//	titleMu -> switchShare.mu
//
// The kernel's own mutex guards only its slot container; it is never held while
// calling back into the node root package, so it introduces no new edge in the
// order above.
//
//persona:layer application
package resident

import (
	"sync"

	"github.com/nwverse/persona/server/internal/sessionexec"
)

// Resident is the process-long kernel aggregate. Its fields are unexported: the
// kernel is assembled by the node root package through New and bound through
// typed accessors, so the shape stays a closed application boundary.
type Resident struct {
	// directory is the process-long execution directory shared by every Node
	// generation (sessionexec.Directory).
	directory *sessionexec.Directory

	// mu guards the kernel's own slots. W6-1 reserves it for the generic
	// Handle/Table containers; no node-root lock is taken while holding it.
	mu sync.RWMutex
}

// New builds the kernel with its process-long execution directory. The
// directory is constructed here rather than by the caller so every assembly
// path shares the same L1 instance.
func New() *Resident {
	return &Resident{directory: sessionexec.NewDirectory()}
}

// Directory returns the process-long execution directory.
func (r *Resident) Directory() *sessionexec.Directory {
	if r == nil {
		return sessionexec.NewDirectory()
	}
	return r.directory
}

// Handle is a concurrency-safe, injectable instance slot. It is the transitional
// container for the process-wide tables the node root package still declares as
// package-level defaults: the default instance keeps every existing call site
// unchanged, while assembly and tests may bind an isolated replacement through
// Set. A Handle is safe for concurrent Get/Set use.
type Handle[T any] struct {
	mu  sync.RWMutex
	cur T
}

// NewHandle returns a slot holding def.
func NewHandle[T any](def T) *Handle[T] {
	return &Handle[T]{cur: def}
}

// Get returns the current instance.
func (h *Handle[T]) Get() T {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.cur
}

// Set replaces the current instance and returns the previous one. It is the
// explicit injection/isolation seam used by assembly and tests.
func (h *Handle[T]) Set(next T) (previous T) {
	h.mu.Lock()
	defer h.mu.Unlock()
	previous = h.cur
	h.cur = next
	return previous
}

// Table is the mutex-guarded generic map skeleton for the future resident
// session table. W6-1 ships the container and its concurrency contract only; the
// node root package keeps the authoritative conversation table until W6-2.
type Table[K comparable, V any] struct {
	mu sync.RWMutex
	m  map[K]V
}

// NewTable returns an empty table.
func NewTable[K comparable, V any]() *Table[K, V] {
	return &Table[K, V]{m: map[K]V{}}
}

// Load returns the value for key.
func (t *Table[K, V]) Load(key K) (V, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	v, ok := t.m[key]
	return v, ok
}

// Store sets key to value.
func (t *Table[K, V]) Store(key K, value V) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.m[key] = value
}

// Delete removes key.
func (t *Table[K, V]) Delete(key K) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.m, key)
}

// Len returns the number of entries.
func (t *Table[K, V]) Len() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.m)
}

// Range visits every entry; it stops early when fn returns false. The callback
// runs under the read lock, so it must not call back into the table.
func (t *Table[K, V]) Range(fn func(K, V) bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for k, v := range t.m {
		if !fn(k, v) {
			return
		}
	}
}
