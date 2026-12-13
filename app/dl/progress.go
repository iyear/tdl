package dl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fatih/color"
	"github.com/gabriel-vasile/mimetype"
	"github.com/go-faster/errors"
	pw "github.com/jedib0t/go-pretty/v6/progress"

	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/util/fsutil"
	"github.com/iyear/tdl/pkg/prog"
	"github.com/iyear/tdl/pkg/utils"
)

type progress struct {
	pw       pw.Writer
	trackers *sync.Map // map[ID]*pw.Tracker
	opts     Options

	it *iter
}

func newProgress(p pw.Writer, it *iter, opts Options) *progress {
	return &progress{
		pw:       p,
		trackers: &sync.Map{},
		opts:     opts,
		it:       it,
	}
}

func (p *progress) OnAdd(elem downloader.Elem) {
	tracker := prog.AppendTracker(p.pw, utils.Byte.FormatBinaryBytes, p.elemString(elem), elem.File().Size())
	p.trackers.Store(elem.(*iterElem).id, tracker)
}

func (p *progress) OnDownload(elem downloader.Elem, state downloader.ProgressState) {
	tracker, ok := p.trackers.Load(elem.(*iterElem).id)
	if !ok {
		return
	}

	t := tracker.(*pw.Tracker)
	t.UpdateTotal(state.Total)
	t.SetValue(state.Downloaded)
}

func (p *progress) OnDone(elem downloader.Elem, err error) {
	if err := p.finalize(elem, err); err != nil && elem.(*iterElem).takeout != nil {
		p.it.mu.Lock()
		p.it.takeoutFailures = append(p.it.takeoutFailures, err)
		p.it.mu.Unlock()
	}
}

func (p *progress) finalize(elem downloader.Elem, err error) error {
	e := elem.(*iterElem)

	tracker, _ := p.trackers.LoadAndDelete(e.id)
	t, _ := tracker.(*pw.Tracker)

	closeErr := e.to.Close()
	if err == nil && closeErr != nil {
		err = errors.Wrap(closeErr, "close file")
	}
	if err == nil {
		err = p.donePost(e)
	}
	if err != nil {
		_ = os.Remove(e.to.Name())
		if !errors.Is(err, context.Canceled) { // don't report user cancel
			if e.takeout != nil {
				e.takeout.failed.Add(1)
			}
			p.fail(t, elem, err)
		}
		return fmt.Errorf("%s: %w", p.elemString(elem), err)
	}

	p.it.Finish(e.logicalPos)
	if e.takeout != nil {
		e.takeout.saved.Add(1)
	}
	if t != nil {
		t.MarkAsDone()
	}
	return nil
}

func (p *progress) donePost(elem *iterElem) error {
	stat, err := os.Stat(elem.to.Name())
	if err != nil {
		return errors.Wrap(err, "stat downloaded file")
	}
	if stat.Size() != elem.Size() {
		return fmt.Errorf("incomplete file: downloaded %d bytes, expected %d", stat.Size(), elem.Size())
	}
	newfile := strings.TrimSuffix(filepath.Base(elem.to.Name()), tempExt)

	if p.opts.RewriteExt {
		mime, err := mimetype.DetectFile(elem.to.Name())
		if err != nil {
			return errors.Wrap(err, "detect mime")
		}
		ext := mime.Extension()
		if ext != "" && (filepath.Ext(newfile) != ext) {
			newfile = fsutil.GetNameWithoutExt(newfile) + ext
		}
	}

	// Set file modification time to message date if available
	if elem.file.Date > 0 {
		fileTime := time.Unix(elem.file.Date, 0)
		if err := os.Chtimes(elem.to.Name(), fileTime, fileTime); err != nil {
			return errors.Wrap(err, "set file time")
		}
	}

	newpath := filepath.Join(filepath.Dir(elem.to.Name()), newfile)
	if err := os.Rename(elem.to.Name(), newpath); err != nil {
		return errors.Wrap(err, "rename file")
	}
	return nil
}

func (p *progress) fail(t *pw.Tracker, elem downloader.Elem, err error) {
	p.pw.Log(color.RedString("%s error: %s", p.elemString(elem), err.Error()))
	if t != nil {
		t.MarkAsErrored()
	}
}

func (p *progress) elemString(elem downloader.Elem) string {
	e := elem.(*iterElem)
	name := fmt.Sprintf("%s(%d):%d -> %s",
		e.dialogName,
		e.dialogID,
		e.fromMsg.ID,
		strings.TrimSuffix(e.to.Name(), tempExt))
	if e.file.shortEdge > 0 {
		return fmt.Sprintf("%s [%dp]", name, e.file.shortEdge)
	}
	return name
}
