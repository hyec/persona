package transcriptindex

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/transcript"
)

func TestPathBookTimestampLifecycle(t *testing.T) {
	now := time.Now()
	var b PathBook
	b.Set("s1", "/tmp/s1.jsonl", now)
	if got, at, hasPath, hasAt := b.Get("s1"); !hasPath || !hasAt || got != "/tmp/s1.jsonl" || !at.Equal(now) {
		t.Fatalf("Get = %q %v %v %v", got, at, hasPath, hasAt)
	}
	if at, ok := b.Timestamp("s1"); !ok || !at.Equal(now) {
		t.Fatalf("Timestamp = %v %v", at, ok)
	}
	b.ForgetFresh("s1")
	if _, ok := b.Timestamp("s1"); ok {
		t.Fatal("timestamp was not forgotten")
	}
	if b.Path("s1") != "/tmp/s1.jsonl" {
		t.Fatal("path should remain after forgetting freshness")
	}
	b.Delete("s1")
	if b.Path("s1") != "" {
		t.Fatal("path was not deleted")
	}
}

func TestFileBookInstallAndTouch(t *testing.T) {
	f := &transcript.File{}
	var b FileBook
	installed, created := b.Install("s1", f)
	if !created || installed != f || b.Count() != 1 {
		t.Fatalf("install = %v %v count=%d", installed != f, created, b.Count())
	}
	tick := b.Touch("s1")
	if got := b.Used("s1"); got != tick {
		t.Fatalf("used tick = %d, want %d", got, tick)
	}
	b.Delete("s1")
	if b.Count() != 0 || b.Used("s1") != 0 {
		t.Fatal("delete did not remove file and usage")
	}
}
