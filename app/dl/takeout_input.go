package dl

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/middlewares/takeout"
	"github.com/iyear/tdl/core/util/tutil"
	"github.com/iyear/tdl/pkg/tmessage"
)

// Keep ordinary chats on the existing iterator. Only broadcast channels and
// the authenticated user's Saved Messages need export-specific lookups.
type takeoutInput struct {
	dialog    *tmessage.Dialog
	id        int64
	broadcast bool
}

func resolvedInput(peer peers.Peer, ids []int) takeoutInput {
	ch, ok := peer.(peers.Channel)
	return takeoutInput{dialog: &tmessage.Dialog{Peer: peer.InputPeer(), Messages: ids}, id: peer.ID(), broadcast: ok && ch.IsBroadcast()}
}

func channelInput(id int64, ids []int) takeoutInput {
	return takeoutInput{dialog: &tmessage.Dialog{Peer: &tg.InputPeerChannel{ChannelID: id}, Messages: ids}, id: id, broadcast: true}
}

func linkInput(ctx context.Context, manager *peers.Manager, raw string) (takeoutInput, error) {
	link, err := tutil.ParseMessageTarget(ctx, manager, raw)
	if err != nil {
		return takeoutInput{}, err
	}
	if link.ID <= 0 || link.ID > math.MaxInt32 {
		return takeoutInput{}, fmt.Errorf("invalid message ID %d", link.ID)
	}
	ids := []int{link.ID}
	if link.Private {
		id, err := strconv.ParseInt(link.Peer, 10, 64)
		if err != nil || id <= 0 {
			return takeoutInput{}, fmt.Errorf("invalid channel ID %q", link.Peer)
		}
		// A /c/ link can also point to a supergroup. Never resolve its
		// numeric ID as an unrelated user or basic group.
		ch, err := manager.ResolveChannelID(ctx, id)
		if err != nil {
			if _, rpc := tgerr.As(err); rpc && !tgerr.Is(err, "CHANNEL_INVALID", "CHANNEL_PRIVATE", "PEER_ID_INVALID") {
				return takeoutInput{}, err
			}
			return channelInput(id, ids), nil
		}
		return resolvedInput(ch, ids), nil
	}
	peer, err := tutil.GetInputPeer(ctx, manager, link.Peer)
	if err != nil {
		return takeoutInput{}, err
	}
	return resolvedInput(peer, ids), nil
}

func fileInput(ctx context.Context, manager *peers.Manager, f tmessage.FileDialog) (takeoutInput, error) {
	switch f.Type {
	case "saved_messages":
		self, err := manager.Self(ctx)
		if err != nil {
			return takeoutInput{}, fmt.Errorf("identify the account for Saved Messages: %w", err)
		}
		if self.ID() != f.ID {
			return takeoutInput{}, errors.New("the Saved Messages export belongs to a different Telegram account")
		}
		return resolvedInput(self, f.Messages), nil
	case "private_channel", "public_channel":
		return channelInput(f.ID, f.Messages), nil
	}
	peer, err := tutil.GetInputPeer(ctx, manager, fmt.Sprint(f.ID))
	if err != nil {
		// Older tdl exports contain only a numeric ID and a message list.
		if f.Type == "" {
			return channelInput(f.ID, f.Messages), nil
		}
		return takeoutInput{}, fmt.Errorf("resolve chat %d: %w", f.ID, err)
	}
	return resolvedInput(peer, f.Messages), nil
}

func takeoutInputs(ctx context.Context, manager *peers.Manager, opts Options) ([]takeoutInput, error) {
	var inputs []takeoutInput
	type key struct {
		kind uint32
		id   int64
	}
	// Merge identical targets before resolving them or opening a file twice.
	byPeer := make(map[key]*tmessage.Dialog)
	add := func(input takeoutInput) {
		k := key{input.dialog.Peer.TypeID(), input.id}
		if d := byPeer[k]; d != nil {
			d.Messages = append(d.Messages, input.dialog.Messages...)
			return
		}
		byPeer[k] = input.dialog
		inputs = append(inputs, input)
	}
	for _, raw := range opts.URLs {
		input, err := linkInput(ctx, manager, raw)
		if err != nil {
			return nil, err
		}
		add(input)
	}
	for _, path := range opts.Files {
		f, err := tmessage.ReadFile(ctx, path, true)
		if err != nil {
			return nil, err
		}
		if len(f.Messages) == 0 {
			continue
		}
		input, err := fileInput(ctx, manager, f)
		if err != nil {
			return nil, err
		}
		add(input)
	}
	return inputs, nil
}

func openTakeout(ctx context.Context, pool dcpool.Pool, api *tg.Client, store peers.Storage, opts Options) ([]*tmessage.Dialog, *takeoutExport, error) {
	inputs, err := takeoutInputs(ctx, peers.Options{Storage: store}.Build(api), opts)
	if err != nil {
		return nil, nil, err
	}
	dialogs := make([]*tmessage.Dialog, 0, len(inputs))
	req := tg.AccountInitTakeoutSessionRequest{Files: true, FileMaxSize: takeout.MaxFileSize}
	for _, in := range inputs {
		dialogs = append(dialogs, in.dialog)
		switch in.dialog.Peer.(type) {
		case *tg.InputPeerSelf, *tg.InputPeerUser:
			req.MessageUsers = true
		case *tg.InputPeerChannel:
			if in.broadcast {
				req.MessageChannels = true
			} else {
				req.MessageMegagroups = true
			}
		case *tg.InputPeerChat:
			req.MessageChats = true
		}
	}
	if len(inputs) == 0 {
		return dialogs, nil, nil
	}
	id, err := takeout.Start(ctx, api.Invoker(), req)
	if err != nil {
		if rpc, ok := tgerr.As(err); ok && rpc.Type == "TAKEOUT_INIT_DELAY" {
			return nil, nil, fmt.Errorf("must wait %s before starting Telegram Takeout: %w", time.Duration(rpc.Argument)*time.Second, err)
		}
		return nil, nil, fmt.Errorf("start Takeout: %w", err)
	}
	e := &takeoutExport{
		Pool: pool, sessionID: id,
		api:     tg.NewClient(takeout.Middleware(id).Handle(api.Invoker())),
		sources: make(map[*tmessage.Dialog]*takeoutDialog),
	}
	for _, in := range inputs {
		switch peer := in.dialog.Peer.(type) {
		case *tg.InputPeerSelf:
			e.sources[in.dialog] = &takeoutDialog{export: e, selfID: in.id, name: "Saved Messages"}
		case *tg.InputPeerChannel:
			if !in.broadcast {
				continue
			}
			channel, err := e.resolveChannel(ctx, store, peer)
			if err != nil {
				return nil, e, fmt.Errorf("resolve Takeout channel %d: %w", in.id, err)
			}
			in.dialog.Peer = channel.peer
			e.sources[in.dialog] = channel
		}
	}
	return dialogs, e, nil
}
