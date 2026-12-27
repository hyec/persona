package channelroute

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/channel"
	"github.com/nwverse/persona/server/internal/rpc"
)

// ChannelsCall calls a method of the hub's channels app.
type ChannelsCall func(ctx context.Context, method string, params, result any) error

// editTimeout bounds one channels.edit with the hub's retries, as a send is bounded.
const editTimeout = 30 * time.Second

// SendCard sends text with ask's buttons under its last piece and answers that piece's message id. channel.ErrNoButtons
// says that the chat app took no buttons and nothing was sent.
func SendCard(ctx context.Context, call ChannelsCall, view channel.View, ref, text, replyTo string, ask *wire.ChannelAsk) (string, error) {
	pieces := channel.Split(text, view.Capabilities.MaxText)
	for index, piece := range pieces {
		p := channel.SendParams{Ref: ref, Text: piece, Kind: channel.OutAsk, ReplyTo: replyTo}
		if index == len(pieces)-1 {
			p.Ask = ask
			sent, err := sendOne(ctx, call, view.ID, p)
			return sent.MessageID, err
		}
		p.Ref = fmt.Sprintf("%s#%d", ref, index)
		if _, err := sendOne(ctx, call, view.ID, p); err != nil {
			return "", err
		}
	}
	return "", channel.ErrNoButtons
}

func sendOne(ctx context.Context, call ChannelsCall, id string, p channel.SendParams) (sent channel.SendResult, err error) {
	err = call(ctx, assistantwire.ChannelsSend, struct {
		Channel string `json:"channel"`
		channel.SendParams
	}{id, p}, &sent)
	if re := (*rpc.Error)(nil); errors.As(err, &re) && re.Code == assistantwire.CodeNoButtons {
		err = channel.ErrNoButtons
	}
	return sent, err
}

// EditCard replaces the text of message messageID in channel id and takes its buttons off, logging a failure (never the
// text).
func EditCard(call ChannelsCall, logf func(string, ...any), id, messageID, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), editTimeout)
	defer cancel()
	if err := call(ctx, assistantwire.ChannelsEdit, map[string]any{"channel": id, "message_id": messageID, "text": text}, nil); err != nil {
		logf("channels: %s: edit: %v", id, err)
	}
}
