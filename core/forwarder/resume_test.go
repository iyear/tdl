package forwarder

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"

	"github.com/iyear/tdl/core/dcpool"
)

func TestResumeAlbumSendsOnlyRemainingMembers(t *testing.T) {
	first := &tg.Message{ID: 1}
	second := &tg.Message{ID: 2}
	second.SetMedia(&tg.MessageMediaDocument{Document: &tg.Document{ID: 42, Size: 1}})
	elem := albumElem{msg: first}

	var sent, completed []int
	fw := New(Options{
		Pool: albumPool{client: tg.NewClient(albumInvoker(func(req bin.Encoder) error {
			sent = req.(*tg.MessagesForwardMessagesRequest).ID
			return nil
		}))},
		Progress: albumProgress{},
		WasSent:  func(_ peers.Peer, id int) bool { return id == first.ID },
		OnSent: func(_ peers.Peer, ids []int, complete bool) {
			if complete {
				completed = ids
			}
		},
	})
	if err := fw.forwardMessage(context.Background(), elem, first, second); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sent, []int{second.ID}) {
		t.Fatalf("forwarded IDs = %v; want [%d]", sent, second.ID)
	}
	if !slices.Equal(completed, []int{first.ID, second.ID}) {
		t.Fatalf("completed IDs = %v; want [%d %d]", completed, first.ID, second.ID)
	}
}

func TestFailedForwardDoesNotRecordProgress(t *testing.T) {
	sendErr := errors.New("send failed")
	fw := New(Options{
		Pool: albumPool{client: tg.NewClient(albumInvoker(func(bin.Encoder) error {
			return sendErr
		}))},
		Progress: albumProgress{},
		OnSent: func(peers.Peer, []int, bool) {
			t.Error("recorded a failed send")
		},
	})
	elem := albumElem{msg: &tg.Message{ID: 1, Message: "message"}}
	if err := fw.forwardMessage(context.Background(), elem); !errors.Is(err, sendErr) {
		t.Fatalf("forward error = %v; want %v", err, sendErr)
	}
}

func TestPartialAlbumRecordsOnlySentMedia(t *testing.T) {
	first := &tg.Message{ID: 1}
	first.SetMedia(&tg.MessageMediaInvoice{ExtendedMedia: &tg.MessageExtendedMedia{
		Media: &tg.MessageMediaDocument{Document: &tg.Document{ID: 41, Size: 1}},
	}})
	second := &tg.Message{ID: 2}
	second.SetMedia(&tg.MessageMediaDocument{Document: &tg.Document{ID: 42, Size: 1}})

	var recorded []int
	fw := New(Options{
		Pool: albumPool{client: tg.NewClient(albumInvoker(func(req bin.Encoder) error {
			media := req.(*tg.MessagesSendMultiMediaRequest).MultiMedia
			if len(media) != 1 {
				t.Fatalf("sent %d media items; want 1", len(media))
			}
			return nil
		}))},
		Progress: albumProgress{},
		OnSent: func(_ peers.Peer, ids []int, complete bool) {
			if complete {
				t.Error("recorded a partial album as complete")
			}
			recorded = ids
		},
	})
	if err := fw.forwardMessage(context.Background(), albumElem{msg: first, mode: ModeClone}, first, second); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(recorded, []int{second.ID}) {
		t.Fatalf("recorded IDs = %v; want [%d]", recorded, second.ID)
	}
}

func TestAlbumLookupFailureIsReported(t *testing.T) {
	lookupErr := errors.New("history unavailable")
	msg := &tg.Message{ID: 1}
	msg.SetGroupedID(42)
	elem := albumElem{msg: msg}
	progress := &albumLookupProgress{}
	fw := New(Options{
		Iter:     &albumIter{elem: elem},
		Progress: progress,
		Pool: albumPool{client: tg.NewClient(albumInvoker(func(req bin.Encoder) error {
			if _, ok := req.(*tg.MessagesGetHistoryRequest); !ok {
				t.Fatalf("unexpected request %T", req)
			}
			return lookupErr
		}))},
		OnSent: func(peers.Peer, []int, bool) { t.Error("recorded an album that was not sent") },
	})
	if err := fw.Forward(context.Background()); err != nil {
		t.Fatal(err)
	}
	if progress.added != elem || progress.done != elem || !errors.Is(progress.err, lookupErr) {
		t.Fatalf("progress = %+v; want failed tracker for message %d", progress, msg.ID)
	}
}

type albumElem struct {
	Elem
	msg  *tg.Message
	mode Mode
}

func (e albumElem) Msg() *tg.Message { return e.msg }
func (e albumElem) Mode() Mode       { return e.mode }
func (albumElem) AsSilent() bool     { return false }
func (albumElem) AsDryRun() bool     { return false }
func (albumElem) AsGrouped() bool    { return true }
func (albumElem) Thread() int        { return 0 }
func (albumElem) From() peers.Peer   { return albumPeer{id: 1} }
func (albumElem) To() peers.Peer     { return albumPeer{id: 2} }

type albumPeer struct {
	peers.Peer
	id int64
}

func (p albumPeer) ID() int64 { return p.id }
func (p albumPeer) InputPeer() tg.InputPeerClass {
	return &tg.InputPeerChat{ChatID: p.id}
}

type albumPool struct {
	dcpool.Pool
	client *tg.Client
}

func (p albumPool) Default(context.Context) *tg.Client { return p.client }

type albumInvoker func(bin.Encoder) error

func (i albumInvoker) Invoke(_ context.Context, req bin.Encoder, _ bin.Decoder) error {
	return i(req)
}

type albumProgress struct{ Progress }

func (albumProgress) OnAdd(Elem)         {}
func (albumProgress) OnDone(Elem, error) {}

type albumIter struct {
	elem Elem
	read bool
}

func (i *albumIter) Next(context.Context) bool {
	if i.read {
		return false
	}
	i.read = true
	return true
}

func (i *albumIter) Value() Elem { return i.elem }
func (*albumIter) Err() error    { return nil }

type albumLookupProgress struct {
	albumProgress
	added, done Elem
	err         error
}

func (p *albumLookupProgress) OnAdd(elem Elem) { p.added = elem }
func (p *albumLookupProgress) OnDone(elem Elem, err error) {
	p.done, p.err = elem, err
}
