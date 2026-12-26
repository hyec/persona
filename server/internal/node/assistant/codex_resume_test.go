package assistant

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestAskResumableDirectWithoutKeeper(t *testing.T) {
	called := 0
	var sawResumable bool
	ix := proto.Interaction{ID: "ix-1", ExpiresAt: time.Now().Add(time.Minute)}
	res, ok, err := AskResumableWith(
		context.Background(), ix, false, time.Second, time.Millisecond, time.Now,
		func(_ context.Context, got proto.Interaction) (proto.Resolution, bool, error) {
			called++
			sawResumable = got.Resumable
			return proto.Resolution{Action: "allow"}, true, nil
		},
		func(error) bool { return false },
		make(chan struct{}),
	)
	if err != nil || !ok || res.Action != "allow" || called != 1 || sawResumable {
		t.Fatalf("no-keeper ask = (%+v, %v, %v) called=%d resumable=%v", res, ok, err, called, sawResumable)
	}
}

func TestAskResumableRetriesDisconnectAndStopsOnFinalError(t *testing.T) {
	errGone := errors.New("node gone")
	errDenied := errors.New("explicit refusal")

	t.Run("recovers after transient disconnects", func(t *testing.T) {
		attempts := 0
		ix := proto.Interaction{ID: "ix-2", ExpiresAt: time.Now().Add(time.Minute)}
		res, ok, err := AskResumableWith(
			context.Background(), ix, true, time.Second, time.Millisecond, time.Now,
			func(_ context.Context, got proto.Interaction) (proto.Resolution, bool, error) {
				if !got.Resumable {
					t.Error("expected Resumable=true with keeper")
				}
				attempts++
				if attempts < 3 {
					return proto.Resolution{}, false, errGone
				}
				return proto.Resolution{Action: "allow"}, true, nil
			},
			func(err error) bool { return errors.Is(err, errGone) },
			make(chan struct{}),
		)
		if err != nil || !ok || res.Action != "allow" || attempts != 3 {
			t.Fatalf("got (%+v, %v, %v) attempts=%d, want allow in 3 attempts", res, ok, err, attempts)
		}
	})

	t.Run("explicit refusal is final without retry", func(t *testing.T) {
		attempts := 0
		ix := proto.Interaction{ID: "ix-3", ExpiresAt: time.Now().Add(time.Minute)}
		_, ok, err := AskResumableWith(
			context.Background(), ix, true, time.Second, time.Millisecond, time.Now,
			func(context.Context, proto.Interaction) (proto.Resolution, bool, error) {
				attempts++
				return proto.Resolution{}, false, errDenied
			},
			func(err error) bool { return errors.Is(err, errGone) },
			make(chan struct{}),
		)
		if !errors.Is(err, errDenied) || ok || attempts != 1 {
			t.Fatalf("got (ok=%v, err=%v) attempts=%d, want 1 attempt with errDenied", ok, err, attempts)
		}
	})

	t.Run("expires after resume wait budget", func(t *testing.T) {
		now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		calls := 0
		ix := proto.Interaction{ID: "ix-4", ExpiresAt: time.Now().Add(time.Minute)}
		_, ok, err := AskResumableWith(
			context.Background(), ix, true, 5*time.Millisecond, time.Millisecond,
			func() time.Time {
				now = now.Add(3 * time.Millisecond)
				return now
			},
			func(context.Context, proto.Interaction) (proto.Resolution, bool, error) {
				calls++
				return proto.Resolution{}, false, errGone
			},
			func(err error) bool { return errors.Is(err, errGone) },
			make(chan struct{}),
		)
		if !errors.Is(err, errGone) || ok || calls < 2 {
			t.Fatalf("got (ok=%v, err=%v) calls=%d, want errGone after wait budget", ok, err, calls)
		}
	})

	t.Run("process exit cancels retry wait", func(t *testing.T) {
		exited := make(chan struct{})
		ix := proto.Interaction{ID: "ix-5", ExpiresAt: time.Now().Add(time.Minute)}
		_, ok, err := AskResumableWith(
			context.Background(), ix, true, time.Minute, time.Minute, time.Now,
			func(context.Context, proto.Interaction) (proto.Resolution, bool, error) {
				close(exited)
				return proto.Resolution{}, false, errGone
			},
			func(err error) bool { return errors.Is(err, errGone) },
			exited,
		)
		if !errors.Is(err, context.Canceled) || ok {
			t.Fatalf("got (ok=%v, err=%v), want context.Canceled", ok, err)
		}
	})
}

// A reconnect hands the conversation to another connection while the approval waits: the retry after the disconnect
// must go through the connection that owns the conversation then, not the one that owned it when the ask began.
func TestAskResumableRetryReachesTheConnectionThatOwnsItNow(t *testing.T) {
	errGone := errors.New("node gone")
	owner := "first"
	asked := map[string]int{}
	askThrough := func(conn string) (proto.Resolution, bool, error) {
		asked[conn]++
		if conn == "first" {
			owner = "second" // the hub connection dropped; the keeper adopts the conversation on the new one
			return proto.Resolution{}, false, errGone
		}
		return proto.Resolution{Action: "allow"}, true, nil
	}
	ix := proto.Interaction{ID: "ix-owner", ExpiresAt: time.Now().Add(time.Minute)}
	res, ok, err := AskResumableWith(
		context.Background(), ix, true, time.Second, time.Millisecond, time.Now,
		func(context.Context, proto.Interaction) (proto.Resolution, bool, error) { return askThrough(owner) },
		func(err error) bool { return errors.Is(err, errGone) },
		make(chan struct{}),
	)
	if err != nil || !ok || res.Action != "allow" || asked["first"] != 1 || asked["second"] != 1 {
		t.Fatalf("ask = (%+v, %v, %v), asked %v: the retry must reach the connection that owns the conversation now", res, ok, err, asked)
	}
}
