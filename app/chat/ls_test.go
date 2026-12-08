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
	reply := len(d.requests) - 1
	if reply >= len(d.replies) {
		reply = len(d.replies) - 1 // keep answering with the last page
	}
	box.Dialogs = d.replies[reply]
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
		// the forbidden channel's top message is unreadable, so it is not in
		// the batch: the offset must come from the last dialog that has one
		if id != forbiddenID {
			first.Messages = append(first.Messages, m)
		}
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
		Chats:    []tg.ChatClass{&tg.ChannelForbidden{ID: 101, AccessHash: 101}},
	}

	inv := &dialogsInvoker{replies: []*tg.MessagesDialogsSlice{first, second}}
	elems, skipped := fetchDialogsWithErrorHandling(context.Background(), tg.NewClient(inv))

	require.Len(t, inv.requests, 2, "pagination must continue after the forbidden channel")
	// the forbidden channel has no top message in the batch, so the offset
	// comes from the previous dialog (channel 99), never a zero date
	require.NotZero(t, inv.requests[1].OffsetDate)
	require.Equal(t, &tg.InputPeerChannel{ChannelID: 99, AccessHash: 99}, inv.requests[1].OffsetPeer)
	// the last page only has a forbidden channel: the short page ends
	// pagination quietly, without a false "list may be incomplete" warning
	require.Equal(t, 2, skipped)
	require.Len(t, elems, 99)
}

func TestFetchDialogsOffsetsFromForbiddenChannel(t *testing.T) {
	const forbiddenID, forbiddenHash = int64(100), int64(4242)

	// the last dialog of the page is a forbidden channel, but this time its
	// top message is in the batch: the offset for the next page must come
	// from that forbidden channel, through the access hash it still carries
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

	require.Len(t, inv.requests, 2)
	require.Equal(t, &tg.InputPeerChannel{ChannelID: forbiddenID, AccessHash: forbiddenHash}, inv.requests[1].OffsetPeer)
	require.Equal(t, 1, skipped)
	require.Len(t, elems, 100)
}

func TestFetchDialogsStopsOnRepeatedPage(t *testing.T) {
	first := &tg.MessagesDialogsSlice{}
	for id := int64(1); id <= 100; id++ {
		d, m := channelDialog(id, int(id))
		first.Dialogs = append(first.Dialogs, d)
		first.Messages = append(first.Messages, m)
		first.Chats = append(first.Chats, &tg.Channel{ID: id, AccessHash: id})
	}

	// every request returns the same full page
	inv := &dialogsInvoker{replies: []*tg.MessagesDialogsSlice{first}}
	elems, skipped := fetchDialogsWithErrorHandling(context.Background(), tg.NewClient(inv))

	require.Len(t, inv.requests, 2, "a batch with no new dialog must stop pagination")
	require.Zero(t, skipped)
	require.Len(t, elems, 100, "dialogs from the repeated page are listed once")
}

func TestMessageKeySeparatesChannels(t *testing.T) {
	require.NotEqual(t,
		newMessageKey(&tg.PeerChannel{ChannelID: 1}, 7),
		newMessageKey(&tg.PeerChannel{ChannelID: 2}, 7))
	require.Equal(t,
		newMessageKey(&tg.PeerUser{UserID: 1}, 7),
		newMessageKey(&tg.PeerChat{ChatID: 2}, 7))
}
