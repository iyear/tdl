package chat

import (
	"context"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/require"
)

type dialogsInvoker struct {
	requests []*tg.MessagesGetDialogsRequest
	replies  []*tg.MessagesDialogsSlice
}

func (d *dialogsInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	d.requests = append(d.requests, input.(*tg.MessagesGetDialogsRequest))
	box := output.(*tg.MessagesDialogsBox)
	box.Dialogs = d.replies[len(d.requests)-1]
	return nil
}

func channelDialog(id int64, topMessage int) (*tg.Dialog, *tg.Message) {
	return &tg.Dialog{Peer: &tg.PeerChannel{ChannelID: id}, TopMessage: topMessage},
		&tg.Message{ID: topMessage, PeerID: &tg.PeerChannel{ChannelID: id}, Date: 1000 + topMessage}
}

func TestFetchDialogsContinuesPastForbiddenChannel(t *testing.T) {
	const forbiddenID, forbiddenHash = int64(100), int64(4242)

	first := &tg.MessagesDialogsSlice{}
	for id := int64(1); id <= 100; id++ {
		d, m := channelDialog(id, int(id))
		first.Dialogs = append(first.Dialogs, d)
		first.Messages = append(first.Messages, m)
		if id == forbiddenID {
			first.Chats = append(first.Chats, &tg.ChannelForbidden{ID: id, AccessHash: forbiddenHash})
		} else {
			first.Chats = append(first.Chats, &tg.Channel{ID: id, AccessHash: id})
		}
	}

	d, m := channelDialog(101, 101)
	second := &tg.MessagesDialogsSlice{
		Dialogs:  []tg.DialogClass{d},
		Messages: []tg.MessageClass{m},
		Chats:    []tg.ChatClass{&tg.Channel{ID: 101, AccessHash: 101}},
	}

	inv := &dialogsInvoker{replies: []*tg.MessagesDialogsSlice{first, second}}
	elems, skipped := fetchDialogsWithErrorHandling(context.Background(), tg.NewClient(inv))

	require.Len(t, inv.requests, 2, "pagination must continue after the forbidden channel")
	require.Equal(t, &tg.InputPeerChannel{ChannelID: forbiddenID, AccessHash: forbiddenHash}, inv.requests[1].OffsetPeer)
	require.Equal(t, 1, skipped)
	require.Len(t, elems, 100)
}

func TestMessageKeySeparatesChannels(t *testing.T) {
	require.NotEqual(t,
		newMessageKey(&tg.PeerChannel{ChannelID: 1}, 7),
		newMessageKey(&tg.PeerChannel{ChannelID: 2}, 7))
	require.Equal(t,
		newMessageKey(&tg.PeerUser{UserID: 1}, 7),
		newMessageKey(&tg.PeerChat{ChatID: 2}, 7))
}
