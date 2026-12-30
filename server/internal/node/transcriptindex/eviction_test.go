package transcriptindex

import (
	"fmt"
	"testing"

	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/transcript"
)

func evictIdle(b *FileBook, idle []string, limit int) {
	drop := nodekit.IdleTranscriptsToDrop(idle, b.Count()-len(idle), limit, b.Used, b.ParsedBytes)
	for _, id := range drop {
		b.Delete(id)
	}
}

func TestFileBookEvictionOrder(t *testing.T) {
	const (
		maxFiles  = 48
		liveCount = 3
		extra     = 10
	)
	id := func(i int) string { return fmt.Sprintf("%032d", i) }
	var b FileBook
	total := maxFiles + extra
	for i := 0; i < total; i++ {
		b.Put(id(i), &transcript.File{})
		b.Touch(id(i))
	}
	idle := make([]string, 0, total-liveCount)
	for i := liveCount; i < total; i++ {
		idle = append(idle, id(i))
	}
	evictIdle(&b, idle, maxFiles)

	if b.Count() != maxFiles {
		t.Fatalf("kept %d files, want %d", b.Count(), maxFiles)
	}
	for i := 0; i < liveCount; i++ {
		if b.Get(id(i)) == nil {
			t.Fatalf("live session %s was evicted", id(i))
		}
	}
	if b.Get(id(liveCount)) != nil {
		t.Fatalf("exited session %s was not evicted", id(liveCount))
	}
	for i := liveCount + 1; i < liveCount+extra; i++ {
		if b.Get(id(i)) != nil {
			t.Fatalf("old offline session %s was not evicted", id(i))
		}
	}
	for i := liveCount + extra; i < total; i++ {
		if b.Get(id(i)) == nil {
			t.Fatalf("recent offline session %s was evicted", id(i))
		}
	}
}

func TestFileBookEvictionKeepsRestBesideAllLive(t *testing.T) {
	const maxFiles = 48
	id := func(i int) string { return fmt.Sprintf("%032d", i) }
	var b FileBook
	liveTotal := maxFiles + 2
	for i := 0; i < liveTotal; i++ {
		b.Put(id(1000+i), &transcript.File{})
		b.Touch(id(1000 + i))
	}
	b.Put(id(2000), &transcript.File{})
	b.Touch(id(2000))
	evictIdle(&b, []string{id(2000)}, maxFiles)
	if b.Count() != liveTotal+1 || b.Get(id(2000)) == nil {
		t.Fatalf("count=%d rest=%v, want %d and the rest file", b.Count(), b.Get(id(2000)) != nil, liveTotal+1)
	}
}
