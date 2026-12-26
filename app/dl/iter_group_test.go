package dl

import (
	"context"
	"fmt"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/require"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/pkg/tmessage"
)

func TestIterSchedulesAlbumMembersOnce(t *testing.T) {
	for _, tc := range []struct {
		name     string
		input    []int
		finished map[int]struct{}
		want     []int
		wantPos  int
	}{
		{name: "one album member", input: []int{102}, want: []int{101, 102}, wantPos: 2},
		{name: "overlapping album members", input: []int{101, 102, 103}, want: []int{101, 102, 103}, wantPos: 5},
		{name: "resume", input: []int{101, 102, 103}, finished: map[int]struct{}{0: {}, 4: {}}, want: []int{102}, wantPos: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chat := &tg.Chat{ID: 1, Title: "Test chat", Photo: &tg.ChatPhotoEmpty{}}
			peer := &tg.InputPeerChat{ChatID: chat.ID}
			api := tg.NewClient(albumHistory{chat: chat, messages: []tg.MessageClass{
				albumTestMessage(chat.ID, 103, 0),
				albumTestMessage(chat.ID, 102, 42),
				albumTestMessage(chat.ID, 101, 42),
			}})
			it, err := newIter(albumTestPool{api: api}, peers.Options{}.Build(api),
				[][]*tmessage.Dialog{{{Peer: peer, Messages: tc.input}}},
				Options{Dir: t.TempDir(), Template: "{{ .MessageID }}.mp4", Group: true}, 0)
			require.NoError(t, err)
			it.SetFinished(tc.finished)

			// Keep every output open while scheduling, as concurrent downloads can.
			var scheduled []int
			for it.Next(context.Background()) {
				elem := it.Value().(*iterElem)
				t.Cleanup(func() { _ = elem.to.Close() })
				scheduled = append(scheduled, elem.fromMsg.ID)
			}
			require.NoError(t, it.Err())
			require.Equal(t, tc.want, scheduled)
			require.Equal(t, tc.wantPos, it.logicalPos, "existing resume positions must stay stable")
		})
	}
}

type albumTestPool struct {
	dcpool.Pool
	api *tg.Client
}

func (p albumTestPool) Default(context.Context) *tg.Client { return p.api }

type albumHistory struct {
	chat     *tg.Chat
	messages []tg.MessageClass
}

func (h albumHistory) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	var result bin.Encoder
	switch req := input.(type) {
	case *tg.MessagesGetChatsRequest:
		result = &tg.MessagesChats{Chats: []tg.ChatClass{h.chat}}
	case *tg.MessagesGetHistoryRequest:
		history := &tg.MessagesMessages{Chats: []tg.ChatClass{h.chat}}
		for _, message := range h.messages {
			if message.GetID() < req.OffsetID && len(history.Messages) < req.Limit {
				history.Messages = append(history.Messages, message)
			}
		}
		result = history
	default:
		return fmt.Errorf("unexpected Telegram request %T", req)
	}
	var buf bin.Buffer
	if err := result.Encode(&buf); err != nil {
		return err
	}
	return output.Decode(&buf)
}

func albumTestMessage(chatID int64, id int, groupID int64) *tg.Message {
	return &tg.Message{
		ID:        id,
		PeerID:    &tg.PeerChat{ChatID: chatID},
		GroupedID: groupID,
		Media: &tg.MessageMediaDocument{Document: &tg.Document{
			ID: int64(id), MimeType: "video/mp4", Size: 1,
			Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "video.mp4"}},
		}},
	}
}
