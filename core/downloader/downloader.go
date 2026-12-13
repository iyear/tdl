package downloader

import (
	"context"
	"strings"

	"github.com/go-faster/errors"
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
	Pool     dcpool.Pool
	Threads  int
	Iter     Iter
	Progress Progress
}

func New(opts Options) *Downloader {
	return &Downloader{
		opts: opts,
	}
}

func (d *Downloader) Download(ctx context.Context, limit int) error {
	wg, wgctx := errgroup.WithContext(ctx)
	wg.SetLimit(limit)

	for d.opts.Iter.Next(wgctx) {
		elem := d.opts.Iter.Value()

		wg.Go(func() error {
			d.opts.Progress.OnAdd(elem)
			err := d.download(wgctx, elem)
			d.opts.Progress.OnDone(elem, err)
			if errors.Is(err, context.Canceled) {
				return errors.Wrap(err, "download")
			}
			if err != nil {
				logctx.From(ctx).Error("Download error", zap.Error(err))
			}
			return nil
		})
	}

	// Do not finish a Takeout session while workers are still using it.
	if err := wg.Wait(); err != nil {
		return err
	}
	return d.opts.Iter.Err()
}

func (d *Downloader) download(ctx context.Context, elem Elem) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file := elem.File()
	err := d.downloadLocation(ctx, elem, file.Location(), file.DC())
	rpc, ok := tgerr.As(err)
	if !elem.AsTakeout() || !ok || !strings.HasPrefix(rpc.Type, "FILE_REFERENCE_") {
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
		return errors.Wrap(refreshErr, "refresh file reference")
	}
	if location == nil {
		return err
	}
	return d.downloadLocation(ctx, elem, location, dc)
}

func (d *Downloader) downloadLocation(ctx context.Context, elem Elem, location tg.InputFileLocationClass, dc int) error {
	var client *tg.Client
	if elem.AsTakeout() {
		client = d.opts.Pool.Takeout(ctx, dc)
	} else {
		client = d.opts.Pool.Client(ctx, dc)
	}

	_, err := downloader.NewDownloader().WithPartSize(MaxPartSize).
		Download(client, location).
		WithThreads(tutil.BestThreads(elem.File().Size(), d.opts.Threads)).
		Parallel(ctx, newWriteAt(elem, d.opts.Progress, MaxPartSize))
	if err != nil {
		return errors.Wrap(err, "download")
	}

	return nil
}
