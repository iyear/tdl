package takeout

import (
	"context"

	"github.com/gotd/td/tg"
)

const MaxFileSize = 4000 * 1024 * 1024

func Takeout(ctx context.Context, invoker tg.Invoker) (int64, error) {
	return Start(ctx, invoker, tg.AccountInitTakeoutSessionRequest{
		Contacts:          true,
		MessageUsers:      true,
		MessageChats:      true,
		MessageMegagroups: true,
		MessageChannels:   true,
		Files:             true,
		FileMaxSize:       MaxFileSize,
	})
}

func Start(ctx context.Context, invoker tg.Invoker, req tg.AccountInitTakeoutSessionRequest) (int64, error) {
	req.SetFlags()

	session, err := tg.NewClient(invoker).AccountInitTakeoutSession(ctx, &req)
	if err != nil {
		return 0, err
	}
	return session.ID, nil
}

// UnTakeout should be called with takeout wrapper invoker
func UnTakeout(ctx context.Context, invoker tg.Invoker) error {
	return Finish(ctx, invoker, true)
}

func Finish(ctx context.Context, invoker tg.Invoker, success bool) error {
	req := &tg.AccountFinishTakeoutSessionRequest{Success: success}
	req.SetFlags()

	_, err := tg.NewClient(invoker).AccountFinishTakeoutSession(ctx, req)
	return err
}
