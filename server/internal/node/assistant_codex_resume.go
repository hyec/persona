package node

import (
	"context"
	"errors"

	nodeassistant "github.com/nwverse/persona/server/internal/node/assistant"
	"github.com/nwverse/persona/server/internal/proto"
)

// codexApprovalOwner also routes connector confirmations through the current
// connection. Reconnecting an approval never retries the tool being approved.
type codexApprovalOwner struct{}

// askResumable asks each retry through the connection that owns the conversation then: a reconnect adopts it.
func (c *codexConn) askResumable(ctx context.Context, ix proto.Interaction) (proto.Resolution, bool, error) {
	return nodeassistant.AskResumable(ctx, ix, c.n.keeper() != nil, c.askOwner,
		func(err error) bool { return errors.Is(err, errNodeGone) }, c.p.exited)
}
func (c *codexConn) askOwner(ctx context.Context, ix proto.Interaction) (proto.Resolution, bool, error) {
	return c.p.ownerOr(c.n).askOnce(ctx, ix)
}
