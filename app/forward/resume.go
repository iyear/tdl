package forward

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/AlecAivazis/survey/v2"
	"github.com/fatih/color"
	"github.com/go-faster/errors"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"

	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/storage/keygen"
	"github.com/iyear/tdl/core/util/tutil"
	"github.com/iyear/tdl/pkg/tmessage"
)

// A recorded message was sent. Its value is false if its album is still incomplete.
type sentMessages map[string]map[int]bool

func peerKey(peer tg.InputPeerClass) string {
	return fmt.Sprintf("%x/%d", peer.TypeID(), tutil.GetInputPeerID(peer))
}

func (s sentMessages) wasSent(from peers.Peer, id int) bool {
	_, ok := s[peerKey(from.InputPeer())][id]
	return ok
}

func (s sentMessages) record(from peers.Peer, ids []int, complete bool) {
	key := peerKey(from.InputPeer())
	messages := s[key]
	if messages == nil {
		messages = make(map[int]bool)
		s[key] = messages
	}
	for _, id := range ids {
		messages[id] = messages[id] || complete
	}
}

func (s sentMessages) countCompleted(dialogs []*tmessage.Dialog) int {
	count := 0
	for _, dialog := range dialogs {
		messages := s[peerKey(dialog.Peer)]
		for _, id := range dialog.Messages {
			if messages[id] {
				count++
			}
		}
	}
	return count
}

func forwardResumeKey(opts iterOptions, target tg.InputPeerClass) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %d %t %t\n", opts.to.Source().String(), opts.mode, opts.silent, opts.grouped)
	if target != nil {
		fmt.Fprintln(h, peerKey(target))
	}
	if opts.edit != nil {
		fmt.Fprintf(h, "%q\n", opts.edit.Source().String())
	}
	for _, dialog := range opts.dialogs {
		fmt.Fprintln(h, peerKey(dialog.Peer), dialog.Messages)
	}
	return keygen.New("forward-resume", fmt.Sprintf("%x", h.Sum(nil)))
}

func loadProgress(ctx context.Context, kvd storage.Storage, key string, opts Options) (sentMessages, error) {
	finished := make(sentMessages)
	if opts.Restart {
		return finished, clearProgress(ctx, kvd, key)
	}

	data, err := kvd.Get(ctx, key)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return nil, errors.Wrap(err, "load forward progress")
	}
	if len(data) == 0 {
		return finished, nil
	}
	if err = json.Unmarshal(data, &finished); err != nil {
		return nil, errors.Wrap(err, "decode forward progress")
	}
	if len(finished) == 0 {
		return make(sentMessages), nil
	}

	const message = "Found unfinished forwarding run, continue?"
	if opts.Continue {
		color.Yellow("Continuing unfinished forwarding run")
		return finished, nil
	}
	var confirm bool
	if err = survey.AskOne(&survey.Confirm{Message: color.YellowString(message)}, &confirm); err != nil {
		return nil, err
	}
	if !confirm {
		return make(sentMessages), clearProgress(ctx, kvd, key)
	}
	return finished, nil
}

func saveProgress(ctx context.Context, kvd storage.Storage, key string, finished sentMessages, dialogs []*tmessage.Dialog) error {
	if len(finished) == 0 {
		return nil
	}
	if finished.countCompleted(dialogs) == totalMessages(dialogs) {
		return clearProgress(ctx, kvd, key)
	}
	data, err := json.Marshal(finished)
	if err != nil {
		return errors.Wrap(err, "encode forward progress")
	}
	if err = kvd.Set(ctx, key, data); err != nil {
		return errors.Wrap(err, "save forward progress")
	}
	return nil
}

func clearProgress(ctx context.Context, kvd storage.Storage, key string) error {
	err := kvd.Delete(ctx, key)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return errors.Wrap(err, "clear forward progress")
	}
	return nil
}
