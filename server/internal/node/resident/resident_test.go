package resident

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestResidentNewSharesDirectory(t *testing.T) {
	r := New()
	if r == nil || r.Directory() == nil {
		t.Fatal("New must build a resident with a directory")
	}
	if r.Directory() != r.Directory() {
		t.Fatal("Directory must be the stable process-long instance")
	}
	var nilR *Resident
	if nilR.Directory() == nil {
		t.Fatal("nil Resident accessor must still yield a usable directory")
	}
}

func TestHandleBindingAndIsolation(t *testing.T) {
	def := &slot{name: "default"}
	h := NewHandle(def)
	if got := h.Get(); got != def {
		t.Fatal("Get must return the default instance")
	}

	isolated := &slot{name: "isolated"}
	old := h.Set(isolated)
	if old != def {
		t.Fatal("Set must return the previous instance")
	}
	if got := h.Get(); got != isolated {
		t.Fatal("Get must return the injected instance")
	}

	// A second handle is independent: injecting into one must not move the other.
	other := NewHandle(def)
	if other.Get() != def {
		t.Fatal("handles must isolate their current instances")
	}
}

type slot struct{ name string }

func TestHandleConcurrentGetSet(t *testing.T) {
	h := NewHandle(&slot{name: "a"})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 2000 {
				_ = h.Get()
			}
		}()
		go func() {
			defer wg.Done()
			for range 2000 {
				h.Set(&slot{name: "b"})
				h.Set(&slot{name: "a"})
			}
		}()
	}
	wg.Wait()
}

func TestTableLifecycleAndRange(t *testing.T) {
	tb := NewTable[string, int]()
	if tb.Len() != 0 {
		t.Fatal("new table must be empty")
	}
	tb.Store("a", 1)
	tb.Store("b", 2)
	if v, ok := tb.Load("a"); !ok || v != 1 {
		t.Fatalf("Load a = %d,%v", v, ok)
	}
	if _, ok := tb.Load("missing"); ok {
		t.Fatal("missing key must report absent")
	}
	if tb.Len() != 2 {
		t.Fatalf("Len = %d, want 2", tb.Len())
	}
	var seen []string
	tb.Range(func(k string, _ int) bool { seen = append(seen, k); return true })
	if len(seen) != 2 {
		t.Fatalf("Range visited %d entries", len(seen))
	}
	tb.Delete("a")
	if _, ok := tb.Load("a"); ok {
		t.Fatal("Delete must remove the key")
	}
}

func TestTableRangeStopsEarly(t *testing.T) {
	tb := NewTable[int, int]()
	for i := range 10 {
		tb.Store(i, i)
	}
	count := 0
	tb.Range(func(_, _ int) bool { count++; return count < 3 })
	if count != 3 {
		t.Fatalf("Range must stop after false, visited %d", count)
	}
}

func TestTableConcurrentAccess(t *testing.T) {
	tb := NewTable[int, int]()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := range 2000 {
				k := g*10000 + i
				tb.Store(k, i)
				_, _ = tb.Load(k)
				if i%7 == 0 {
					tb.Delete(k)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestRecordStoreDedupeAndForget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rec.json")
	rs := NewRecordStore()

	// First write persists.
	if err := rs.Write("c1", path, []byte("one"), nil); err != nil {
		t.Fatal(err)
	}
	// The extracted helper writes the same bytes atomically.
	if err := WritePrivateFile(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	// Identical bytes are suppressed by the store (no error).
	if err := rs.Write("c1", path, []byte("one"), nil); err != nil {
		t.Fatal(err)
	}
	// Changed bytes persist.
	if err := rs.Write("c1", path, []byte("two"), nil); err != nil {
		t.Fatal(err)
	}
	// Forget allows the same bytes to be written again.
	rs.Forget("c1")
	if err := rs.Write("c1", path, []byte("two"), nil); err != nil {
		t.Fatal(err)
	}
}

func TestRecordStoreStillFalseSkipsWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rec.json")
	rs := NewRecordStore()
	// still()==false must return nil and must not create the file or remember.
	if err := rs.Write("c", path, []byte("x"), func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("still=false must not write, stat err=%v", err)
	}
}

func TestRecordStoreClearResetsThrottle(t *testing.T) {
	dir := t.TempDir()
	rs := NewRecordStore()
	path := filepath.Join(dir, "a", "rec.json")
	if err := rs.Write("c", path, []byte("x"), nil); err != nil {
		t.Fatal(err)
	}
	rs.Clear()
	if got := rs.written["c"]; got != nil {
		t.Fatal("Clear must drop remembered bytes")
	}
}

func TestRecordStoreConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	rs := NewRecordStore()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := range 500 {
				key := string(rune('a' + g%26))
				path := filepath.Join(dir, key+".json")
				_ = rs.Write(key, path, []byte{byte(i)}, nil)
			}
		}(g)
	}
	wg.Wait()
}

func TestRecordStoreRetireDropsKeysAndRunsRemove(t *testing.T) {
	rs := NewRecordStore()
	rs.written["c"] = []byte("x")
	rs.written["companion:c"] = []byte("y")
	removed := 0
	rs.Retire([]string{"c", "companion:c"}, func() {
		removed += 1
		// The callback runs under the same lock, so the entries are already gone.
		if len(rs.written) != 0 {
			t.Fatalf("Retire must delete before remove, got %d", len(rs.written))
		}
	})
	if removed != 1 {
		t.Fatalf("remove callback ran %d times, want 1", removed)
	}
	if len(rs.written) != 0 {
		t.Fatalf("Retire must drop all keys, got %d", len(rs.written))
	}
}
