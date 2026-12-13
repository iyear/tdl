package dl

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/middlewares/takeout"
	"github.com/iyear/tdl/pkg/tmessage"
)

// takeoutExport owns the main API for the lifetime of a dl invocation.
type takeoutExport struct {
	dcpool.Pool
	sessionID int64
	mu        sync.Mutex
	sources   map[*tmessage.Dialog]*takeoutDialog
	api       *tg.Client
	ranges    []tg.MessageRange
}

// Takeout wraps each media DC with the same session used to read messages.
func (e *takeoutExport) Takeout(ctx context.Context, dc int) *tg.Client {
	return tg.NewClient(takeout.Middleware(e.sessionID).Handle(e.Client(ctx, dc).Invoker()))
}

func (e *takeoutExport) finish(ctx context.Context, success bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return takeout.Finish(ctx, e.api.Invoker(), success)
}

func (e *takeoutExport) messageRanges(ctx context.Context) ([]tg.MessageRange, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ranges == nil {
		ranges, err := e.api.MessagesGetSplitRanges(ctx)
		if err != nil {
			return nil, fmt.Errorf("get Takeout message ranges: %w", err)
		}
		if len(ranges) == 0 {
			ranges = []tg.MessageRange{{MinID: 1, MaxID: math.MaxInt32}}
		}
		e.ranges = ranges
	}
	return e.ranges, nil
}

func (e *takeoutExport) rangedAPI(ctx context.Context) (*tg.Client, error) {
	ranges, err := e.messageRanges(ctx)
	if err != nil {
		return nil, err
	}
	// Desktop uses the last split for broadcast channels.
	return takeout.WithMessagesRange(e.api, ranges[len(ranges)-1]), nil
}

type takeoutDialog struct {
	export *takeoutExport
	peer   *tg.InputPeerChannel
	selfID int64 // non-zero only for the current account's Saved Messages
	name   string

	// Only the iterator changes the lookup mode and replaces the batch.
	useHistory bool
	onlyMine   bool
	batch      map[int]*tg.Message

	found       int
	unavailable int
	saved       atomic.Int64
	failed      atomic.Int64
}

func (d *takeoutDialog) description() string {
	if d.selfID != 0 {
		return d.name
	}
	return fmt.Sprintf("channel %d", d.peer.ChannelID)
}

func (d *takeoutDialog) id() int64 {
	if d.selfID != 0 {
		return d.selfID
	}
	return d.peer.ChannelID
}

var errTakeoutMessageUnavailable = errors.New("message unavailable in Takeout")

func (c *takeoutDialog) message(ctx context.Context, ids []int) (*tg.Message, error) {
	id := ids[0]
	if c.selfID != 0 {
		return c.savedMessage(ctx, id, false)
	}
	peer := &tg.PeerChannel{ChannelID: c.peer.ChannelID}
	if !c.useHistory {
		message, err := c.batchMessage(ctx, peer, ids)
		if err != nil || message != nil {
			return message, err
		}
	}
	api, err := c.export.rangedAPI(ctx)
	if err != nil {
		return nil, err
	}
	offset := takeoutHistoryOffset(id)
	if !c.onlyMine {
		reply, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
			Peer: c.peer, OffsetID: offset, Limit: 1,
		})
		if err == nil {
			return exportMessage(reply, peer, id)
		}
		if !tgerr.Is(err, "CHANNEL_PRIVATE") {
			return nil, fmt.Errorf("invoke messages.getHistory in Takeout: %w", err)
		}
		c.onlyMine = true
		c.useHistory = true
	}
	reply, err := api.MessagesSearch(ctx, &tg.MessagesSearchRequest{
		Peer: c.peer, FromID: &tg.InputPeerSelf{}, Filter: &tg.InputMessagesFilterEmpty{},
		OffsetID: offset, Limit: 1,
	})
	if err != nil {
		return nil, fmt.Errorf("search for own messages in Takeout: %w", err)
	}
	return exportMessage(reply, peer, id)
}

func takeoutHistoryOffset(id int) int {
	if id == math.MaxInt32 {
		return 0
	}
	return id + 1
}

// Saved Messages uses the split containing the message, not the last
// broadcast split. The history lookup and file refresh must use the same split.
func (c *takeoutDialog) savedMessage(ctx context.Context, id int, refresh bool) (*tg.Message, error) {
	ranges, err := c.export.messageRanges(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range ranges {
		if id < r.MinID || id > r.MaxID {
			continue
		}
		api := takeout.WithMessagesRange(c.export.api, r)
		var reply tg.MessagesMessagesClass
		if refresh {
			reply, err = api.MessagesGetMessages(ctx, []tg.InputMessageClass{&tg.InputMessageID{ID: id}})
		} else {
			reply, err = api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
				Peer: &tg.InputPeerSelf{}, OffsetID: takeoutHistoryOffset(id), Limit: 1,
			})
		}
		if err != nil {
			return nil, fmt.Errorf("read Saved Messages in Takeout: %w", err)
		}
		return exportMessage(reply, &tg.PeerUser{UserID: c.selfID}, id)
	}
	return nil, errTakeoutMessageUnavailable
}

func (c *takeoutDialog) refreshMessage(ctx context.Context, id int) (*tg.Message, error) {
	if c.selfID != 0 {
		return c.savedMessage(ctx, id, true)
	}
	// Workers must neither reuse stale references nor race the iterator's batch.
	fresh := takeoutDialog{export: c.export, peer: c.peer}
	return fresh.message(ctx, []int{id})
}

// Cache missing IDs too so each batch is requested at most once.
func (c *takeoutDialog) batchMessage(ctx context.Context, peer tg.PeerClass, ids []int) (*tg.Message, error) {
	if message, ok := c.batch[ids[0]]; ok {
		return message, nil
	}
	input := make([]tg.InputMessageClass, len(ids))
	for i, id := range ids {
		input[i] = &tg.InputMessageID{ID: id}
	}
	reply, err := c.export.api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{Channel: inputChannel(c.peer), ID: input})
	if err != nil {
		switch {
		case tgerr.Is(err, "CHANNEL_PRIVATE", "CHANNEL_INVALID", "PEER_ID_INVALID"):
			c.useHistory = true
		case tgerr.Is(err, "MSG_ID_INVALID"):
			// Only the current message may be missing.
		default:
			return nil, fmt.Errorf("invoke channels.getMessages in Takeout: %w", err)
		}
		return nil, nil
	}
	c.batch = make(map[int]*tg.Message, len(ids))
	for _, id := range ids {
		c.batch[id] = findExportedMessage(reply, peer, id)
	}
	return c.batch[ids[0]], nil
}

func exportMessage(reply tg.MessagesMessagesClass, peer tg.PeerClass, id int) (*tg.Message, error) {
	if message := findExportedMessage(reply, peer, id); message != nil {
		return message, nil
	}
	return nil, errTakeoutMessageUnavailable
}

func findExportedMessage(reply tg.MessagesMessagesClass, peer tg.PeerClass, id int) *tg.Message {
	modified, ok := reply.AsModified()
	if !ok {
		return nil
	}
	for _, raw := range modified.GetMessages() {
		if message, ok := raw.(*tg.Message); ok && message.ID == id && samePeer(message.PeerID, peer) {
			return message
		}
	}
	return nil
}
