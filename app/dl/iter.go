package dl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/go-faster/errors"
	"github.com/gotd/td/constant"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"go.uber.org/atomic"
	"go.uber.org/zap"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/core/tmedia"
	"github.com/iyear/tdl/core/util/fsutil"
	"github.com/iyear/tdl/core/util/tutil"
	"github.com/iyear/tdl/pkg/filterMap"
	"github.com/iyear/tdl/pkg/tmessage"
	"github.com/iyear/tdl/pkg/tplfunc"
	"github.com/iyear/tdl/pkg/utils"
)

const tempExt = ".tmp"

type fileTemplate struct {
	DialogID     int64
	MessageID    int
	MessageDate  int64
	FileName     string
	FileCaption  string
	FileSize     string
	DownloadDate int64
}

type albumMessageKey struct {
	peerID    constant.TDLibPeerID
	messageID int
}

type iter struct {
	media   mediaSelector
	pool    dcpool.Pool
	manager *peers.Manager
	dialogs []*tmessage.Dialog
	tpl     *template.Template
	include filterMap.Extensions
	exclude filterMap.Extensions
	opts    Options
	delay   time.Duration

	mu                *sync.Mutex
	finished          map[string]struct{}
	fingerprint       string
	seenAlbumMessages map[albumMessageKey]struct{}
	// This param is kept for potential future use but is currently unused.
	// preSum       []int
	logicalPos   int // logical position for finished tracking
	dialogIndex  int // physical position: current dialog in dialogs array
	messageIndex int // physical position: current message in dialog.Messages array

	// TODO(Hexa): counter is de facto not be used in the codebase, but I perfer to reserve it. The key point is whether it still needs to be atomic or not.
	counter        *atomic.Int64
	skippedDeleted *atomic.Int64 // count of skipped deleted messages
	deletedIDs     []string      // IDs of deleted messages (format: "dialogID/messageID")
	pending        []*iterElem
	elem           *iterElem
	err            error
}

func newIter(pool dcpool.Pool, manager *peers.Manager, dialog [][]*tmessage.Dialog,
	opts Options, delay time.Duration,
) (*iter, error) {
	tpl, err := template.New("dl").
		Funcs(tplfunc.FuncMap(tplfunc.All...)).
		Parse(opts.Template)
	if err != nil {
		return nil, errors.Wrap(err, "parse template")
	}

	dialogs := flatDialogs(dialog)
	// if msgs is empty, return error to avoid range out of index
	if len(dialogs) == 0 {
		return nil, errors.Errorf("you must specify at least one message")
	}

	includeMap := filterMap.NewExtensions(opts.Include)
	excludeMap := filterMap.NewExtensions(opts.Exclude)

	// to keep fingerprint stable
	sortDialogs(dialogs, opts.Desc)

	return &iter{
		pool:    pool,
		manager: manager,
		dialogs: dialogs,
		opts:    opts,
		include: includeMap,
		exclude: excludeMap,
		tpl:     tpl,
		delay:   delay,

		mu:                &sync.Mutex{},
		finished:          make(map[string]struct{}),
		fingerprint:       fingerprint(dialogs, opts.VideoQuality),
		seenAlbumMessages: make(map[albumMessageKey]struct{}),
		// This param is kept for potential future use but is currently unused.
		// preSum:       preSum(dialogs),
		logicalPos:     0,
		dialogIndex:    0,
		messageIndex:   0,
		counter:        atomic.NewInt64(-1),
		skippedDeleted: atomic.NewInt64(0),
		deletedIDs:     make([]string, 0),
		err:            nil,
	}, nil
}

func (i *iter) Next(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		i.err = ctx.Err()
		return false
	default:
	}

	// if delay is set, sleep for a while for each iteration
	if i.delay > 0 && (i.dialogIndex+i.messageIndex) > 0 { // skip first delay
		time.Sleep(i.delay)
	}

	for {
		if len(i.pending) == 0 {
			ok, skip := i.process(ctx)
			if skip {
				continue
			}
			if !ok {
				return false
			}
		}

		elem := i.pending[0]
		i.pending = i.pending[1:]
		ok, skip := i.openMedia(elem)
		if !skip {
			return ok
		}
	}
}

func (i *iter) process(ctx context.Context) (ret bool, skip bool) {
	i.mu.Lock()
	defer i.mu.Unlock()

	// end of iteration or error occurred
	if i.dialogIndex >= len(i.dialogs) || i.messageIndex >= len(i.dialogs[i.dialogIndex].Messages) || i.err != nil {
		return false, false
	}

	peer, msg := i.dialogs[i.dialogIndex].Peer, i.dialogs[i.dialogIndex].Messages[i.messageIndex]

	// Record current logical position before processing
	startLogicalPos := i.logicalPos

	// Defer physical position increment
	defer func() {
		if i.messageIndex++; i.dialogIndex < len(i.dialogs) && i.messageIndex >= len(i.dialogs[i.dialogIndex].Messages) {
			i.dialogIndex++
			i.messageIndex = 0
		}
	}()

	// Fast path: skip messages already finished in a prior run without resolving
	// them via the Telegram API. Resuming a large download with --continue used
	// to stall here, because every finished message still triggered a
	// messages.GetHistory request (FromInputPeer + GetSingleMessage) before
	// reaching the finished check below.
	//
	// Restricted to non-group mode: group mode advances logicalPos by the album
	// size, which is only known after fetching the message, so skipping here
	// would desync logicalPos from the saved progress. Paid files have separate
	// keys, so a partially completed paid message still reaches the API lookup.
	if !i.opts.Group {
		if _, ok := i.finished[strconv.Itoa(startLogicalPos)]; ok {
			i.logicalPos++
			return false, true
		}
	}

	from, err := i.manager.FromInputPeer(ctx, peer)
	if err != nil {
		i.err = errors.Wrap(err, "resolve from input peer")
		return false, false
	}
	message, err := tutil.GetSingleMessage(ctx, i.pool.Default(ctx), peer, msg)
	if err != nil {
		// Check if the error is due to a deleted message
		if errors.Is(err, tutil.ErrMessageDeleted) {
			logctx.From(ctx).Info("Message may be deleted, skipping",
				zap.Int64("dialog_id", tutil.GetInputPeerID(peer)),
				zap.Int("message_id", msg),
			)
			i.skippedDeleted.Inc()                                                                     // increment skipped deleted counter
			i.deletedIDs = append(i.deletedIDs, fmt.Sprintf("%d/%d", tutil.GetInputPeerID(peer), msg)) // track deleted message ID
			i.logicalPos++                                                                             // increment logical position for skipped message
			return false, true
		}
		i.err = errors.Wrap(err, "resolve message")
		return false, false
	}

	if _, ok := message.GetGroupedID(); ok && i.opts.Group {
		return i.processGrouped(ctx, message, from, startLogicalPos)
	}

	i.queueMessage(ctx, message, from, startLogicalPos)
	i.logicalPos++
	queued := len(i.pending) > 0
	return queued, !queued
}

func (i *iter) queueMessage(ctx context.Context, message *tg.Message, from peers.Peer, logicalPos int) {
	attachment, _ := message.GetMedia()
	if paid, ok := attachment.(*tg.MessageMediaPaidMedia); ok {
		i.queuePaid(ctx, message, from, logicalPos, paid)
		return
	}

	key := strconv.Itoa(logicalPos)
	if _, done := i.finished[key]; done {
		return
	}
	item, ok := tmedia.ExtractMedia(attachment)
	if !ok {
		logctx.From(ctx).Warn("Message has no media",
			zap.Int64("dialog_id", from.ID()),
			zap.Int("message_id", message.ID),
		)

		return
	}

	selected := i.media.selectMedia(attachment, item)
	i.pending = append(i.pending, &iterElem{
		resumeKey: key, from: from, fromMsg: message,
		file: selected.Media, shortEdge: selected.shortEdge, opts: i.opts,
	})
}

func (i *iter) queuePaid(ctx context.Context, message *tg.Message, from peers.Peer, logicalPos int,
	paid *tg.MessageMediaPaidMedia,
) {
	available := false
	for index, item := range tmedia.GetPaidMedia(paid) {
		available = true
		key := fmt.Sprintf("%d/%d", logicalPos, index)
		if _, done := i.finished[key]; done {
			continue
		}
		// GetPaidMedia only yields full items and preserves their original indices.
		raw := paid.ExtendedMedia[index].(*tg.MessageExtendedMedia).Media
		selected := i.media.selectMedia(raw, item)
		elem := &iterElem{
			resumeKey: key, from: from, fromMsg: message,
			file: selected.Media, shortEdge: selected.shortEdge, opts: i.opts,
		}
		if len(paid.ExtendedMedia) > 1 {
			elem.paidIndex = index + 1
		}
		i.pending = append(i.pending, elem)
	}
	if !available {
		logctx.From(ctx).Warn("Paid message has no downloadable media",
			zap.Int64("dialog_id", from.ID()),
			zap.Int("message_id", message.ID),
		)
	}
}

func (i *iter) openMedia(elem *iterElem) (bool, bool) {
	// process include and exclude
	ext := filepath.Ext(elem.file.Name)
	if len(i.include) > 0 && !i.include.Contains(ext) {
		return false, true
	}
	if i.exclude.Contains(ext) {
		return false, true
	}

	toName := bytes.Buffer{}
	err := i.tpl.Execute(&toName, &fileTemplate{
		DialogID:     elem.from.ID(),
		MessageID:    elem.fromMsg.ID,
		MessageDate:  int64(elem.fromMsg.Date),
		FileName:     elem.file.Name,
		FileCaption:  elem.fromMsg.Message,
		FileSize:     utils.Byte.FormatBinaryBytes(elem.file.Size),
		DownloadDate: time.Now().Unix(),
	})
	if err != nil {
		i.err = errors.Wrap(err, "execute template")
		return false, false
	}

	name := toName.String()
	if elem.paidIndex != 0 {
		ext := filepath.Ext(name)
		name = fmt.Sprintf("%s_%d%s", strings.TrimSuffix(name, ext), elem.paidIndex, ext)
	}
	if i.opts.SkipSame {
		if stat, err := os.Stat(filepath.Join(i.opts.Dir, name)); err == nil {
			if fsutil.GetNameWithoutExt(name) == fsutil.GetNameWithoutExt(stat.Name()) &&
				stat.Size() == elem.file.Size {
				return false, true
			}
		}
	}

	path := filepath.Join(i.opts.Dir, name+tempExt)

	// #113. If path contains dirs, create it. So now we support nested dirs.
	if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		i.err = errors.Wrap(err, "create dir")
		return false, false
	}

	to, err := os.Create(path)
	if err != nil {
		i.err = errors.Wrap(err, "create file")
		return false, false
	}

	elem.id = int(i.counter.Inc())
	elem.to = to
	i.elem = elem
	return true, false
}

func (i *iter) processGrouped(ctx context.Context, message *tg.Message, from peers.Peer, startLogicalPos int) (bool, bool) {
	grouped, err := tutil.GetGroupedMessages(ctx, i.pool.Default(ctx), from.InputPeer(), message)
	if err != nil {
		i.err = errors.Wrapf(err, "resolve grouped message %d/%d", from.ID(), message.ID)
		return false, false
	}

	peerID := from.TDLibPeerID()
	for idx, msg := range grouped {
		logicalPos := startLogicalPos + idx
		key := albumMessageKey{peerID: peerID, messageID: msg.ID}
		if _, seen := i.seenAlbumMessages[key]; seen {
			continue
		}
		// A previously finished member also counts as seen on resume.
		i.seenAlbumMessages[key] = struct{}{}

		i.queueMessage(ctx, msg, from, logicalPos)
	}

	// Keep the original positions for resume data, including duplicate members.
	i.logicalPos += len(grouped)

	queued := len(i.pending) > 0
	return queued, !queued
}

func (i *iter) Value() downloader.Elem {
	return i.elem
}

func (i *iter) Err() error {
	return i.err
}

func (i *iter) SetFinished(finished map[string]struct{}) {
	i.mu.Lock()
	defer i.mu.Unlock()

	i.finished = finished
}

func (i *iter) Finished() map[string]struct{} {
	i.mu.Lock()
	defer i.mu.Unlock()

	return maps.Clone(i.finished)
}

func (i *iter) Fingerprint() string {
	return i.fingerprint
}

func (i *iter) Finish(key string) {
	i.mu.Lock()
	defer i.mu.Unlock()

	i.finished[key] = struct{}{}
}

func (i *iter) Total() int {
	i.mu.Lock()
	defer i.mu.Unlock()

	total := 0
	for _, m := range i.dialogs {
		total += len(m.Messages)
	}
	return total
}

func (i *iter) SkippedDeleted() int64 {
	return i.skippedDeleted.Load()
}

func (i *iter) DeletedIDs() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.deletedIDs
}

// positionToLogicalIndex converts physical position (dialogIndex, messageIndex) to logical index
// This method is kept for potential future use but is currently unused.
// func (i *iter) positionToLogicalIndex(dialogIdx, messageIdx int) int {
// 	return i.preSum[dialogIdx] + messageIdx
// }

func flatDialogs(dialogs [][]*tmessage.Dialog) []*tmessage.Dialog {
	res := make([]*tmessage.Dialog, 0)
	for _, d := range dialogs {
		if len(d) == 0 {
			continue
		}
		res = append(res, d...)
	}
	return res
}

func sortDialogs(dialogs []*tmessage.Dialog, desc bool) {
	sort.Slice(dialogs, func(i, j int) bool {
		return tutil.GetInputPeerID(dialogs[i].Peer) <
			tutil.GetInputPeerID(dialogs[j].Peer) // increasing order
	})

	for _, m := range dialogs {
		sort.Slice(m.Messages, func(i, j int) bool {
			if desc {
				return m.Messages[i] > m.Messages[j]
			}
			return m.Messages[i] < m.Messages[j]
		})
	}
}

// preSum of dialogs
// This method is kept for potential future use but is currently unused.
// func preSum(dialogs []*tmessage.Dialog) []int {
// 	sum := make([]int, len(dialogs)+1)
// 	for i, m := range dialogs {
// 		sum[i+1] = sum[i] + len(m.Messages)
// 	}
// 	return sum
// }

func fingerprint(dialogs []*tmessage.Dialog, quality VideoQuality) string {
	endian := binary.BigEndian
	buf, b := &bytes.Buffer{}, make([]byte, 8)
	for _, m := range dialogs {
		endian.PutUint64(b, uint64(tutil.GetInputPeerID(m.Peer)))
		buf.Write(b)
		for _, msg := range m.Messages {
			endian.PutUint64(b, uint64(msg))
			buf.Write(b)
		}
	}

	id := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	if quality == OriginalVideoQuality { // Keep checkpoints from before quality selection usable in original mode.
		return id
	}
	return id + "-video-" + quality.String()
}
