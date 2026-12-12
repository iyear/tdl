package tmessage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/util/tutil"
)

// FileDialog is the message list from a single-chat JSON export.
type FileDialog struct {
	ID       int64
	Type     string
	Name     string
	Messages []int
}

func FromFile(ctx context.Context, pool dcpool.Pool, kvd storage.Storage, files []string, onlyMedia bool) ParseSource {
	return func() ([]*Dialog, error) {
		dialogs := make([]*Dialog, 0, len(files))
		for _, file := range files {
			d, err := parseFile(ctx, pool.Default(ctx), kvd, file, onlyMedia)
			if err != nil {
				return nil, err
			}
			dialogs = append(dialogs, d)
		}

		return dialogs, nil
	}
}

func parseFile(ctx context.Context, client *tg.Client, kvd storage.Storage, file string, onlyMedia bool) (*Dialog, error) {
	export, err := ReadFile(ctx, file, onlyMedia)
	if err != nil {
		return nil, err
	}
	manager := peers.Options{Storage: storage.NewPeers(kvd)}.Build(client)
	peer, err := tutil.GetInputPeer(ctx, manager, fmt.Sprint(export.ID))
	if err != nil {
		return nil, err
	}
	return &Dialog{Peer: peer.InputPeer(), Messages: export.Messages}, nil
}

func ReadFile(ctx context.Context, path string, onlyMedia bool) (FileDialog, error) {
	file, err := os.Open(path)
	if err != nil {
		return FileDialog{}, err
	}
	defer file.Close()

	dialog, err := readFileDialog(ctx, json.NewDecoder(file), onlyMedia)
	if err != nil {
		return FileDialog{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return dialog, nil
}

func readFileDialog(ctx context.Context, decoder *json.Decoder, onlyMedia bool) (FileDialog, error) {
	var dialog FileDialog
	token, err := decoder.Token()
	if err != nil {
		return dialog, err
	}
	if token != json.Delim('{') {
		return dialog, fmt.Errorf("expected a single-chat export object")
	}

	var hasMessages bool
	for decoder.More() {
		if err := ctx.Err(); err != nil {
			return dialog, err
		}
		key, err := decoder.Token()
		if err != nil {
			return dialog, err
		}
		switch key {
		case "id":
			err = decoder.Decode(&dialog.ID)
		case "type":
			err = decoder.Decode(&dialog.Type)
		case "name":
			err = decoder.Decode(&dialog.Name)
		case "messages":
			hasMessages = true
			dialog.Messages, err = readFileMessages(ctx, decoder, onlyMedia)
		case "chats", "left_chats":
			return dialog, fmt.Errorf("expected a single-chat export; use Export chat history in Telegram Desktop")
		default:
			var unused json.RawMessage
			err = decoder.Decode(&unused)
		}
		if err != nil {
			return dialog, err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return dialog, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("unexpected data after the export object")
		}
		return dialog, err
	}
	if dialog.ID == 0 || !hasMessages {
		return dialog, fmt.Errorf("expected a channel or chat id and a messages list")
	}
	return dialog, nil
}

func readFileMessages(ctx context.Context, decoder *json.Decoder, onlyMedia bool) ([]int, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('[') {
		return nil, fmt.Errorf("expected an array of messages")
	}

	var ids []int
	for decoder.More() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var message struct {
			ID    json.Number `json:"id"`
			Type  string      `json:"type"`
			File  string      `json:"file"`
			Photo string      `json:"photo"`
		}
		if err := decoder.Decode(&message); err != nil {
			return nil, err
		}
		if message.Type != "message" || (onlyMedia && message.File == "" && message.Photo == "") {
			continue
		}
		id, err := message.ID.Int64()
		if err != nil || id > 1<<31-1 {
			return nil, fmt.Errorf("invalid message id %q", message.ID)
		}
		if id <= 0 {
			continue
		}
		ids = append(ids, int(id))
	}
	_, err = decoder.Token()
	return ids, err
}
