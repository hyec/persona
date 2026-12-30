//go:build !node_shard || node_assistant

package node

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestMainAutomaticCompactionPathsRecordOrigin(t *testing.T) {
	for _, path := range []string{"idle release", "unattended delivery"} {
		t.Run(path, func(t *testing.T) {
			n, p, sink := idleCompactFixture(t, func(v *procNow) {
				if path == "idle release" {
					idleAnHour(v)
				}
			})
			history := filepath.Join(t.TempDir(), "history.jsonl")
			writeFile(t, history, "")
			n.localTranscripts.Paths().SetNow(p.ID(), history)
			var done chan error
			if path == "idle release" {
				n.sweepAssistants()
			} else {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				done = make(chan error, 1)
				go func() {
					done <- idleCompactCall(ctx, n, p, idleCompactPolicy, &proto.MessageSource{Kind: proto.SourcePatrol})
				}()
			}
			select {
			case <-sink.compact:
			case <-time.After(3 * time.Second):
				t.Fatal("automatic compaction not sent")
			}
			st, _ := n.state.get(p.ID())
			if len(st.AutomaticCompacts) != 1 {
				t.Fatalf("automatic origin records=%d, want 1", len(st.AutomaticCompacts))
			}
			idleCompactStream(n, p, `{"type":"system","subtype":"compact_boundary","compact_metadata":{"post_tokens":90000}}`)
			idleCompactStream(n, p, `{"type":"result","subtype":"success"}`)
			if done != nil {
				idleCompactAwait(t, done)
			}
		})
	}
}
