package forwarder

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/iyear/tdl/core/tclient"
)

type clonePool struct{ albumPool }

func (p clonePool) Client(context.Context, int) *tg.Client { return p.client }

type cloneProgress struct {
	albumProgress
	state ProgressState
}

func (p *cloneProgress) OnClone(_ Elem, state ProgressState) { p.state = state }

func cloneVideo(id int) *tg.Message {
	doc := &tg.Document{ID: int64(id), Size: 4, MimeType: "video/mp4"}
	doc.SetThumbs([]tg.PhotoSizeClass{&tg.PhotoSize{Type: "m", Size: 2}})
	msg := &tg.Message{ID: id, Message: fmt.Sprintf("video %d", id)}
	msg.SetNoforwards(true)
	msg.SetMedia(&tg.MessageMediaDocument{Document: doc})
	return msg
}

func TestThumbnailTimeoutKeepsWholeAlbum(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		var album []*tg.Message
		for id := 1; id <= 10; id++ {
			album = append(album, cloneVideo(id))
		}

		var waits, registered, uploads, sends int
		var firstWait time.Time
		var skipped, sent, recorded []int
		var invoker tg.Invoker = telegram.InvokeFunc(func(ctx context.Context, in bin.Encoder, out bin.Decoder) error {
			switch req := in.(type) {
			case *tg.UploadGetFileRequest:
				loc := req.Location.(*tg.InputDocumentFileLocation)
				size := 4
				if loc.ThumbSize != "" {
					size = 2
					switch loc.ID {
					case 7:
						if waits == 0 {
							firstWait = time.Now()
						}
						waits++
						if waits <= 5 {
							return tgerr.New(420, "FLOOD_WAIT_7")
						}
					case 8:
						// The next thumbnail gets a fresh budget.
						time.Sleep(29 * time.Second)
					}
				} else if loc.ID == 7 {
					// The video itself has no thumbnail deadline.
					time.Sleep(31 * time.Second)
				}
				out.(*tg.UploadFileBox).File = &tg.UploadFile{Bytes: make([]byte, size)}
			case *tg.UploadSaveFilePartRequest:
				if _, ok := ctx.Deadline(); ok {
					t.Error("thumbnail download deadline leaked into upload")
				}
				uploads++
				out.(*tg.BoolBox).Bool = &tg.BoolTrue{}
			case *tg.MessagesUploadMediaRequest:
				msg := album[registered]
				registered++
				doc := req.Media.(*tg.InputMediaUploadedDocument)
				_, hasThumb := doc.GetThumb()
				if doc.File == nil || hasThumb != (msg.ID != 7) {
					t.Errorf("video %d: file present=%v, thumbnail present=%v", msg.ID, doc.File != nil, hasThumb)
				}
				out.(*tg.MessageMediaBox).MessageMedia = msg.Media
			case *tg.MessagesSendMultiMediaRequest:
				sends++
				for _, item := range req.MultiMedia {
					doc := item.Media.(*tg.InputMediaDocument)
					sent = append(sent, int(doc.ID.(*tg.InputDocument).ID))
				}
				out.(*tg.UpdatesBox).Updates = &tg.Updates{}
			default:
				return fmt.Errorf("unexpected request %T", req)
			}
			return nil
		})
		// Exercise the same retry and flood-wait middleware as the CLI.
		middlewares := tclient.NewDefaultMiddlewares(ctx, 15*time.Minute)
		for i := len(middlewares) - 1; i >= 0; i-- {
			invoker = middlewares[i].Handle(invoker)
		}
		progress := &cloneProgress{}
		fw := New(Options{
			Pool: clonePool{albumPool{client: tg.NewClient(invoker)}}, Threads: 1, Progress: progress,
			OnThumbnailTimeout: func(id int, timeout time.Duration) {
				skipped = append(skipped, id)
				if timeout != 30*time.Second || time.Since(firstWait) != timeout {
					t.Errorf("timeout %s after %s", timeout, time.Since(firstWait))
				}
			},
			OnSent: func(_ peers.Peer, ids []int, complete bool) {
				if !complete {
					t.Error("album marked incomplete")
				}
				recorded = ids
			},
		})
		elem := albumElem{msg: album[9], mode: ModeClone}
		if err := fw.forwardMessage(ctx, elem, album...); err != nil {
			t.Fatal(err)
		}
		want := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
		if waits != 5 || !slices.Equal(skipped, []int{7}) || uploads != 19 || registered != 10 {
			t.Fatalf("attempts=%d skipped=%v uploads=%d registered=%d", waits, skipped, uploads, registered)
		}
		if sends != 1 || !slices.Equal(sent, want) || !slices.Equal(recorded, want) {
			t.Fatalf("sends=%d sent=%v recorded=%v", sends, sent, recorded)
		}
		if progress.state != (ProgressState{Done: 80, Total: 80}) {
			t.Fatalf("progress = %+v", progress.state)
		}
	})
}

func TestThumbnailDownloadHonorsParentCancellation(t *testing.T) {
	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(want.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				invoker := telegram.InvokeFunc(func(ctx context.Context, in bin.Encoder, out bin.Decoder) error {
					switch req := in.(type) {
					case *tg.UploadGetFileRequest:
						if req.Location.(*tg.InputDocumentFileLocation).ThumbSize != "" {
							if want == context.Canceled {
								cancel()
							}
							<-ctx.Done()
							return ctx.Err()
						}
						out.(*tg.UploadFileBox).File = &tg.UploadFile{Bytes: make([]byte, 4)}
					case *tg.UploadSaveFilePartRequest:
						out.(*tg.BoolBox).Bool = &tg.BoolTrue{}
					default:
						t.Errorf("unexpected request after cancellation: %T", req)
						return ctx.Err()
					}
					return nil
				})
				fw := New(Options{
					Pool: clonePool{albumPool{client: tg.NewClient(invoker)}}, Threads: 1, Progress: &cloneProgress{},
					OnThumbnailTimeout: func(int, time.Duration) { t.Error("parent cancellation treated as thumbnail timeout") },
				})
				msg := cloneVideo(1)
				if err := fw.forwardMessage(ctx, albumElem{msg: msg, mode: ModeClone}, msg); !errors.Is(err, want) {
					t.Fatalf("forward error = %v, want %v", err, want)
				}
			})
		})
	}
}
