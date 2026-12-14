package dl

import (
	"context"
	"errors"
	"fmt"

	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/iyear/tdl/core/util/tutil"
)

func (e *takeoutExport) resolveChannel(ctx context.Context, store peers.Storage, known *tg.InputPeerChannel) (*takeoutDialog, error) {
	id := known.ChannelID
	// This is the channel key used by gotd's peers.Manager for this login namespace.
	key := peers.Key{Prefix: "channel_", ID: id}
	cached, found, err := store.Find(ctx, key)
	if err != nil {
		return nil, err
	}
	if known.AccessHash == 0 && found && cached.AccessHash != 0 {
		known = &tg.InputPeerChannel{ChannelID: id, AccessHash: cached.AccessHash}
	}
	var verifyErr error
	if known.AccessHash != 0 {
		channel, err := e.checkChannel(ctx, known)
		if err == nil {
			return channel, nil
		}
		if !tgerr.Is(err, "CHANNEL_INVALID", "CHANNEL_PRIVATE", "PEER_ID_INVALID") {
			return nil, err
		}
		verifyErr = err
	}
	peer, name, err := e.discoverChannel(ctx, id)
	if err != nil {
		return nil, errors.Join(verifyErr, err)
	}
	channel, err := e.checkChannel(ctx, peer)
	if tgerr.Is(err, "CHANNEL_PRIVATE") {
		// Account-wide Desktop exports use the authorized dialog entity
		// directly when looking up history or the user's own messages.
		channel = &takeoutDialog{export: e, peer: peer, name: name}
	} else if err != nil {
		return nil, err
	}
	if channel.name == "" {
		channel.name = name
	}
	if err := store.Save(ctx, key, peers.Value{AccessHash: channel.peer.AccessHash}); err != nil {
		return nil, err
	}
	return channel, nil
}

func (e *takeoutExport) checkChannel(ctx context.Context, peer *tg.InputPeerChannel) (*takeoutDialog, error) {
	reply, err := e.api.ChannelsGetChannels(ctx, []tg.InputChannelClass{inputChannel(peer)})
	if err != nil {
		return nil, fmt.Errorf("channels.getChannels: %w", err)
	}
	for _, entity := range reply.GetChats() {
		if p, name := broadcastPeer(entity, peer.ChannelID); p != nil {
			return &takeoutDialog{export: e, peer: p, name: name}, nil
		}
		// The input hash remains usable when the authoritative response has
		// no hash field (for example a minimal channel object).
		if ch, ok := entity.(*tg.Channel); ok && ch.ID == peer.ChannelID && ch.Broadcast {
			return &takeoutDialog{export: e, peer: peer, name: ch.Title}, nil
		}
	}
	return nil, fmt.Errorf("no broadcast channel %d in Telegram's response", peer.ChannelID)
}

func broadcastPeer(entity tg.ChatClass, id int64) (*tg.InputPeerChannel, string) {
	switch ch := entity.(type) {
	case *tg.Channel:
		if ch.ID == id && ch.Broadcast && !ch.Min && ch.AccessHash != 0 {
			return ch.AsInputPeer(), ch.Title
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
				return user.AsInputPeer()
			}
		}
	case *tg.PeerChannel:
		for _, raw := range page.GetChats() {
			switch channel := raw.(type) {
			case *tg.Channel:
				if channel.ID == p.ChannelID {
					return channel.AsInputPeer()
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
