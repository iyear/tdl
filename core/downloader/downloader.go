package downloader

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/core/util/tutil"
)

// MaxPartSize refer to https://core.telegram.org/api/files#downloading-files
const MaxPartSize = 1024 * 1024

type Downloader struct {
	opts Options
}

type Options struct {
	Pool          dcpool.Pool
	Threads       int
	Iter          Iter
	Progress      Progress
	TakeoutClient func(context.Context, int) (*tg.Client, error)
}

func New(opts Options) *Downloader {
	return &Downloader{
		opts: opts,
	}
}

func (d *Downloader) Download(ctx context.Context, limit int) error {
	wg, wgctx := errgroup.WithContext(ctx)
	wg.SetLimit(limit)
	var mu sync.Mutex
	var fileErrors []error

	for d.opts.Iter.Next(wgctx) {
		elem := d.opts.Iter.Value()

		wg.Go(func() error {
			d.opts.Progress.OnAdd(elem)
			err := d.download(wgctx, elem)
			if progress, ok := d.opts.Progress.(FinalizingProgress); ok {
				err = progress.Finalize(elem, err)
			} else {
				d.opts.Progress.OnDone(elem, err)
			}
			if errors.Is(err, context.Canceled) {
				return err
			}
			if err != nil {
				mu.Lock()
				fileErrors = append(fileErrors, err)
				mu.Unlock()
			}
			return nil
		})
	}

	workerErr := wg.Wait()
	return errors.Join(d.opts.Iter.Err(), workerErr, errors.Join(fileErrors...))
}

func (d *Downloader) download(ctx context.Context, elem Elem) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	file := elem.File()
	logctx.From(ctx).Debug("Start file download", zap.Int("dc", file.DC()), zap.Int64("size", file.Size()))
	err := d.downloadLocation(ctx, elem, file.Location(), file.DC())
	rpc, ok := tgerr.As(err)
	if !ok || !strings.HasPrefix(rpc.Type, "FILE_REFERENCE_") {
		return err
	}
	refresh, ok := elem.(interface {
		RefreshFileReference(context.Context) (tg.InputFileLocationClass, int, error)
	})
	if !ok {
		return err
	}
	location, dc, refreshErr := refresh.RefreshFileReference(ctx)
	if refreshErr != nil {
		return fmt.Errorf("refresh file reference: %w", errors.Join(err, refreshErr))
	}
	if location == nil {
		return err
	}
	return d.downloadLocation(ctx, elem, location, dc)
}

func (d *Downloader) downloadLocation(ctx context.Context, elem Elem, location tg.InputFileLocationClass, dc int) error {
	var client *tg.Client
	switch {
	case elem.AsTakeout() && d.opts.TakeoutClient != nil:
		var err error
		client, err = d.opts.TakeoutClient(ctx, dc)
		if err != nil {
			return err
		}
	case elem.AsTakeout():
		client = d.opts.Pool.Takeout(ctx, dc)
	default:
		client = d.opts.Pool.Client(ctx, dc)
	}
	_, err := downloader.NewDownloader().WithPartSize(MaxPartSize).
		Download(client, location).
		WithThreads(tutil.BestThreads(elem.File().Size(), d.opts.Threads)).
		Parallel(ctx, newWriteAt(elem, d.opts.Progress, MaxPartSize))
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}

	return nil
}
