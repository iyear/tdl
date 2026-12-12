package dcpool

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"go.uber.org/multierr"
	"go.uber.org/zap"

	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/core/middlewares/takeout"
)

var testMode = false

// EnableTestMode enables test mode, which disables takeout and pooling and directly returns original client.
func EnableTestMode() {
	testMode = true
}

type Pool interface {
	Client(ctx context.Context, dc int) *tg.Client
	Takeout(ctx context.Context, dc int) *tg.Client
	StartTakeout(ctx context.Context, options tg.AccountInitTakeoutSessionRequest) (*TakeoutSession, error)
	Default(ctx context.Context) *tg.Client
	Close() error
}

type pool struct {
	api         *telegram.Client
	size        int64
	mu          *sync.Mutex
	middlewares []telegram.Middleware

	invokers map[int]tg.Invoker
	closes   map[int]func() error
	takeout  int64
}

func NewPool(c *telegram.Client, size int64, middlewares ...telegram.Middleware) Pool {
	return &pool{
		api:         c,
		size:        size,
		mu:          &sync.Mutex{},
		middlewares: middlewares,
		invokers:    make(map[int]tg.Invoker),
		closes:      make(map[int]func() error),
		takeout:     0,
	}
}

func (p *pool) current() int {
	return p.api.Config().ThisDC
}

func (p *pool) Client(ctx context.Context, dc int) *tg.Client {
	p.mu.Lock()
	defer p.mu.Unlock()

	invoker, err := p.invoker(ctx, dc)
	if err != nil {
		logctx.From(ctx).Error("create invoker", zap.Error(err))
		return p.api.API()
	}
	return tg.NewClient(invoker)
}

// invoker must be called while p.mu is held.
func (p *pool) invoker(ctx context.Context, dc int) (tg.Invoker, error) {
	// self-hosted Telegram server can't properly handle pooling connections,
	// so directly return original client
	if testMode {
		return p.api, nil
	}

	if i, ok := p.invokers[dc]; ok {
		return i, nil
	}

	// lazy init
	var (
		invoker telegram.CloseInvoker
		err     error
	)
	if dc == p.current() { // can't transfer dc to current dc
		invoker, err = p.api.Pool(p.size)
	} else {
		invoker, err = p.api.DC(ctx, dc, p.size)
	}

	if err != nil {
		return nil, err
	}

	p.closes[dc] = invoker.Close
	p.invokers[dc] = chainMiddlewares(invoker, p.middlewares...)

	return p.invokers[dc], nil
}

func (p *pool) Default(ctx context.Context) *tg.Client {
	return p.Client(ctx, p.current())
}

func (p *pool) Close() (err error) {
	if p.takeout != 0 {
		err = (&TakeoutSession{pool: p, id: p.takeout}).Finish(context.Background(), true)
	}

	for _, c := range p.closes {
		err = multierr.Append(err, c())
	}

	return err
}

func (p *pool) Takeout(ctx context.Context, dc int) *tg.Client {
	if testMode {
		return p.Client(ctx, dc)
	}
	p.mu.Lock()
	if p.takeout == 0 {
		id, err := takeout.Takeout(ctx, p.api, takeout.FileOptions())
		if err != nil {
			p.mu.Unlock()
			logctx.From(ctx).Warn("takeout error", zap.Error(err))
			return p.Client(ctx, dc)
		}
		p.takeout = id
	}
	session := &TakeoutSession{pool: p, id: p.takeout}
	p.mu.Unlock()
	client, err := session.Client(ctx, dc)
	if err != nil {
		logctx.From(ctx).Warn("takeout DC", zap.Error(err))
		return p.Client(ctx, dc)
	}
	return client
}

type TakeoutSession struct {
	pool *pool
	id   int64
}

func (p *pool) StartTakeout(ctx context.Context, options tg.AccountInitTakeoutSessionRequest) (*TakeoutSession, error) {
	id, err := takeout.Takeout(ctx, p.api, options)
	if err != nil {
		if rpc, ok := tgerr.As(err); ok && rpc.Type == "TAKEOUT_INIT_DELAY" {
			return nil, fmt.Errorf("Telegram requires waiting %s before starting Takeout: %w", time.Duration(rpc.Argument)*time.Second, err)
		}
		return nil, fmt.Errorf("start Takeout: %w", err)
	}
	return &TakeoutSession{pool: p, id: id}, nil
}

func (s *TakeoutSession) Main() *tg.Client {
	return tg.NewClient(chainMiddlewares(s.pool.api, takeout.Middleware(s.id)))
}

func (s *TakeoutSession) Client(ctx context.Context, dc int) (*tg.Client, error) {
	p := s.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	invoker, err := p.invoker(ctx, dc)
	if err != nil {
		return nil, fmt.Errorf("connect to Takeout media DC %d: %w", dc, err)
	}
	return tg.NewClient(chainMiddlewares(invoker, takeout.Middleware(s.id))), nil
}

func (s *TakeoutSession) Finish(ctx context.Context, success bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return takeout.UnTakeout(ctx, s.Main().Invoker(), success)
}
