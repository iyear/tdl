package tutil

import (
	"context"
	"fmt"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
)

func TestParseMessageLinkComment(t *testing.T) {
	channel := &tg.Channel{ID: 1697797156, Broadcast: true, Title: "Channel", Photo: &tg.ChatPhotoEmpty{}}
	channel.SetAccessHash(1)
	channel.SetUsername("opencfdchannel")
	group := &tg.Channel{ID: 1492447836, Megagroup: true, Title: "Comments", Photo: &tg.ChatPhotoEmpty{}}
	group.SetAccessHash(2)

	for _, tc := range []struct {
		name string
		link string
	}{
		{name: "public channel", link: "https://t.me/opencfdchannel/4434?comment=360409"},
		{name: "private channel", link: "https://t.me/c/1697797156/4434?comment=360409"},
		{name: "private channel album", link: "https://t.me/c/1697797156/4434?single&comment=360409"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := tg.NewClient(channelInvoker{channel: channel, group: group})

			peer, msg, err := ParseMessageLink(context.Background(), peers.Options{}.Build(api), tc.link)
			if err != nil {
				t.Fatal(err)
			}
			if peer.ID() != group.ID || msg != 360409 {
				t.Fatalf("got %d/%d; want %d/360409", peer.ID(), msg, group.ID)
			}
		})
	}
}

// channelInvoker serves a channel and its linked discussion group.
type channelInvoker struct {
	channel, group *tg.Channel
}

func (i channelInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	var result bin.Encoder
	switch req := input.(type) {
	case *tg.ContactsResolveUsernameRequest:
		if req.Username != i.channel.Username {
			return fmt.Errorf("unknown username %q", req.Username)
		}
		result = &tg.ContactsResolvedPeer{
			Peer:  &tg.PeerChannel{ChannelID: i.channel.ID},
			Chats: []tg.ChatClass{i.channel},
		}
	case *tg.ChannelsGetChannelsRequest:
		result = &tg.MessagesChats{Chats: []tg.ChatClass{i.channel, i.group}}
	case *tg.ChannelsGetFullChannelRequest:
		full := &tg.ChannelFull{ID: i.channel.ID, ChatPhoto: &tg.PhotoEmpty{}}
		full.SetLinkedChatID(i.group.ID)
		result = &tg.MessagesChatFull{FullChat: full, Chats: []tg.ChatClass{i.channel, i.group}}
	default:
		return fmt.Errorf("unexpected request %T", input)
	}

	var b bin.Buffer
	if err := result.Encode(&b); err != nil {
		return err
	}
	return output.Decode(&b)
}
