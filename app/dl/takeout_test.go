package dl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	pw "github.com/jedib0t/go-pretty/v6/progress"
	"github.com/stretchr/testify/require"

	"github.com/iyear/tdl/core/tmedia"
)

type takeoutTestInvoker func(bin.Encoder, bin.Decoder) error

func (f takeoutTestInvoker) Invoke(_ context.Context, in bin.Encoder, out bin.Decoder) error {
	return f(in, out)
}

func encodeTakeoutResponse(out bin.Decoder, response bin.Encoder) error {
	var b bin.Buffer
	if err := response.Encode(&b); err != nil {
		return err
	}
	return out.Decode(&b)
}

func TestTakeoutChannelMatchesJSONIDs(t *testing.T) {
	const channelID = 321
	requests := 0
	api := tg.NewClient(takeoutTestInvoker(func(in bin.Encoder, out bin.Decoder) error {
		req, ok := in.(*tg.ChannelsGetMessagesRequest)
		require.True(t, ok, "unexpected request %T", in)
		requests++
		require.Equal(t, &tg.InputChannel{ChannelID: channelID, AccessHash: 12345}, req.Channel)
		require.Equal(t, []tg.InputMessageClass{&tg.InputMessageID{ID: 13}, &tg.InputMessageID{ID: 12}}, req.ID)
		return encodeTakeoutResponse(out, &tg.MessagesMessages{Messages: []tg.MessageClass{
			&tg.Message{ID: 12, PeerID: &tg.PeerChannel{ChannelID: channelID}},
			&tg.Message{ID: 13, PeerID: &tg.PeerChannel{ChannelID: 999}},
			&tg.Message{ID: 13, PeerID: &tg.PeerChannel{ChannelID: channelID}},
		}})
	}))
	ch := takeoutDialog{
		export: &takeoutExport{api: api},
		peer:   &tg.InputPeerChannel{ChannelID: channelID, AccessHash: 12345},
	}
	for _, ids := range [][]int{{13, 12}, {12}} {
		message, err := ch.message(context.Background(), ids)
		require.NoError(t, err)
		require.Equal(t, ids[0], message.ID)
		require.Equal(t, &tg.PeerChannel{ChannelID: channelID}, message.PeerID)
	}
	require.Equal(t, 1, requests)
}

func TestTakeoutChannelFallsBackToOwnMessages(t *testing.T) {
	const channelID = 321
	var historyCalls, searchCalls int
	api := tg.NewClient(takeoutTestInvoker(func(in bin.Encoder, out bin.Decoder) error {
		switch request := in.(type) {
		case *tg.ChannelsGetChannelsRequest:
			return encodeTakeoutResponse(out, &tg.MessagesChats{Chats: []tg.ChatClass{
				&tg.ChannelForbidden{ID: channelID, AccessHash: 12345, Title: "Test", Broadcast: true},
			}})
		case *tg.ChannelsGetMessagesRequest:
			return tgerr.New(400, "CHANNEL_PRIVATE")
		case *tg.InvokeWithMessagesRangeRequest:
			require.Equal(t, tg.MessageRange{MinID: 4, MaxID: 50}, request.Range)
			var b bin.Buffer
			require.NoError(t, request.Query.Encode(&b))
			id, err := b.PeekID()
			require.NoError(t, err)
			switch id {
			case tg.MessagesGetHistoryRequestTypeID:
				historyCalls++
				req := new(tg.MessagesGetHistoryRequest)
				require.NoError(t, req.Decode(&b))
				require.Equal(t, 14, req.OffsetID)
				return tgerr.New(400, "CHANNEL_PRIVATE")
			case tg.MessagesSearchRequestTypeID:
				searchCalls++
				req := new(tg.MessagesSearchRequest)
				require.NoError(t, req.Decode(&b))
				require.IsType(t, &tg.InputPeerSelf{}, req.FromID)
				// When the requested ID is absent, Telegram can return the
				// nearest earlier message. It must not be downloaded for it.
				return encodeTakeoutResponse(out, &tg.MessagesMessages{Messages: []tg.MessageClass{
					&tg.Message{ID: 12, PeerID: &tg.PeerChannel{ChannelID: channelID}},
				}})
			}
		}
		return fmt.Errorf("unexpected request %T", in)
	}))
	export := &takeoutExport{api: api, ranges: []tg.MessageRange{{MinID: 4, MaxID: 50}}}
	ch, err := export.checkChannel(context.Background(), &tg.InputPeerChannel{ChannelID: channelID, AccessHash: 12345})
	require.NoError(t, err)
	require.Equal(t, "Test", ch.name)
	_, err = ch.message(context.Background(), []int{13})
	require.ErrorIs(t, err, errTakeoutMessageUnavailable)
	message, err := ch.message(context.Background(), []int{12})
	require.NoError(t, err)
	require.Equal(t, 12, message.ID)
	require.True(t, ch.onlyMine)
	require.Equal(t, 1, historyCalls)
	require.Equal(t, 2, searchCalls)
}

func TestFinalizeDownloadReportsShortFile(t *testing.T) {
	it := &iter{}
	// No completion can be recorded on this path, so iter.mu can stay nil.
	p := newProgress(pw.NewWriter(), it, Options{})
	path := filepath.Join(t.TempDir(), "video.mp4.tmp")
	file, err := os.Create(path)
	require.NoError(t, err)
	_, err = file.WriteString("abc")
	require.NoError(t, err)
	elem := &iterElem{to: file, fromMsg: &tg.Message{ID: 12}, file: &tmedia.Media{Size: 10}}
	p.OnAdd(elem)
	err = p.finalize(elem, nil)
	require.ErrorContains(t, err, "downloaded 3 bytes, expected 10")
	require.NoFileExists(t, path)
	require.NoFileExists(t, filepath.Join(filepath.Dir(path), "video.mp4"))
}

func TestFinalizeDownloadCompletesAfterRename(t *testing.T) {
	it := &iter{mu: &sync.Mutex{}, finished: make(map[int]struct{})}
	p := newProgress(pw.NewWriter(), it, Options{})
	path := filepath.Join(t.TempDir(), "video.mp4.tmp")
	file, err := os.Create(path)
	require.NoError(t, err)
	_, err = file.WriteString("abc")
	require.NoError(t, err)
	elem := &iterElem{to: file, fromMsg: &tg.Message{ID: 12}, file: &tmedia.Media{Size: 3}, logicalPos: 4}
	p.OnAdd(elem)
	require.NoError(t, p.finalize(elem, nil))
	require.Contains(t, it.Finished(), 4)
	require.NoFileExists(t, path)
	require.FileExists(t, filepath.Join(filepath.Dir(path), "video.mp4"))
}

func TestRefreshMatchesOriginalDocument(t *testing.T) {
	primary := &tg.Document{ID: 1}
	alternate := &tg.Document{ID: 2}
	raw := &tg.MessageMediaDocument{Document: primary, AltDocuments: []tg.DocumentClass{alternate}}
	for _, id := range []int64{1, 2, 3} {
		location := &tg.InputDocumentFileLocation{ID: id}
		item, ok := tmedia.ExtractMedia(matchingDocument(raw, location))
		require.True(t, ok)
		require.Equal(t, id != 3, sameMediaLocation(location, item.InputFileLoc))
	}
}
