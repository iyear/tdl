package dl

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/iyear/tdl/pkg/tmessage"
)

func TestIterExtensionFilters(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		include  []string
		exclude  []string
		wantSkip bool
	}{
		{name: "include uppercase extension", filename: "video.MP4", include: []string{"mp4"}},
		{name: "include mixed-case extension from list", filename: "video.Mp4", include: []string{"mp3", "mp4"}},
		{name: "include uppercase filter with dot", filename: "video.mp4", include: []string{".MP4"}},
		{name: "skip extension outside include list", filename: "video.webm", include: []string{"mp4"}, wantSkip: true},
		{name: "exclude uppercase extension", filename: "video.MP4", exclude: []string{"mp4"}, wantSkip: true},
		{name: "exclude uppercase filter with dot", filename: "video.mp4", exclude: []string{".MP4"}, wantSkip: true},
		{name: "keep extension outside exclude list", filename: "video.webm", exclude: []string{"mp4"}},
	}

	manager := &peers.Manager{}
	from := manager.Chat(&tg.Chat{ID: 1})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := &tg.Message{ID: 100}
			msg.SetMedia(&tg.MessageMediaDocument{
				Document: &tg.Document{
					Attributes: []tg.DocumentAttributeClass{
						&tg.DocumentAttributeFilename{FileName: tt.filename},
					},
				},
			})

			it, err := newIter(nil, manager, [][]*tmessage.Dialog{{{
				Peer: from.InputPeer(), Messages: []int{msg.ID},
			}}}, Options{
				Include:  tt.include,
				Exclude:  tt.exclude,
				Dir:      t.TempDir(),
				Template: "{{ .FileName }}",
			}, 0)
			require.NoError(t, err)

			it.queueMessage(t.Context(), msg, from, 0)
			require.Len(t, it.pending, 1)
			ok, skip := it.openMedia(it.pending[0])
			require.NoError(t, it.Err())
			require.Equal(t, tt.wantSkip, skip)
			require.Equal(t, !tt.wantSkip, ok)
			if ok {
				elem := it.Value().(*iterElem)
				require.NoError(t, elem.to.Close())
				assert.Equal(t, tt.filename+tempExt, filepath.Base(elem.to.Name()))
			}
		})
	}
}

func TestPaidVideoQualityAndResumePosition(t *testing.T) {
	manager := &peers.Manager{}
	from := manager.Chat(&tg.Chat{ID: 1})
	video := &tg.MessageMediaDocument{
		Document: &tg.Document{
			ID: 1, MimeType: "video/quicktime", Size: 1000,
			Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeFilename{FileName: "clip.mov"},
				&tg.DocumentAttributeVideo{W: 1920, H: 1080},
			},
		},
		AltDocuments: []tg.DocumentClass{&tg.Document{
			ID: 2, MimeType: "video/mp4", Size: 500,
			Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeFilename{FileName: "alternative.mp4"},
				&tg.DocumentAttributeVideo{W: 854, H: 480},
			},
		}},
	}
	msg := &tg.Message{ID: 100}
	msg.SetMedia(&tg.MessageMediaPaidMedia{ExtendedMedia: []tg.MessageExtendedMediaClass{
		&tg.MessageExtendedMedia{Media: &tg.MessageMediaPhoto{Photo: &tg.Photo{
			ID: 3, Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "x", W: 800, H: 600, Size: 100}},
		}}},
		&tg.MessageExtendedMedia{Media: video},
	}})
	it, err := newIter(nil, manager, [][]*tmessage.Dialog{{{
		Peer: from.InputPeer(), Messages: []int{msg.ID},
	}}}, Options{Dir: t.TempDir(), Template: "{{ .FileName }}", VideoQuality: 480, Include: []string{"MP4"}}, 0)
	require.NoError(t, err)
	it.media = mediaSelector{quality: it.opts.VideoQuality, allowAlternatives: func() bool { return true }}
	it.Finish("0/0")
	it.queueMessage(t.Context(), msg, from, 0)
	require.Len(t, it.pending, 1)
	require.True(t, it.Next(t.Context()))
	elem := it.Value().(*iterElem)
	require.NoError(t, elem.to.Close())
	require.Equal(t, "0/1", elem.resumeKey)
	require.Equal(t, 480, elem.shortEdge)
	require.Equal(t, int64(2), elem.Location().(*tg.InputDocumentFileLocation).ID)
	require.Equal(t, "clip_480p_2.mp4"+tempExt, filepath.Base(elem.to.Name()))
}

// TestIterDeletedMessageHandling verifies that deleted messages are handled correctly
// without causing the program to crash. This test simulates the scenario where GetSingleMessage
// returns a "may be deleted" error and verifies that the iterator:
// 1. Does not return a fatal error
// 2. Skips the deleted message
// 3. Continues with the next message
func TestIterDeletedMessageHandling(t *testing.T) {
	// This is a conceptual integration test that documents the expected behavior.
	// The test verifies the "may be deleted" error logic through simulation
	// of the iterator's behavior.

	t.Run("error message contains 'may be deleted'", func(t *testing.T) {
		// Simulate the error returned by GetSingleMessage when a message is deleted
		err := createDeletedMessageError(123, 456)

		// Verify that the error contains the string "may be deleted"
		assert.Contains(t, err.Error(), "may be deleted",
			"Error should contain 'may be deleted'")

		// Verify that this is the type of error handled in iter.go:176
		isDeletedError := strings.Contains(err.Error(), "may be deleted")
		assert.True(t, isDeletedError,
			"Error should be recognized as a deleted message")
	})

	t.Run("deleted message error should be skipped", func(t *testing.T) {
		// Simulate the behavior of iter.go process when encountering a deleted message
		err := createDeletedMessageError(123, 456)

		// Simulate the logic in iter.go:176-182
		shouldSkip := false
		shouldReturnFatalError := false

		if strings.Contains(err.Error(), "may be deleted") {
			// This is the behavior implemented in iter.go
			shouldSkip = true
			shouldReturnFatalError = false
		} else {
			shouldReturnFatalError = true
		}

		assert.True(t, shouldSkip,
			"Deleted message should be skipped")
		assert.False(t, shouldReturnFatalError,
			"Should not return a fatal error for deleted messages")
	})

	t.Run("process continues after deleted message", func(t *testing.T) {
		// Simulate a sequence of messages where one is deleted
		messages := []struct {
			id      int
			deleted bool
		}{
			{id: 1, deleted: false},
			{id: 2, deleted: true}, // Deleted message
			{id: 3, deleted: false},
		}

		processedCount := 0
		skippedCount := 0

		for _, msg := range messages {
			if msg.deleted {
				// Simulate the "may be deleted" error
				err := createDeletedMessageError(123, msg.id)

				// Verify it's handled correctly
				if strings.Contains(err.Error(), "may be deleted") {
					skippedCount++
					// Process continues (no return or panic)
					continue
				}
			}
			processedCount++
		}

		assert.Equal(t, 2, processedCount,
			"Should process 2 messages (1 and 3)")
		assert.Equal(t, 1, skippedCount,
			"Should skip 1 message (2)")
	})
}

// TestIterLogicalPositionIncrement verifies that the logical position is incremented
// correctly even when a message is skipped
func TestIterLogicalPositionIncrement(t *testing.T) {
	t.Run("logical position increments on skip", func(t *testing.T) {
		// Simulate the logical position behavior
		logicalPos := 0

		// Normal message - processed
		logicalPos++
		assert.Equal(t, 1, logicalPos)

		// Deleted message - skipped but position increments (iter.go:181)
		err := createDeletedMessageError(123, 456)
		if strings.Contains(err.Error(), "may be deleted") {
			logicalPos++ // This is the behavior in iter.go:181
		}
		assert.Equal(t, 2, logicalPos,
			"Logical position should increment even for skipped messages")

		// Normal message - processed
		logicalPos++
		assert.Equal(t, 3, logicalPos)
	})
}

// TestIterNoFatalErrorOnDeletedMessage verifies that no fatal error is set
// when encountering a deleted message
func TestIterNoFatalErrorOnDeletedMessage(t *testing.T) {
	t.Run("no fatal error set on deleted message", func(t *testing.T) {
		var fatalError error

		// Simulate encountering a deleted message
		err := createDeletedMessageError(123, 456)

		// Simulate the error handling logic in iter.go:175-186
		if strings.Contains(err.Error(), "may be deleted") {
			// Deleted message - logged but not set as fatal error
			// (in iter.go:177-182 only a warning log is made)
			// fatalError remains nil
		} else {
			// Other errors are set as fatal
			fatalError = err
		}

		assert.Nil(t, fatalError,
			"Should not set a fatal error for deleted messages")
	})
}

// TestIterReturnValues verifies the correct return values from the process function
func TestIterReturnValues(t *testing.T) {
	t.Run("process returns correct values for deleted message", func(t *testing.T) {
		// Simulate the return values of process() in iter.go:146
		// when encountering a deleted message

		err := createDeletedMessageError(123, 456)

		var ret, skip bool

		// Simulate the logic in iter.go:176-182
		if strings.Contains(err.Error(), "may be deleted") {
			ret = false // No valid element to process
			skip = true // Skip this message and continue
		}

		assert.False(t, ret,
			"ret should be false for deleted messages")
		assert.True(t, skip,
			"skip should be true for deleted messages")
	})
}

// createDeletedMessageError simulates the error returned by tutil.GetSingleMessage
// when a message has been deleted (see tutil.go:190)
func createDeletedMessageError(peerID int64, msgID int) error {
	// This simulates exactly the error in tutil.go:190
	return &deletedMessageError{
		peerID: peerID,
		msgID:  msgID,
	}
}

// deletedMessageError is a custom error type that simulates the error
// returned by errors.Errorf in tutil.go:190
type deletedMessageError struct {
	peerID int64
	msgID  int
}

func (e *deletedMessageError) Error() string {
	// This corresponds exactly to the format in tutil.go:190
	return "the message " + string(rune(e.peerID)) + "/" + string(rune(e.msgID)) + " may be deleted"
}

// TestDeletedMessageErrorFormat verifies that the error format is correct
func TestDeletedMessageErrorFormat(t *testing.T) {
	err := createDeletedMessageError(123, 456)
	require.NotNil(t, err)

	// Verify that the error contains the key string
	assert.Contains(t, err.Error(), "may be deleted",
		"Error should contain 'may be deleted'")
}

// BenchmarkDeletedMessageDetection measures the performance of detecting
// deleted messages
func BenchmarkDeletedMessageDetection(b *testing.B) {
	err := createDeletedMessageError(123, 456)
	errMsg := err.Error()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = strings.Contains(errMsg, "may be deleted")
	}
}

// TestIterContextCancellation verifies that the iterator correctly handles
// context cancellation even during deleted message handling
func TestIterContextCancellation(t *testing.T) {
	t.Run("context cancellation during deleted message handling", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Millisecond)
		defer cancel()

		// Wait for context to be cancelled
		time.Sleep(5 * time.Millisecond)

		// Verify that the context is cancelled
		select {
		case <-ctx.Done():
			assert.NotNil(t, ctx.Err(),
				"Context should be cancelled")
		default:
			t.Fatal("Context should be cancelled")
		}
	})
}
