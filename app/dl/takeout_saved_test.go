package dl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/require"

	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/tmedia"
)

type takeoutTestStorage struct{ storage.Storage }

func (takeoutTestStorage) Get(context.Context, string) ([]byte, error) {
	return nil, storage.ErrNotFound
}
func (takeoutTestStorage) Set(context.Context, string, []byte) error { return nil }

func TestSavedMessagesExportUsesTakeoutForMatchingAccount(t *testing.T) {
	const userID = 42
	for _, exportID := range []int{userID, userID + 1} {
		t.Run(fmt.Sprint(exportID), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "result.json")
			data := fmt.Sprintf(`{"id":%d,"type":"saved_messages","messages":[{"id":10,"type":"message","file":"(File not included.)"}]}`, exportID)
			require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
			started := false
			api := tg.NewClient(takeoutTestInvoker(func(in bin.Encoder, out bin.Decoder) error {
				if options, ok := in.(*tg.AccountInitTakeoutSessionRequest); ok {
					started = true
					require.True(t, options.MessageUsers && options.Files)
					require.False(t, options.MessageChannels || options.MessageChats || options.MessageMegagroups)
					return errTakeoutMessageUnavailable
				}
				request, ok := in.(*tg.UsersGetUsersRequest)
				require.True(t, ok, "unexpected ordinary request %T", in)
				require.Equal(t, []tg.InputUserClass{&tg.InputUserSelf{}}, request.ID)
				return encodeTakeoutResponse(out, &tg.UserClassVector{Elems: []tg.UserClass{&tg.User{ID: userID, Self: true}}})
			}))
			_, _, err := openTakeout(t.Context(), nil, api, storage.NewPeers(takeoutTestStorage{}), Options{Takeout: true, Files: []string{path}})
			if exportID == userID {
				require.True(t, started)
				require.ErrorIs(t, err, errTakeoutMessageUnavailable)
			} else {
				require.False(t, started)
				require.ErrorContains(t, err, "the Saved Messages export belongs to a different Telegram account")
			}
		})
	}
}

func TestSavedMessagesHistoryAndRefreshUseMessageRange(t *testing.T) {
	const userID, messageID, documentID = 42, 10, 100
	const channelID, postID = 123, 678
	// The forwarded post has a different ID in Saved Messages.
	var forward tg.MessageFwdHeader
	forward.SetFromID(&tg.PeerChannel{ChannelID: channelID})
	forward.SetChannelPost(postID)
	firstRange := tg.MessageRange{MinID: 1, MaxID: 10}
	reply := func(peerID int64, id int, reference string) *tg.Message {
		message := &tg.Message{ID: id, PeerID: &tg.PeerUser{UserID: peerID}}
		message.SetFwdFrom(forward)
		media := &tg.MessageMediaDocument{}
		media.SetDocument(&tg.Document{ID: documentID, DCID: 2, Size: 12, FileReference: []byte(reference)})
		message.SetMedia(media)
		return message
	}
	var calls []uint32
	api := tg.NewClient(takeoutTestInvoker(func(in bin.Encoder, out bin.Decoder) error {
		ranged, ok := in.(*tg.InvokeWithMessagesRangeRequest)
		require.True(t, ok, "unexpected request %T", in)
		require.Equal(t, firstRange, ranged.Range)
		var b bin.Buffer
		require.NoError(t, ranged.Query.Encode(&b))
		id, err := b.PeekID()
		require.NoError(t, err)
		calls = append(calls, id)
		switch id {
		case tg.MessagesGetHistoryRequestTypeID:
			request := new(tg.MessagesGetHistoryRequest)
			require.NoError(t, request.Decode(&b))
			require.Equal(t, &tg.InputPeerSelf{}, request.Peer)
			require.Equal(t, messageID+1, request.OffsetID)
			require.Equal(t, 1, request.Limit)
			return encodeTakeoutResponse(out, &tg.MessagesMessages{Messages: []tg.MessageClass{
				reply(userID+1, messageID, "other account"),
				reply(userID, messageID-1, "other message"),
				reply(userID, messageID, "old"),
			}})
		case tg.MessagesGetMessagesRequestTypeID:
			request := new(tg.MessagesGetMessagesRequest)
			require.NoError(t, request.Decode(&b))
			require.Equal(t, []tg.InputMessageClass{&tg.InputMessageID{ID: messageID}}, request.ID)
			return encodeTakeoutResponse(out, &tg.MessagesMessages{Messages: []tg.MessageClass{reply(userID, messageID, "new")}})
		default:
			return fmt.Errorf("unexpected request ID %x", id)
		}
	}))
	source := &takeoutDialog{selfID: userID, export: &takeoutExport{
		api: api, ranges: []tg.MessageRange{firstRange, {MinID: 11, MaxID: 99}},
	}}
	message, err := source.message(t.Context(), []int{messageID})
	require.NoError(t, err)
	require.Equal(t, messageID, message.ID)
	require.Equal(t, postID, message.FwdFrom.ChannelPost)
	media, ok := tmedia.GetMedia(message)
	require.True(t, ok)
	require.Equal(t, []byte("old"), media.InputFileLoc.(*tg.InputDocumentFileLocation).FileReference)
	file, err := os.Create(filepath.Join(t.TempDir(), "video.tmp"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	_, err = file.WriteString("partial file")
	require.NoError(t, err)
	elem := &iterElem{fromMsg: message, file: media, takeout: source, to: file}
	refreshed, dc, err := elem.RefreshFileReference(t.Context())
	require.NoError(t, err)
	require.Equal(t, 2, dc)
	require.Equal(t, []byte("new"), refreshed.(*tg.InputDocumentFileLocation).FileReference)
	stat, err := file.Stat()
	require.NoError(t, err)
	require.Zero(t, stat.Size())
	_, err = source.message(t.Context(), []int{100})
	require.ErrorIs(t, err, errTakeoutMessageUnavailable)
	require.Equal(t, []uint32{tg.MessagesGetHistoryRequestTypeID, tg.MessagesGetMessagesRequestTypeID}, calls)
}
