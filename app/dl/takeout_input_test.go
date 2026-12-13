package dl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	pw "github.com/jedib0t/go-pretty/v6/progress"
	"github.com/stretchr/testify/require"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/pkg/tmessage"
)

type takeoutTestPool struct {
	dcpool.Pool
	api *tg.Client
}

func (p takeoutTestPool) Default(context.Context) *tg.Client         { return p.api }
func (p takeoutTestPool) Client(_ context.Context, _ int) *tg.Client { return p.api }

// The ordinary lookup fails. Both the private link and JSON point at
// message 13, whose first file reference expires before the transfer.
func TestTakeoutLinkAndExportShareSession(t *testing.T) {
	ctx := t.Context()
	opts := Options{
		Dir: t.TempDir(), Template: "{{ .MessageID }}.mp4", Takeout: true,
		URLs: []string{"https://t.me/c/321/13"},
	}
	path := filepath.Join(opts.Dir, "result.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"id":321,"type":"private_channel","messages":[{"id":13,"type":"message","file":"video.mp4"}]}`), 0o600))
	opts.Files = []string{path}
	var started, lookups, transfers, finished int
	channel := &tg.ChannelForbidden{ID: 321, Broadcast: true, AccessHash: 12345, Title: "Test"}
	api := tg.NewClient(takeoutTestInvoker(func(in bin.Encoder, out bin.Decoder) error {
		switch req := in.(type) {
		case *tg.ChannelsGetChannelsRequest:
			return tgerr.New(400, "CHANNEL_PRIVATE")
		case *tg.AccountInitTakeoutSessionRequest:
			if !req.Files || !req.MessageChannels || req.MessageUsers {
				return fmt.Errorf("unexpected session flags")
			}
			started++
			return encodeTakeoutResponse(out, &tg.AccountTakeout{ID: 77})
		case *tg.InvokeWithTakeoutRequest:
			if req.TakeoutID != 77 {
				return fmt.Errorf("unexpected Takeout ID %d", req.TakeoutID)
			}
			var b bin.Buffer
			if err := req.Query.Encode(&b); err != nil {
				return err
			}
			id, err := b.PeekID()
			if err != nil {
				return err
			}
			switch id {
			case tg.MessagesGetSplitRangesRequestTypeID:
				return encodeTakeoutResponse(out, &tg.MessageRangeVector{Elems: []tg.MessageRange{{MinID: 1, MaxID: 100}}})
			case tg.InvokeWithMessagesRangeRequestTypeID:
				query := &tg.InvokeWithMessagesRangeRequest{Query: &tg.MessagesGetDialogsRequest{}}
				if err := query.Decode(&b); err != nil {
					return err
				}
				return encodeTakeoutResponse(out, &tg.MessagesDialogs{Chats: []tg.ChatClass{channel}})
			case tg.ChannelsGetChannelsRequestTypeID:
				return encodeTakeoutResponse(out, &tg.MessagesChats{Chats: []tg.ChatClass{channel}})
			case tg.ChannelsGetMessagesRequestTypeID:
				lookups++
				doc := &tg.Document{ID: 100, DCID: 2, Size: 3, MimeType: "video/mp4", FileReference: []byte{byte(lookups)}}
				m := &tg.Message{ID: 13, PeerID: &tg.PeerChannel{ChannelID: 321}}
				media := &tg.MessageMediaDocument{}
				media.SetDocument(doc)
				m.SetMedia(media)
				return encodeTakeoutResponse(out, &tg.MessagesMessages{Messages: []tg.MessageClass{m}})
			case tg.UploadGetFileRequestTypeID:
				var get tg.UploadGetFileRequest
				if err := get.Decode(&b); err != nil {
					return err
				}
				transfers++
				if get.Location.(*tg.InputDocumentFileLocation).FileReference[0] == 1 {
					return tgerr.New(400, "FILE_REFERENCE_EXPIRED")
				}
				return encodeTakeoutResponse(out, &tg.UploadFile{Type: &tg.StorageFileMp4{}, Bytes: []byte("abc")})
			case tg.AccountFinishTakeoutSessionRequestTypeID:
				var end tg.AccountFinishTakeoutSessionRequest
				if err := end.Decode(&b); err != nil {
					return err
				}
				if !end.Success {
					return fmt.Errorf("expected successful session")
				}
				finished++
				return encodeTakeoutResponse(out, &tg.BoolTrue{})
			}
			return fmt.Errorf("unexpected Takeout method %x", id)
		}
		return fmt.Errorf("unexpected request %T", in)
	}))
	dialogs, export, err := openTakeout(ctx, takeoutTestPool{api: api}, api, storage.NewPeers(takeoutTestStorage{}), opts)
	require.NoError(t, err)
	require.Len(t, dialogs, 1)
	it, err := newIter(export, nil, [][]*tmessage.Dialog{dialogs}, opts, 0, mediaSelector{})
	require.NoError(t, err)
	require.Equal(t, []int{13}, it.dialogs[0].Messages)
	it.takeoutDialogs = export.sources
	dl := downloader.New(downloader.Options{Pool: export, Iter: it, Threads: 1, Progress: newProgress(pw.NewWriter(), it, opts)})
	require.NoError(t, dl.Download(ctx, 1))
	require.NoError(t, export.finish(ctx, true))
	data, err := os.ReadFile(filepath.Join(opts.Dir, "13.mp4"))
	require.NoError(t, err)
	require.Equal(t, "abc", string(data))
	require.Equal(t, []int{1, 2, 2, 1}, []int{started, lookups, transfers, finished})
}

func TestTakeoutLinkOnlyAndInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		link   string
		starts bool
	}{
		{"https://t.me/c/321/13", true},
		{"https://t.me/c/321/10/13", true},
		{"https://t.me/c/bad/13", false},
		{"https://t.me/c/321/0", false},
	} {
		t.Run(tc.link, func(t *testing.T) {
			started := false
			api := tg.NewClient(takeoutTestInvoker(func(in bin.Encoder, out bin.Decoder) error {
				switch in.(type) {
				case *tg.ChannelsGetChannelsRequest:
					return tgerr.New(400, "CHANNEL_PRIVATE")
				case *tg.AccountInitTakeoutSessionRequest:
					started = true
					return tgerr.New(420, "TAKEOUT_INIT_DELAY_60")
				}
				return fmt.Errorf("unexpected request %T", in)
			}))
			_, _, err := openTakeout(t.Context(), nil, api, storage.NewPeers(takeoutTestStorage{}), Options{Takeout: true, URLs: []string{tc.link}})
			require.Error(t, err)
			require.Equal(t, tc.starts, started)
			if tc.starts {
				require.ErrorContains(t, err, "1m0s")
			}
		})
	}
}

func TestOrdinaryLookupWithoutTakeoutOrWithGroupAndServe(t *testing.T) {
	for _, opts := range []Options{{}, {Takeout: true, Group: true}, {Takeout: true, Serve: true}} {
		opts.URLs = []string{"https://t.me/c/321/13"}
		api := tg.NewClient(takeoutTestInvoker(func(in bin.Encoder, out bin.Decoder) error {
			require.IsType(t, &tg.ChannelsGetChannelsRequest{}, in)
			ch := &tg.Channel{ID: 321, Broadcast: true, Title: "Test", Photo: &tg.ChatPhotoEmpty{}}
			ch.SetAccessHash(12345)
			return encodeTakeoutResponse(out, &tg.MessagesChats{Chats: []tg.ChatClass{ch}})
		}))
		dialogs, export, err := collectDialogs(t.Context(), takeoutTestPool{api: api}, api, takeoutTestStorage{}, opts)
		require.NoError(t, err)
		require.Nil(t, export)
		require.Equal(t, []int{13}, dialogs[0][0].Messages)
	}
}
