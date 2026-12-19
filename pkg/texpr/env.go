package texpr

import (
	"github.com/gotd/td/tg"

	"github.com/iyear/tdl/core/tmedia"
	"github.com/iyear/tdl/core/util/tutil"
)

type EnvMessage struct {
	Mentioned     bool            `comment:"Whether we were mentioned in this message"`
	Silent        bool            `comment:"Whether this is a silent message (no notification triggered)"`
	FromScheduled bool            `comment:"Whether this is a scheduled message"`
	Pinned        bool            `comment:"Whether this message is pinned"`
	ID            int             `comment:"ID of the message"`
	FromID        int64           `comment:"ID of the sender of the message"`
	Date          int             `comment:"Date of the message"`
	Message       string          `comment:"The message"`
	Media         EnvMessageMedia `comment:"Media attachment (first downloadable file for paid media)"`
	PaidMedia     bool            `comment:"Whether the message contains downloadable paid media"`
	Views         int             `comment:"View count"`
	Forwards      int             `comment:"Forward count"`
}

type EnvMessageMedia struct {
	Name string `comment:"File name"`
	Size int64  `comment:"File size. Unit: Byte"`
	DC   int    `comment:"DC ID"`
}

func ConvertEnvMessage(msg *tg.Message) EnvMessage {
	m := EnvMessage{}
	if msg == nil {
		return m
	}

	m.Mentioned = msg.Mentioned
	m.Silent = msg.Silent
	m.FromScheduled = msg.FromScheduled
	m.Pinned = msg.Pinned
	m.ID = msg.ID
	m.FromID = tutil.GetPeerID(msg.FromID)
	m.Date = msg.Date
	m.Message = msg.Message

	attachment, _ := msg.GetMedia()
	media, _ := tmedia.ExtractMedia(attachment)
	if paid, ok := attachment.(*tg.MessageMediaPaidMedia); ok {
		for _, item := range tmedia.GetPaidMedia(paid) {
			media = item
			m.PaidMedia = true
			break
		}
	}
	if media != nil {
		m.Media = EnvMessageMedia{
			Name: media.Name,
			Size: media.Size,
			DC:   media.DC,
		}
	}

	m.Views = msg.Views
	m.Forwards = msg.Forwards

	return m
}
