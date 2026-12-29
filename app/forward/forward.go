package forward

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/go-faster/errors"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	pw "github.com/jedib0t/go-pretty/v6/progress"
	"github.com/spf13/viper"
	"go.uber.org/multierr"

	"github.com/iyear/tdl/app/internal/tctx"
	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/forwarder"
	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/tclient"
	"github.com/iyear/tdl/core/util/tutil"
	"github.com/iyear/tdl/pkg/consts"
	"github.com/iyear/tdl/pkg/prog"
	"github.com/iyear/tdl/pkg/texpr"
	"github.com/iyear/tdl/pkg/tmessage"
)

type Options struct {
	From   []string
	To     string
	Edit   string
	Mode   forwarder.Mode
	Silent bool
	DryRun bool
	Single bool
	Desc   bool

	Continue, Restart bool
}

func Run(ctx context.Context, c *telegram.Client, kvd storage.Storage, opts Options) (rerr error) {
	if opts.To == "-" || opts.Edit == "-" {
		fg := texpr.NewFieldsGetter(nil)

		fields, err := fg.Walk(exprEnv(nil, nil))
		if err != nil {
			return fmt.Errorf("failed to walk fields: %w", err)
		}

		fmt.Print(fg.Sprint(fields, true))
		return nil
	}

	ctx = tctx.WithKV(ctx, kvd)

	pool := dcpool.NewPool(c,
		int64(viper.GetInt(consts.FlagPoolSize)),
		tclient.NewDefaultMiddlewares(ctx, viper.GetDuration(consts.FlagReconnectTimeout))...)
	defer multierr.AppendInvoke(&rerr, multierr.Close(pool))

	ctx = tctx.WithPool(ctx, pool)

	dialogs, err := collectDialogs(ctx, opts.From, opts.Desc)
	if err != nil {
		return errors.Wrap(err, "collect dialogs")
	}

	manager := peers.Options{Storage: storage.NewPeers(kvd)}.Build(pool.Default(ctx))

	to, target, err := resolveDest(ctx, manager, opts.To)
	if err != nil {
		return errors.Wrap(err, "resolve dest peer")
	}

	edit, err := resolveEdit(opts.Edit)
	if err != nil {
		return errors.Wrap(err, "resolve edit")
	}

	total := totalMessages(dialogs)
	iterOpts := iterOptions{
		manager: manager,
		pool:    pool,
		to:      to,
		edit:    edit,
		dialogs: dialogs,
		mode:    opts.Mode,
		silent:  opts.Silent,
		dryRun:  opts.DryRun,
		grouped: !opts.Single,
		delay:   viper.GetDuration(consts.FlagDelay),
	}
	fwOpts := forwarder.Options{
		Pool:    pool,
		Threads: viper.GetInt(consts.FlagThreads),
	}
	if !opts.DryRun && total > 0 {
		checkpointKey := forwardResumeKey(iterOpts, target)
		finished, err := loadProgress(ctx, kvd, checkpointKey, opts)
		if err != nil {
			return err
		}
		iterOpts.finished = finished
		fwOpts.WasSent = finished.wasSent
		fwOpts.OnSent = finished.record
		total -= finished.countCompleted(dialogs)

		defer func() {
			multierr.AppendInto(&rerr, finishProgress(context.WithoutCancel(ctx), kvd, checkpointKey, finished, rerr))
		}()
	}

	fwProgress := prog.New(pw.FormatNumber)
	fwProgress.SetNumTrackersExpected(total)
	if !viper.GetBool(consts.FlagDisableProgressPS) {
		prog.EnablePS(ctx, fwProgress)
	}

	fwOpts.Iter = newIter(iterOpts)
	fwOpts.Progress = newProgress(fwProgress)
	fwOpts.OnThumbnailTimeout = func(messageID int, timeout time.Duration) {
		fwProgress.Log("Thumbnail download for message %d timed out after %s. Continuing without a thumbnail.", messageID, timeout)
	}

	go fwProgress.Render()
	defer prog.Wait(ctx, fwProgress)

	return forwarder.New(fwOpts).Forward(ctx)
}

func collectDialogs(ctx context.Context, input []string, desc bool) ([]*tmessage.Dialog, error) {
	var dialogs []*tmessage.Dialog

	for _, p := range input {
		var (
			d   []*tmessage.Dialog
			err error
		)

		switch {
		case strings.HasPrefix(p, "http"):
			d, err = tmessage.Parse(tmessage.FromURL(ctx, tctx.Pool(ctx), tctx.KV(ctx), []string{p}))
			if err != nil {
				return nil, errors.Wrap(err, "parse from url")
			}
		default:
			d, err = tmessage.Parse(tmessage.FromFile(ctx, tctx.Pool(ctx), tctx.KV(ctx), []string{p}, false))
			if err != nil {
				return nil, errors.Wrap(err, "parse from file")
			}
		}

		if desc {
			for _, dd := range d {
				for i, j := 0, len(dd.Messages)-1; i < j; i, j = i+1, j-1 {
					dd.Messages[i], dd.Messages[j] = dd.Messages[j], dd.Messages[i]
				}
			}
		}

		dialogs = append(dialogs, d...)
	}

	return dialogs, nil
}

// resolveDest compiles the destination and returns the resolved peer for a direct CHAT argument.
func resolveDest(ctx context.Context, manager *peers.Manager, input string) (*vm.Program, tg.InputPeerClass, error) {
	compile := func(i string, peer tg.InputPeerClass) (*vm.Program, tg.InputPeerClass, error) {
		// we pass empty peer and message to enable type checking
		program, err := expr.Compile(i, expr.Env(exprEnv(nil, nil)))
		return program, peer, err
	}

	// default
	if input == "" {
		return compile(`""`, nil)
	}

	// file
	if exp, err := os.ReadFile(input); err == nil {
		return compile(string(exp), nil)
	}

	// chat
	if peer, err := tutil.GetInputPeer(ctx, manager, input); err == nil {
		// convert to const string
		return compile(fmt.Sprintf(`"%s"`, input), peer.InputPeer())
	}

	// text
	return compile(input, nil)
}

// resolveEdit returns nil if input is empty, otherwise it returns a vm.Program. It can be a text or a file based on expression engine.
func resolveEdit(input string) (*vm.Program, error) {
	compile := func(i string) (*vm.Program, error) {
		// we pass empty peer and message to enable type checking
		return expr.Compile(i, expr.Env(exprEnv(nil, nil)), expr.AsKind(reflect.String))
	}

	// no edit, nil program
	if input == "" {
		return nil, nil
	}

	// file
	if exp, err := os.ReadFile(input); err == nil {
		return compile(string(exp))
	}

	// text
	return compile(input)
}

func totalMessages(dialogs []*tmessage.Dialog) int {
	var total int
	for _, d := range dialogs {
		total += len(d.Messages)
	}
	return total
}
