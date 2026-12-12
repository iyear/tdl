package dl

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/AlecAivazis/survey/v2"
	"github.com/fatih/color"
	"github.com/go-faster/errors"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/peers"
	"github.com/spf13/viper"
	"go.uber.org/multierr"
	"go.uber.org/zap"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/tclient"
	"github.com/iyear/tdl/pkg/consts"
	"github.com/iyear/tdl/pkg/key"
	"github.com/iyear/tdl/pkg/prog"
	"github.com/iyear/tdl/pkg/tmessage"
	"github.com/iyear/tdl/pkg/utils"
)

type Options struct {
	Dir          string
	RewriteExt   bool
	SkipSame     bool
	Template     string
	URLs         []string
	Files        []string
	Include      []string
	Exclude      []string
	Desc         bool
	Takeout      bool
	Group        bool // auto detect grouped message
	VideoQuality VideoQuality

	// resume opts
	Continue, Restart bool

	// serve
	Serve bool
	Port  int
}

func Run(ctx context.Context, c *telegram.Client, kvd storage.Storage, opts Options) (rerr error) {
	pool := dcpool.NewPool(c,
		int64(viper.GetInt(consts.FlagPoolSize)),
		tclient.NewDefaultMiddlewares(ctx, viper.GetDuration(consts.FlagReconnectTimeout))...)
	defer multierr.AppendInvoke(&rerr, multierr.Close(pool))

	urls, err := tmessage.Parse(tmessage.FromURL(ctx, pool, kvd, opts.URLs))
	if err != nil {
		return err
	}
	var (
		files    []*tmessage.Dialog
		channels map[*tmessage.Dialog]*takeoutChannel
		export   *takeoutExport
	)
	if opts.Takeout && len(opts.Files) > 0 && !opts.Group && !opts.Serve {
		files, channels, export, err = openTakeoutFiles(ctx, pool, kvd, opts)
		if export != nil {
			defer func() {
				multierr.AppendInto(&rerr, export.session.Finish(ctx, rerr == nil && ctx.Err() == nil))
			}()
		}
	} else {
		files, err = tmessage.Parse(tmessage.FromFile(ctx, pool, kvd, opts.Files, true))
	}
	if err != nil {
		return err
	}
	dialogs := [][]*tmessage.Dialog{urls, files}

	selector := newMediaSelector(ctx, c.API(), opts.VideoQuality)
	if opts.Serve {
		return serve(ctx, kvd, pool, dialogs, opts.Port, opts.Takeout, selector)
	}

	manager := peers.Options{Storage: storage.NewPeers(kvd)}.Build(pool.Default(ctx))

	it, err := newIter(pool, manager, dialogs, opts, viper.GetDuration(consts.FlagDelay), selector)
	if err != nil {
		return err
	}
	it.takeoutChannels = channels

	if !opts.Restart {
		// resume download and ask user to continue
		if err = resume(ctx, kvd, it, !opts.Continue); err != nil {
			return err
		}
	} else {
		color.Yellow("Restart download by 'restart' flag")
	}

	defer func() { // save progress
		if rerr != nil { // download is interrupted
			multierr.AppendInto(&rerr, saveProgress(context.WithoutCancel(ctx), kvd, it))
		} else { // if finished, we should clear resume key
			multierr.AppendInto(&rerr, kvd.Delete(ctx, key.Resume(it.Fingerprint())))
		}
	}()

	dlProgress := prog.New(utils.Byte.FormatBinaryBytes)
	dlProgress.SetNumTrackersExpected(it.Total())
	if !viper.GetBool(consts.FlagDisableProgressPS) {
		prog.EnablePS(ctx, dlProgress)
	}

	options := downloader.Options{
		Pool:     pool,
		Threads:  viper.GetInt(consts.FlagThreads),
		Iter:     it,
		Progress: newProgress(dlProgress, it, opts),
	}
	if export != nil {
		options.TakeoutClient = export.session.Client
	}
	limit := viper.GetInt(consts.FlagLimit)

	logctx.From(ctx).Info("Start download",
		zap.String("dir", opts.Dir),
		zap.Bool("rewrite_ext", opts.RewriteExt),
		zap.Bool("skip_same", opts.SkipSame),
		zap.Int("threads", options.Threads),
		zap.Int("limit", limit))

	color.Green("All files will be downloaded to '%s' dir", opts.Dir)

	go dlProgress.Render()
	defer func() {
		prog.Wait(ctx, dlProgress)
		for _, dialog := range it.dialogs {
			channel := channels[dialog]
			if channel == nil {
				continue
			}
			fmt.Printf("Takeout channel %d: %d listed, %d found, %d saved, %d unavailable, %d file errors\n",
				channel.peer.ChannelID, len(dialog.Messages), channel.found, channel.saved.Load(),
				channel.unavailable, channel.failed.Load())
			if channel.onlyMine {
				color.Yellow("Takeout fallback for channel %d searched only your own messages", channel.peer.ChannelID)
			}
		}

		// Notify user if any messages were skipped due to deletion
		// This is deferred to ensure it shows after progress rendering completes
		if skipped := it.SkippedDeleted(); skipped > 0 {
			deletedIDs := it.DeletedIDs()
			if len(deletedIDs) <= 5 {
				// Show all IDs if 5 or fewer
				color.Yellow("⚠️  %d message(s) were skipped because they were deleted: %v", skipped, deletedIDs)
			} else {
				// Show first 5 and indicate there are more
				color.Yellow("⚠️  %d message(s) were skipped because they were deleted: %v... and %d more",
					skipped, deletedIDs[:5], len(deletedIDs)-5)
			}
		}
	}()

	return downloader.New(options).Download(ctx, limit)
}

func resume(ctx context.Context, kvd storage.Storage, iter *iter, ask bool) error {
	logctx.From(ctx).Debug("Check resume key",
		zap.String("fingerprint", iter.Fingerprint()))

	b, err := kvd.Get(ctx, key.Resume(iter.Fingerprint()))
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	if len(b) == 0 { // no progress
		return nil
	}

	finished := make(map[int]struct{})
	if err = json.Unmarshal(b, &finished); err != nil {
		return err
	}

	// finished is empty, no need to resume
	if len(finished) == 0 {
		return nil
	}

	confirm := false
	resumeStr := fmt.Sprintf("Found unfinished download, continue from '%d/%d'", len(finished), iter.Total())
	if ask {
		if err = survey.AskOne(&survey.Confirm{
			Message: color.YellowString(resumeStr + "?"),
		}, &confirm); err != nil {
			return err
		}
	} else {
		color.Yellow(resumeStr)
		confirm = true
	}

	logctx.From(ctx).Debug("Resume download",
		zap.Int("finished", len(finished)))

	if !confirm {
		// clear resume key
		return kvd.Delete(ctx, key.Resume(iter.Fingerprint()))
	}

	iter.SetFinished(finished)
	return nil
}

func saveProgress(ctx context.Context, kvd storage.Storage, it *iter) error {
	finished := it.Finished()
	logctx.From(ctx).Debug("Save progress",
		zap.Int("finished", len(finished)))

	b, err := json.Marshal(finished)
	if err != nil {
		return err
	}
	return kvd.Set(ctx, key.Resume(it.Fingerprint()), b)
}
