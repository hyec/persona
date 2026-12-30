package transcripttext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// noticeFeed is a manager's conversation feed as hasRecoveryNotice reads it: tail items of other kinds, and the
// recovery notice of the owner u1#0 once posted.
type noticeFeed struct {
	posted bool
	fail   bool
	reads  int
	tail   int
}

func (f *noticeFeed) call(_ context.Context, _ assistantwire.HTTPRequest) (assistantwire.HTTPResponse, error) {
	f.reads++
	if f.fail {
		return assistantwire.HTTPResponse{}, errors.New("the manager is away")
	}
	items := make([]assistantwire.FeedItem, 0, f.tail+1)
	for i := range f.tail {
		items = append(items, assistantwire.FeedItem{ID: fmt.Sprintf("msg-%d", i), Conversation: "chat", Kind: "message"})
	}
	if f.posted {
		items = append(items, assistantwire.FeedItem{ID: replyNoticeID("box", "chat", "u1#0"), Conversation: "chat", Kind: assistantwire.FeedNotice})
	}
	raw, _ := json.Marshal(map[string]any{"items": items})
	return assistantwire.HTTPResponse{Status: 200, Body: raw}, nil
}

func placeholderPage() []proto.Item {
	return []proto.Item{
		{ID: "u1#0", Seq: 1, Role: "user", Kind: proto.KindText, Text: "hello"},
		{ID: "a1#0", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "No response requested.", RuntimePlaceholder: true},
	}
}

func TestNoticesKeepASettledNotice(t *testing.T) {
	var n Notices
	feed := &noticeFeed{posted: true}
	for range 3 {
		if got := n.MarkPage(t.Context(), "box", "chat", placeholderPage(), nil, feed.call); got[1].Kind != proto.KindNotice {
			t.Fatalf("placeholder = %+v, want the interrupted notice", got[1])
		}
	}
	if feed.reads != 1 {
		t.Fatalf("feed reads = %d, want 1: a notice once there stays", feed.reads)
	}
}

func TestNoticesForgetAMissingNotice(t *testing.T) {
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	n := Notices{now: func() time.Time { return now }}
	feed := &noticeFeed{}
	read := func() proto.Item { return n.MarkPage(t.Context(), "box", "chat", placeholderPage(), nil, feed.call)[1] }

	read()
	read()
	if feed.reads != 1 {
		t.Fatalf("feed reads = %d, want 1 while the missing notice holds", feed.reads)
	}
	// The manager posts the notice and reports it: the next read asks again and shows it.
	feed.posted = true
	n.Changed()
	if got := read(); got.Kind != proto.KindNotice || feed.reads != 2 {
		t.Fatalf("after Changed: kind %q, reads %d; want the notice from a second read", got.Kind, feed.reads)
	}

	// A notice event lost on the way: the missing notice holds at most noticeMissTTL.
	feed = &noticeFeed{}
	n = Notices{now: func() time.Time { return now }}
	read()
	feed.posted = true
	if got := read(); got.Kind != proto.KindText || feed.reads != 1 {
		t.Fatalf("within the TTL: kind %q, reads %d; want the kept answer", got.Kind, feed.reads)
	}
	now = now.Add(noticeMissTTL)
	if got := read(); got.Kind != proto.KindNotice || feed.reads != 2 {
		t.Fatalf("after the TTL: kind %q, reads %d; want a fresh read", got.Kind, feed.reads)
	}
}

func TestNoticesIgnoreAReadOlderThanChanged(t *testing.T) {
	var n Notices
	feed := &noticeFeed{}
	// The feed is read, then the notice is reported before the answer is kept: that answer must not hold.
	slow := func(ctx context.Context, req assistantwire.HTTPRequest) (assistantwire.HTTPResponse, error) {
		res, err := feed.call(ctx, req)
		n.Changed()
		return res, err
	}
	n.MarkPage(t.Context(), "box", "chat", placeholderPage(), nil, slow)
	feed.posted = true
	if got := n.MarkPage(t.Context(), "box", "chat", placeholderPage(), nil, feed.call); got[1].Kind != proto.KindNotice {
		t.Fatalf("placeholder = %+v, want the notice: the answer read before Changed is stale", got[1])
	}
}

func TestNoticesKeepNoFailure(t *testing.T) {
	var n Notices
	feed := &noticeFeed{fail: true}
	n.MarkPage(t.Context(), "box", "chat", placeholderPage(), nil, feed.call)
	feed.fail, feed.posted = false, true
	if got := n.MarkPage(t.Context(), "box", "chat", placeholderPage(), nil, feed.call); got[1].Kind != proto.KindNotice || feed.reads != 2 {
		t.Fatalf("after a failed read: kind %q, reads %d; want a fresh read", got[1].Kind, feed.reads)
	}
	if got := n.MarkPage(t.Context(), "box", "chat", placeholderPage(), nil, nil); got[1].Kind != proto.KindText {
		t.Fatalf("without a manager: kind %q, want the page as read", got[1].Kind)
	}
}

func TestNoticesStayBounded(t *testing.T) {
	var n Notices
	feed := &noticeFeed{posted: true}
	n.MarkPage(t.Context(), "box", "chat", placeholderPage(), nil, feed.call)
	for i := range keptNotices {
		n.keep(noticeKey{"box", fmt.Sprintf("chat-%d", i), "u1#0", ""}, noticeAnswer{settled: true})
	}
	if len(n.answers) != keptNotices || len(n.order) != keptNotices {
		t.Fatalf("kept %d answers (%d in order), want %d", len(n.answers), len(n.order), keptNotices)
	}
	n.MarkPage(t.Context(), "box", "chat", placeholderPage(), nil, feed.call)
	if feed.reads != 2 {
		t.Fatalf("feed reads = %d, want 2: the oldest answer was dropped", feed.reads)
	}
}

// BenchmarkMarkPagePlaceholder is the hub's recovery check on one read of a latest page that ends on a placeholder,
// against a feed tail of 500 items. feed: every read asks the manager and decodes its tail (before Notices). kept:
// the answer is kept. The bus round trip to the manager, and the manager's own read of its feed, come on top of feed.
func BenchmarkMarkPagePlaceholder(b *testing.B) {
	for _, posted := range []bool{false, true} {
		for _, mode := range []string{"feed", "kept"} {
			b.Run(fmt.Sprintf("%s/notice=%t", mode, posted), func(b *testing.B) {
				feed := &noticeFeed{posted: posted, tail: 499}
				var n Notices
				b.ReportAllocs()
				for b.Loop() {
					if mode == "feed" {
						MarkPage(b.Context(), "box", "chat", placeholderPage(), nil, feed.call)
					} else {
						n.MarkPage(b.Context(), "box", "chat", placeholderPage(), nil, feed.call)
					}
				}
				b.ReportMetric(float64(feed.reads)/float64(b.N), "feed-reads/op")
			})
		}
	}
}
