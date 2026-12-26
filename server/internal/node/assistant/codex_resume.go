package assistant

import (
	"context"
	"time"

	"github.com/nwverse/persona/server/internal/nodeclient"
	"github.com/nwverse/persona/server/internal/proto"
)

// AskResumable routes an approval interaction through askOnce and, when a
// keeper is active, retries transient hub disconnects until ix.ExpiresAt or
// nodeclient.ResumeWait expires. Explicit refusals and dismissals stop
// immediately without retrying. askOnce is called again for every retry, and a
// reconnect hands the conversation to another connection: askOnce must look up
// the connection that owns it on each call, never be one bound before the loop.
func AskResumable(
	ctx context.Context,
	ix proto.Interaction,
	hasKeeper bool,
	askOnce func(context.Context, proto.Interaction) (proto.Resolution, bool, error),
	isDisconnected func(error) bool,
	exited <-chan struct{},
) (proto.Resolution, bool, error) {
	return AskResumableWith(ctx, ix, hasKeeper, nodeclient.ResumeWait, nodeclient.ResumeRetry, time.Now, askOnce, isDisconnected, exited)
}

// AskResumableWith is AskResumable with explicit wait, retry, and clock
// parameters for deterministic unit testing.
func AskResumableWith(
	ctx context.Context,
	ix proto.Interaction,
	hasKeeper bool,
	wait, retry time.Duration,
	nowFn func() time.Time,
	askOnce func(context.Context, proto.Interaction) (proto.Resolution, bool, error),
	isDisconnected func(error) bool,
	exited <-chan struct{},
) (proto.Resolution, bool, error) {
	if !hasKeeper {
		return askOnce(ctx, ix)
	}
	ix.Resumable = true
	ctx, cancel := context.WithDeadline(ctx, ix.ExpiresAt)
	defer cancel()
	var until time.Time
	for {
		if err := ctx.Err(); err != nil {
			return proto.Resolution{}, false, err
		}
		res, ok, err := askOnce(ctx, ix)
		if !isDisconnected(err) {
			return res, ok, err // explicit refusal and dismissal are final
		}
		now := nowFn()
		if until.IsZero() {
			until = now.Add(wait)
		}
		remaining := until.Sub(now)
		if remaining <= 0 {
			return res, false, err
		}
		timer := time.NewTimer(min(retry, remaining))
		select {
		case <-ctx.Done():
			timer.Stop()
			return res, false, ctx.Err()
		case <-exited:
			timer.Stop()
			return res, false, context.Canceled
		case <-timer.C:
		}
	}
}
