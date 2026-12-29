package recovery

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
)

func TestRecoveryStopsAtRequestDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		calls := 0
		invoke := New(context.Background(), backoff.NewConstantBackOff(time.Minute)).
			Handle(telegram.InvokeFunc(func(context.Context, bin.Encoder, bin.Decoder) error {
				calls++
				return io.EOF
			}))

		start := time.Now()
		err := invoke(ctx, nil, nil)
		if !errors.Is(err, context.DeadlineExceeded) || calls != 1 || time.Since(start) != 30*time.Second {
			t.Fatalf("error = %v, calls = %d, elapsed = %s", err, calls, time.Since(start))
		}
	})
}
