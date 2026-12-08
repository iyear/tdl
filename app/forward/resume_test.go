package forward

import (
	"context"
	"testing"

	"github.com/expr-lang/expr"
	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/require"

	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/pkg/kv"
	"github.com/iyear/tdl/pkg/tmessage"
)

func TestForwardResumeProgress(t *testing.T) {
	ctx := context.Background()
	db, err := kv.New(kv.DriverBolt, map[string]any{"path": t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	kvd, err := db.Open("test")
	require.NoError(t, err)

	peer := &tg.InputPeerChannel{ChannelID: 7}
	dialogs := []*tmessage.Dialog{{Peer: peer, Messages: []int{1, 2}}}
	to, err := expr.Compile(`"target"`)
	require.NoError(t, err)
	opts := iterOptions{dialogs: dialogs, to: to}
	key := forwardResumeKey(opts, &tg.InputPeerChat{ChatID: 89})

	finished := sentMessages{peerKey(peer): {1: true}}
	require.NoError(t, finishProgress(ctx, kvd, key, finished, context.Canceled))

	otherKey := forwardResumeKey(opts, &tg.InputPeerChat{ChatID: 90})
	other, err := loadProgress(ctx, kvd, otherKey, Options{})
	require.NoError(t, err)
	require.Empty(t, other)

	resumed, err := loadProgress(ctx, kvd, key, Options{Continue: true})
	require.NoError(t, err)
	require.Equal(t, finished, resumed)

	// A run that returns nil clears progress even if an individual message failed.
	require.NoError(t, finishProgress(ctx, kvd, key, resumed, nil))
	_, err = kvd.Get(ctx, key)
	require.ErrorIs(t, err, storage.ErrNotFound)
	resumed, err = loadProgress(ctx, kvd, key, Options{})
	require.NoError(t, err)
	require.Empty(t, resumed)

	// Restart clears the old checkpoint before attempting any sends.
	require.NoError(t, finishProgress(ctx, kvd, key, finished, context.Canceled))
	restarted, err := loadProgress(ctx, kvd, key, Options{Restart: true})
	require.NoError(t, err)
	require.Empty(t, restarted)
	_, err = kvd.Get(ctx, key)
	require.ErrorIs(t, err, storage.ErrNotFound)
}

func TestIterSkipsCompletedMessagesBeforeFetching(t *testing.T) {
	peer := &tg.InputPeerChat{ChatID: 7}
	it := newIter(iterOptions{
		dialogs:  []*tmessage.Dialog{{Peer: peer, Messages: []int{1, 3}}},
		finished: sentMessages{peerKey(peer): {1: true, 3: true}},
	})
	// With no manager or pool, fetching either completed message would panic.
	require.False(t, it.Next(context.Background()))
	require.NoError(t, it.Err())
}
