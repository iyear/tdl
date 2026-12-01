package dl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/require"

	"github.com/iyear/tdl/app/chat"
	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/pkg/kv"
	"github.com/iyear/tdl/pkg/prog"
	"github.com/iyear/tdl/pkg/tmessage"
	"github.com/iyear/tdl/pkg/utils"
)

func TestPaidMediaExportAndResume(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := kv.New(kv.DriverFile, map[string]any{"path": filepath.Join(dir, "storage.json")})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	kvd, err := db.Open("test")
	require.NoError(t, err)

	api := telegram.NewClient(1, "test", telegram.Options{Middlewares: []telegram.Middleware{
		telegram.MiddlewareFunc(func(tg.Invoker) telegram.InvokeFunc { return paidMediaRPC }),
	}})
	pool := paidMediaPool{api.API()}
	manager := peers.Options{Storage: storage.NewPeers(kvd)}.Build(api.API())
	file := filepath.Join(dir, "export.json")
	exportOpts := chat.ExportOptions{
		Type: chat.ExportTypeId, Input: []int{100, 102}, Chat: "paid_test_channel",
		Output: file, Filter: "true",
	}
	require.NoError(t, chat.Export(ctx, api, kvd, exportOpts))

	dialogs, err := tmessage.FromFile(ctx, pool, kvd, []string{file}, true)()
	require.NoError(t, err)
	require.Len(t, dialogs, 1)
	require.ElementsMatch(t, []int{100, 102}, dialogs[0].Messages)

	exportOpts.Filter = "PaidMedia"
	require.NoError(t, chat.Export(ctx, api, kvd, exportOpts))
	paidDialogs, err := tmessage.FromFile(ctx, pool, kvd, []string{file}, true)()
	require.NoError(t, err)
	require.Len(t, paidDialogs, 1)
	require.Equal(t, []int{100}, paidDialogs[0].Messages)

	opts := Options{Dir: filepath.Join(dir, "export"), Template: "{{ .MessageID }}_{{ .FileName }}"}
	first, err := newIter(pool, manager, [][]*tmessage.Dialog{dialogs}, opts, 0)
	require.NoError(t, err)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := newProgress(prog.New(utils.Byte.FormatBinaryBytes), first, opts)
	err = downloader.New(downloader.Options{
		Pool: pool, Iter: first, Threads: 1,
		Progress: cancelAfterDownload{progress: p, cancel: cancel},
	}).Download(runCtx, 1)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, saveProgress(runCtx, kvd, first))
	requirePaidMediaFile(t, opts.Dir, "100_11_1.jpg", 11)
	require.NoFileExists(t, filepath.Join(opts.Dir, "100_clip_2.mp4"))

	resumed, err := newIter(pool, manager, [][]*tmessage.Dialog{dialogs}, opts, 0)
	require.NoError(t, err)
	require.NoError(t, resume(ctx, kvd, resumed, false))
	// A completed file may be edited before the download resumes.
	firstPath := filepath.Join(opts.Dir, "100_11_1.jpg")
	require.NoError(t, os.WriteFile(firstPath, []byte("edited photo"), 0o644))
	require.NoError(t, downloader.New(downloader.Options{
		Pool: pool, Iter: resumed, Threads: 1,
		Progress: newProgress(prog.New(utils.Byte.FormatBinaryBytes), resumed, opts),
	}).Download(ctx, 2))
	firstData, err := os.ReadFile(firstPath)
	require.NoError(t, err)
	require.Equal(t, "edited photo", string(firstData))
	requirePaidMediaFile(t, opts.Dir, "100_clip_2.mp4", 22)
	requirePaidMediaFile(t, opts.Dir, "102_33.jpg", 33)

	links, err := tmessage.FromURL(ctx, pool, kvd, []string{
		"https://t.me/paid_test_channel/100",
		"https://t.me/paid_test_channel/101",
	})()
	require.NoError(t, err)
	opts.Dir = filepath.Join(dir, "link")
	linked, err := newIter(pool, manager, [][]*tmessage.Dialog{links}, opts, 0)
	require.NoError(t, err)
	require.NoError(t, downloader.New(downloader.Options{
		Pool: pool, Iter: linked, Threads: 1,
		Progress: newProgress(prog.New(utils.Byte.FormatBinaryBytes), linked, opts),
	}).Download(ctx, 2))
	requirePaidMediaFile(t, opts.Dir, "100_11_1.jpg", 11)
	requirePaidMediaFile(t, opts.Dir, "100_clip_2.mp4", 22)
	entries, err := os.ReadDir(opts.Dir)
	require.NoError(t, err)
	require.Len(t, entries, 2)
}

func requirePaidMediaFile(t *testing.T, dir, name string, id byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	require.NoError(t, err)
	require.Equal(t, []byte{id}, data)
}

type paidMediaPool struct{ client *tg.Client }

func (p paidMediaPool) Client(context.Context, int) *tg.Client  { return p.client }
func (p paidMediaPool) Takeout(context.Context, int) *tg.Client { return p.client }
func (p paidMediaPool) Default(context.Context) *tg.Client      { return p.client }
func (p paidMediaPool) Close() error                            { return nil }

type cancelAfterDownload struct {
	*progress
	cancel context.CancelFunc
}

func (p cancelAfterDownload) OnDone(elem downloader.Elem, err error) {
	p.progress.OnDone(elem, err)
	if err == nil {
		p.cancel()
	}
}

// paidMediaRPC replaces Telegram responses at the MTProto client boundary.
func paidMediaRPC(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	const channelID = 123
	channel := &tg.Channel{
		ID: channelID, AccessHash: 456, Title: "Paid media test", Username: "paid_test_channel",
		Broadcast: true, Photo: &tg.ChatPhotoEmpty{},
	}
	peer := &tg.PeerChannel{ChannelID: channelID}
	photo := func(id int64) *tg.MessageMediaPhoto {
		return &tg.MessageMediaPhoto{Photo: &tg.Photo{
			ID: id, AccessHash: id + 1, DCID: 2,
			Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "x", W: 800, H: 600, Size: 1}},
		}}
	}
	video := &tg.MessageMediaDocument{Document: &tg.Document{
		ID: 22, AccessHash: 23, Size: 1, DCID: 2, MimeType: "video/mp4",
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "clip.mp4"}},
	}}
	preview := &tg.MessageExtendedMediaPreview{W: 320, H: 240}
	chats := []tg.ChatClass{channel}

	var result bin.Encoder
	switch req := input.(type) {
	case *tg.ContactsResolveUsernameRequest:
		result = &tg.ContactsResolvedPeer{Peer: peer, Chats: chats}
	case *tg.ChannelsGetChannelsRequest:
		result = &tg.MessagesChats{Chats: chats}
	case *tg.MessagesGetHistoryRequest:
		history := []*tg.Message{
			{ID: 102, PeerID: peer, Media: photo(33)},
			{ID: 101, PeerID: peer, Media: &tg.MessageMediaPaidMedia{
				StarsAmount: 10, ExtendedMedia: []tg.MessageExtendedMediaClass{preview},
			}},
			{ID: 100, PeerID: peer, Media: &tg.MessageMediaPaidMedia{
				StarsAmount: 10, ExtendedMedia: []tg.MessageExtendedMediaClass{
					&tg.MessageExtendedMedia{Media: photo(11)}, &tg.MessageExtendedMedia{Media: video},
				},
			}},
		}
		response := &tg.MessagesMessages{Chats: chats}
		for _, msg := range history {
			if (req.OffsetID == 0 || msg.ID < req.OffsetID) && len(response.Messages) < req.Limit {
				response.Messages = append(response.Messages, msg)
			}
		}
		result = response
	case *tg.UploadGetFileRequest:
		response := &tg.UploadFile{Type: &tg.StorageFileUnknown{}}
		if req.Offset == 0 {
			switch loc := req.Location.(type) {
			case *tg.InputPhotoFileLocation:
				response.Bytes = []byte{byte(loc.ID)}
			case *tg.InputDocumentFileLocation:
				response.Bytes = []byte{byte(loc.ID)}
			default:
				return fmt.Errorf("unexpected file location %T", loc)
			}
		}
		result = response
	default:
		return fmt.Errorf("unexpected Telegram request %T", input)
	}
	var buf bin.Buffer
	if err := result.Encode(&buf); err != nil {
		return err
	}
	return output.Decode(&buf)
}
