package forwarder

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/go-faster/errors"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"go.uber.org/atomic"
	"go.uber.org/multierr"

	tdownloader "github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/tmedia"
	tuploader "github.com/iyear/tdl/core/uploader"
	"github.com/iyear/tdl/core/util/tutil"
)

const thumbnailDownloadTimeout = 30 * time.Second

var errThumbnailDownloadTimeout = errors.New("thumbnail download timed out")

type cloneOptions struct {
	media     *tmedia.Media
	progress  progressAdd
	thumbnail bool
}

type progressAdd interface {
	add(n int64)
}

func (f *Forwarder) cloneMedia(ctx context.Context, opts cloneOptions, dryRun bool) (_ tg.InputFileClass, rerr error) {
	// if dry run, just return empty input file
	if dryRun {
		// directly call progress callback
		opts.progress.add(opts.media.Size * 2)

		return &tg.InputFile{}, nil
	}

	temp, err := os.CreateTemp("", "tdl_*")
	if err != nil {
		return nil, errors.Wrap(err, "create temp file")
	}
	defer func() {
		multierr.AppendInto(&rerr, temp.Close())
		multierr.AppendInto(&rerr, os.Remove(temp.Name()))
	}()

	threads := tutil.BestThreads(opts.media.Size, f.opts.Threads)

	// All attempts, including repeated FLOOD_WAITs, share one deadline.
	// The upload below still uses the original context.
	downloadCtx := ctx
	if opts.thumbnail {
		var cancel context.CancelFunc
		downloadCtx, cancel = context.WithTimeoutCause(ctx, thumbnailDownloadTimeout, errThumbnailDownloadTimeout)
		defer cancel()
	}

	_, err = downloader.NewDownloader().
		WithPartSize(tdownloader.MaxPartSize).
		Download(f.opts.Pool.Client(downloadCtx, opts.media.DC), opts.media.InputFileLoc).
		WithThreads(threads).
		Parallel(downloadCtx, writeAt{
			f:    temp,
			opts: opts,
		})
	if err != nil {
		if context.Cause(downloadCtx) == errThumbnailDownloadTimeout && ctx.Err() == nil {
			return nil, errThumbnailDownloadTimeout
		}
		return nil, errors.Wrap(err, "download")
	}

	var file tg.InputFileClass

	if _, err = temp.Seek(0, io.SeekStart); err != nil {
		return nil, errors.Wrap(err, "seek")
	}

	upload := uploader.NewUpload(opts.media.Name, temp, opts.media.Size)
	file, err = uploader.NewUploader(f.opts.Pool.Default(ctx)).
		WithPartSize(tuploader.MaxPartSize).
		WithThreads(threads).
		WithProgress(uploaded{
			opts: opts,
			prev: atomic.NewInt64(0),
		}).
		Upload(ctx, upload)
	if err != nil {
		return nil, errors.Wrap(err, "upload")
	}

	return file, nil
}

type writeAt struct {
	f    io.WriterAt
	opts cloneOptions
}

func (w writeAt) WriteAt(p []byte, off int64) (int, error) {
	n, err := w.f.WriteAt(p, off)
	if err != nil {
		return 0, err
	}

	w.opts.progress.add(int64(n))

	return n, nil
}

type uploaded struct {
	opts cloneOptions
	prev *atomic.Int64
}

func (u uploaded) Chunk(_ context.Context, state uploader.ProgressState) error {
	u.opts.progress.add(state.Uploaded - u.prev.Swap(state.Uploaded))

	return nil
}
