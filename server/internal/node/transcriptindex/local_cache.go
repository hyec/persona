// Local transcript index owns the parsed file cache and the most recently chosen transcript path for a session.
//
//persona:layer library
package transcriptindex

import (
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/transcript"
)

// LocalCache is the node process's mutable transcript read cache. Its zero value is ready to use.
type LocalCache struct {
	files FileBook
	paths PathBook
}

// Files returns the parsed-transcript book.
func (c *LocalCache) Files() *FileBook { return &c.files }

// Paths returns the transcript-path book.
func (c *LocalCache) Paths() *PathBook { return &c.paths }

// FileBook caches parsed transcript files and LRU access counters.
type FileBook struct {
	mu    sync.Mutex
	files map[string]*transcript.File
	use   map[string]uint64
	tick  uint64
}

// Clear removes all files and access counters.
func (b *FileBook) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.files = map[string]*transcript.File{}
	b.use = map[string]uint64{}
}

// Replace installs a complete initial file set, copying the map.
func (b *FileBook) Replace(files map[string]*transcript.File) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.files = maps.Clone(files)
	b.use = map[string]uint64{}
}

// Get returns a cached file.
func (b *FileBook) Get(id string) *transcript.File {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.files[id]
}

// Put stores a file, replacing any previous entry.
func (b *FileBook) Put(id string, f *transcript.File) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.files == nil {
		b.files = map[string]*transcript.File{}
	}
	b.files[id] = f
}

// Install stores f unless another goroutine installed a file first. It returns the installed file and whether this
// call created the entry.
func (b *FileBook) Install(id string, f *transcript.File) (*transcript.File, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.files == nil {
		b.files = map[string]*transcript.File{}
	}
	if existing := b.files[id]; existing != nil {
		return existing, false
	}
	b.files[id] = f
	return f, true
}

// Touch records an access and returns the new LRU tick.
func (b *FileBook) Touch(id string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.use == nil {
		b.use = map[string]uint64{}
	}
	b.tick++
	b.use[id] = b.tick
	return b.tick
}

// Used returns the last access tick for id.
func (b *FileBook) Used(id string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.use[id]
}

// IDs returns a copy of cached session IDs.
func (b *FileBook) IDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Collect(maps.Keys(b.files))
}

// Count returns the number of cached files.
func (b *FileBook) Count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.files)
}

// ParsedBytes returns the parsed size of a cached file.
func (b *FileBook) ParsedBytes(id string) int64 {
	b.mu.Lock()
	f := b.files[id]
	b.mu.Unlock()
	if f != nil {
		return f.ParsedBytes()
	}
	return 0
}

// Delete removes a file and its access counter.
func (b *FileBook) Delete(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.files, id)
	delete(b.use, id)
}

// PathBook remembers transcript paths and when they were last chosen or reported.
type PathBook struct {
	mu    sync.RWMutex
	paths map[string]string
	at    map[string]time.Time
}

// Snapshot returns a copy of the path map.
func (b *PathBook) Snapshot() map[string]string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return maps.Clone(b.paths)
}

// Count returns the number of remembered paths.
func (b *PathBook) Count() int { b.mu.RLock(); defer b.mu.RUnlock(); return len(b.paths) }

// Path returns a remembered path.
func (b *PathBook) Path(id string) string {
	p, _, _, _ := b.Get(id)
	return p
}

// SetTimestamp records only a timestamp.
func (b *PathBook) SetTimestamp(id string, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.at == nil {
		b.at = map[string]time.Time{}
	}
	b.at[id] = at
}

// Timestamp returns the last chosen time and whether one was recorded.
func (b *PathBook) Timestamp(id string) (time.Time, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	at, ok := b.at[id]
	return at, ok
}

// Get returns a remembered path and its timestamp.
func (b *PathBook) Get(id string) (string, time.Time, bool, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	p, hasPath := b.paths[id]
	at, hasAt := b.at[id]
	return p, at, hasPath, hasAt
}

// Replace installs a complete path set and timestamps, copying both maps.
func (b *PathBook) Replace(paths map[string]string, at map[string]time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.paths = maps.Clone(paths)
	b.at = maps.Clone(at)
}

// SetNow remembers a path at the current time.
func (b *PathBook) SetNow(id, path string) { b.Set(id, path, time.Now()) }

// Clear removes all paths and timestamps.
func (b *PathBook) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.paths = map[string]string{}
	b.at = map[string]time.Time{}
}

// ReplaceTimestamps replaces only the timestamp map.
func (b *PathBook) ReplaceTimestamps(at map[string]time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.at = maps.Clone(at)
}

// Set remembers a path at now.
func (b *PathBook) Set(id, path string, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.paths == nil {
		b.paths = map[string]string{}
	}
	if b.at == nil {
		b.at = map[string]time.Time{}
	}
	b.paths[id] = path
	b.at[id] = now
}

// Delete removes both the path and timestamp.
func (b *PathBook) Delete(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.paths, id)
	delete(b.at, id)
}

// ForgetFresh drops only the timestamp, so a later lookup rechecks an unchanged path.
func (b *PathBook) ForgetFresh(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.at, id)
}
