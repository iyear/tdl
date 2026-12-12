package dl

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync/atomic"

	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/middlewares/takeout"
	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/util/tutil"
	"github.com/iyear/tdl/pkg/tmessage"
)

// takeoutExport owns the main API for the lifetime of a dl invocation.
type takeoutExport struct {
	session *dcpool.TakeoutSession
	api     *tg.Client
	ranged  *tg.Client
}

func (e *takeoutExport) rangedAPI(ctx context.Context) (*tg.Client, error) {
	if e.ranged == nil {
		ranges, err := e.api.MessagesGetSplitRanges(ctx)
		if err != nil {
			return nil, fmt.Errorf("get Takeout message ranges: %w", err)
		}
		r := tg.MessageRange{MinID: 1, MaxID: math.MaxInt32}
		if len(ranges) > 0 {
			// Desktop uses the last split for broadcast channels.
			r = ranges[len(ranges)-1]
		}
		e.ranged = takeout.WithMessagesRange(e.api, r)
	}
	return e.ranged, nil
}

type takeoutChannel struct {
	export *takeoutExport
	peer   *tg.InputPeerChannel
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

func openTakeoutFiles(ctx context.Context, pool dcpool.Pool, kvd storage.Storage, opts Options) (
	[]*tmessage.Dialog, map[*tmessage.Dialog]*takeoutChannel, *takeoutExport, error,
) {
	var manifests []tmessage.FileDialog
	channelOnly := len(opts.URLs) == 0
	for _, name := range opts.Files {
		file, err := tmessage.ReadFile(ctx, name, true)
		if err != nil {
			return nil, nil, nil, err
		}
		if len(file.Messages) != 0 {
			manifests = append(manifests, file)
			channelOnly = channelOnly && isBroadcastExport(file.Type)
		}
	}

	store := storage.NewPeers(kvd)
	manager := peers.Options{Storage: store}.Build(pool.Default(ctx))
	dialogs := make([]*tmessage.Dialog, 0, len(manifests))
	channels := make(map[*tmessage.Dialog]*takeoutChannel)
	var export *takeoutExport
	for _, file := range manifests {
		broadcast := isBroadcastExport(file.Type)
		// Older tdl exports omit the peer type. Preserve their ordinary
		// resolution order and use Takeout when it identifies a broadcast
		// channel or the numeric peer cannot be resolved.
		var normalErr error
		var known *tg.InputPeerChannel
		if !broadcast {
			peer, err := tutil.GetInputPeer(ctx, manager, fmt.Sprint(file.ID))
			normalErr = err
			if channel, ok := peer.(peers.Channel); ok && channel.IsBroadcast() {
				broadcast = true
				known, _ = channel.InputPeer().(*tg.InputPeerChannel)
			}
			if !broadcast && err == nil {
				dialogs = append(dialogs, &tmessage.Dialog{Peer: peer.InputPeer(), Messages: file.Messages})
				continue
			}
			if !broadcast && file.Type != "" {
				return nil, nil, export, fmt.Errorf("resolve chat %d: %w", file.ID, err)
			}
		}
		if export == nil {
			options := takeout.FileOptions()
			if channelOnly {
				options.MessageUsers = false
				options.MessageChats = false
				options.MessageMegagroups = false
			}
			session, err := pool.StartTakeout(ctx, options)
			if err != nil {
				return nil, nil, nil, err
			}
			export = &takeoutExport{session: session, api: session.Main()}
		}
		channel, err := export.resolveChannel(ctx, store, file, known)
		if err != nil {
			return nil, nil, export, fmt.Errorf("resolve Takeout channel %d: %w", file.ID, errors.Join(err, normalErr))
		}
		dialog := &tmessage.Dialog{Peer: channel.peer, Messages: file.Messages}
		dialogs = append(dialogs, dialog)
		channels[dialog] = channel
	}
	return dialogs, channels, export, nil
}

func isBroadcastExport(kind string) bool {
	return kind == "public_channel" || kind == "private_channel"
}

func (e *takeoutExport) resolveChannel(ctx context.Context, store peers.Storage, file tmessage.FileDialog, known *tg.InputPeerChannel) (*takeoutChannel, error) {
	// This is the channel key used by gotd's peers.Manager for this login namespace.
	key := peers.Key{Prefix: "channel_", ID: file.ID}
	cached, found, err := store.Find(ctx, key)
	if err != nil {
		return nil, err
	}
	if known == nil && found && cached.AccessHash != 0 {
		known = &tg.InputPeerChannel{ChannelID: file.ID, AccessHash: cached.AccessHash}
	}
	var verifyErr error
	if known != nil {
		channel, err := e.checkChannel(ctx, known)
		if err == nil {
			return channel, nil
		}
		if !tgerr.Is(err, "CHANNEL_INVALID", "CHANNEL_PRIVATE", "PEER_ID_INVALID") {
			return nil, err
		}
		verifyErr = err
	}
	peer, name, err := e.discoverChannel(ctx, file.ID)
	if err != nil {
		return nil, errors.Join(verifyErr, err)
	}
	channel, err := e.checkChannel(ctx, peer)
	if tgerr.Is(err, "CHANNEL_PRIVATE") {
		// Account-wide Desktop exports use the authorized dialog entity
		// directly when looking up history or the user's own messages.
		channel = &takeoutChannel{export: e, peer: peer, name: name}
	} else if err != nil {
		return nil, err
	}
	if channel.name == "" {
		channel.name = name
	}
	if channel.name == "" {
		channel.name = file.Name
	}
	if err := store.Save(ctx, key, peers.Value{AccessHash: channel.peer.AccessHash}); err != nil {
		return nil, err
	}
	return channel, nil
}

func (e *takeoutExport) checkChannel(ctx context.Context, peer *tg.InputPeerChannel) (*takeoutChannel, error) {
	reply, err := e.api.ChannelsGetChannels(ctx, []tg.InputChannelClass{inputChannel(peer)})
	if err != nil {
		return nil, fmt.Errorf("channels.getChannels: %w", err)
	}
	for _, entity := range reply.GetChats() {
		if p, name := broadcastPeer(entity, peer.ChannelID); p != nil {
			return &takeoutChannel{export: e, peer: p, name: name}, nil
		}
		// The input hash remains usable when the authoritative response has
		// no hash field (for example a minimal channel object).
		if ch, ok := entity.(*tg.Channel); ok && ch.ID == peer.ChannelID && ch.Broadcast {
			return &takeoutChannel{export: e, peer: peer, name: ch.Title}, nil
		}
	}
	return nil, fmt.Errorf("no broadcast channel %d in Telegram's response", peer.ChannelID)
}

func broadcastPeer(entity tg.ChatClass, id int64) (*tg.InputPeerChannel, string) {
	switch ch := entity.(type) {
	case *tg.Channel:
		if ch.ID == id && ch.Broadcast && !ch.Min && ch.AccessHash != 0 {
			return &tg.InputPeerChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}, ch.Title
		}
	case *tg.ChannelForbidden:
		if ch.ID == id && ch.Broadcast && ch.AccessHash != 0 {
			return &tg.InputPeerChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}, ch.Title
		}
	}
	return nil, ""
}

func inputChannel(peer *tg.InputPeerChannel) *tg.InputChannel {
	return &tg.InputChannel{ChannelID: peer.ChannelID, AccessHash: peer.AccessHash}
}

func (e *takeoutExport) discoverChannel(ctx context.Context, id int64) (*tg.InputPeerChannel, string, error) {
	peer, name, dialogsErr := e.findChannelInDialogs(ctx, id)
	if peer != nil {
		return peer, name, nil
	}
	for offset := 0; ; {
		reply, err := e.api.ChannelsGetLeftChannels(ctx, offset)
		if err != nil {
			return nil, "", errors.Join(dialogsErr, fmt.Errorf("channels.getLeftChannels: %w", err))
		}
		chats := reply.GetChats()
		for _, entity := range chats {
			if p, title := broadcastPeer(entity, id); p != nil {
				return p, title, nil
			}
		}
		offset += len(chats)
		page, more := reply.(*tg.MessagesChatsSlice)
		if !more || len(chats) == 0 || offset >= page.Count {
			return nil, "", errors.Join(dialogsErr, fmt.Errorf("no usable channel entity for %d in Telegram's response", id))
		}
	}
}

func (e *takeoutExport) findChannelInDialogs(ctx context.Context, id int64) (*tg.InputPeerChannel, string, error) {
	api, err := e.rangedAPI(ctx)
	if err != nil {
		return nil, "", err
	}
	req := tg.MessagesGetDialogsRequest{OffsetPeer: &tg.InputPeerEmpty{}, Limit: 100}
	for {
		reply, err := api.MessagesGetDialogs(ctx, &req)
		if err != nil {
			return nil, "", fmt.Errorf("invoke messages.getDialogs in Takeout: %w", err)
		}
		page, ok := reply.AsModified()
		if !ok {
			return nil, "", fmt.Errorf("unexpected Takeout dialogs response %T", reply)
		}
		for _, entity := range page.GetChats() {
			if peer, title := broadcastPeer(entity, id); peer != nil {
				return peer, title, nil
			}
		}
		if _, more := reply.(*tg.MessagesDialogsSlice); !more || len(page.GetDialogs()) == 0 {
			return nil, "", nil
		}
		peer, messageID, date := takeoutDialogOffset(page)
		if peer == nil || (req.OffsetID == messageID && req.OffsetDate == date && req.OffsetPeer.TypeID() == peer.TypeID() &&
			tutil.GetInputPeerID(req.OffsetPeer) == tutil.GetInputPeerID(peer)) {
			return nil, "", fmt.Errorf("could not advance Takeout dialog pagination")
		}
		req.OffsetPeer, req.OffsetID, req.OffsetDate = peer, messageID, date
	}
}

func takeoutDialogOffset(page tg.ModifiedMessagesDialogs) (tg.InputPeerClass, int, int) {
	// A forbidden channel may lack a top message. Walk backwards to the
	// last dialog that supplies both the top message and its offset peer.
	dialogs := page.GetDialogs()
	for i := len(dialogs) - 1; i >= 0; i-- {
		dialog, ok := dialogs[i].(*tg.Dialog)
		if !ok {
			continue
		}
		for _, raw := range page.GetMessages() {
			message, ok := raw.AsNotEmpty()
			if !ok || message.GetID() != dialog.TopMessage || !samePeer(message.GetPeerID(), dialog.Peer) {
				continue
			}
			if peer := takeoutOffsetPeer(dialog.Peer, page); peer != nil {
				return peer, dialog.TopMessage, message.GetDate()
			}
		}
	}
	return nil, 0, 0
}

func samePeer(a, b tg.PeerClass) bool {
	return a != nil && b != nil && a.TypeID() == b.TypeID() && tutil.GetPeerID(a) == tutil.GetPeerID(b)
}

func takeoutOffsetPeer(peer tg.PeerClass, page tg.ModifiedMessagesDialogs) tg.InputPeerClass {
	switch p := peer.(type) {
	case *tg.PeerChat:
		return &tg.InputPeerChat{ChatID: p.ChatID}
	case *tg.PeerUser:
		for _, raw := range page.GetUsers() {
			if user, ok := raw.(*tg.User); ok && user.ID == p.UserID {
				return &tg.InputPeerUser{UserID: user.ID, AccessHash: user.AccessHash}
			}
		}
	case *tg.PeerChannel:
		for _, raw := range page.GetChats() {
			switch channel := raw.(type) {
			case *tg.Channel:
				if channel.ID == p.ChannelID {
					return &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
				}
			case *tg.ChannelForbidden:
				if channel.ID == p.ChannelID {
					return &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
				}
			}
		}
	}
	return nil
}

var errTakeoutMessageUnavailable = errors.New("message unavailable in Takeout")

func (c *takeoutChannel) message(ctx context.Context, ids []int) (*tg.Message, error) {
	id := ids[0]
	if !c.useHistory {
		if message, found := c.batch[id]; found {
			if message != nil {
				return message, nil
			}
		} else {
			reply, err := c.getMessages(ctx, ids)
			if err != nil && !tgerr.Is(err, "CHANNEL_PRIVATE", "CHANNEL_INVALID", "PEER_ID_INVALID", "MSG_ID_INVALID") {
				return nil, err
			}
			if err == nil {
				c.batch = make(map[int]*tg.Message, len(ids))
				for _, id := range ids {
					c.batch[id] = findExportedMessage(reply, c.peer.ChannelID, id)
				}
				if message := c.batch[id]; message != nil {
					return message, nil
				}
			} else if !tgerr.Is(err, "MSG_ID_INVALID") {
				c.useHistory = true
			}
		}
	}
	api, err := c.export.rangedAPI(ctx)
	if err != nil {
		return nil, err
	}
	offset := id + 1
	if id == math.MaxInt32 {
		offset = 0
	}
	if !c.onlyMine {
		reply, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
			Peer: c.peer, OffsetID: offset, Limit: 1,
		})
		if err == nil {
			return exportMessage(reply, c.peer.ChannelID, id)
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
	return exportMessage(reply, c.peer.ChannelID, id)
}

func (c *takeoutChannel) getMessages(ctx context.Context, ids []int) (tg.MessagesMessagesClass, error) {
	input := make([]tg.InputMessageClass, 0, len(ids))
	for _, id := range ids {
		input = append(input, &tg.InputMessageID{ID: id})
	}
	reply, err := c.export.api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
		Channel: inputChannel(c.peer), ID: input,
	})
	if err != nil {
		return nil, fmt.Errorf("invoke channels.getMessages in Takeout: %w", err)
	}
	return reply, nil
}

func exportMessage(reply tg.MessagesMessagesClass, channelID int64, id int) (*tg.Message, error) {
	if message := findExportedMessage(reply, channelID, id); message != nil {
		return message, nil
	}
	return nil, errTakeoutMessageUnavailable
}

func findExportedMessage(reply tg.MessagesMessagesClass, channelID int64, id int) *tg.Message {
	modified, ok := reply.AsModified()
	if !ok {
		return nil
	}
	for _, raw := range modified.GetMessages() {
		if message, ok := raw.(*tg.Message); ok && message.ID == id {
			if peer, ok := message.PeerID.(*tg.PeerChannel); ok && peer.ChannelID == channelID {
				return message
			}
		}
	}
	return nil
}
