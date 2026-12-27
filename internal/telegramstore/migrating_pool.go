package telegramstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

var errMigratingPoolClosed = errors.New("Telegram connection pool closed")

type targetDCContextKey struct{}

// WithTargetDC attaches a known Telegram file DC hint to ctx so migratingPool
// can route upload.getFile directly to the target DC without an extra round
// trip and rate-limit charge on the home DC.
func WithTargetDC(ctx context.Context, dc int) context.Context {
	if dc <= 0 {
		return ctx
	}
	return context.WithValue(ctx, targetDCContextKey{}, dc)
}

func targetDC(ctx context.Context) (int, bool) {
	if ctx == nil {
		return 0, false
	}
	dc, ok := ctx.Value(targetDCContextKey{}).(int)
	return dc, ok && dc > 0
}

type dcPoolEntry struct {
	ready chan struct{}
	pool  telegram.CloseInvoker
	api   tg.Invoker
	err   error
}

// migratingPool mirrors gotd's invokeDirect/invokeSub handling for file and
// stats redirects without migrating the primary session. Unlike invokeSub's
// single-connection pool, target pools retain the configured connection count.
// When a target DC hint is present on ctx and already known to differ from the
// home DC (or already has an open target pool), requests route directly to that
// DC without hitting the home DC first.
type migratingPool struct {
	home   telegram.CloseInvoker
	api    tg.Invoker
	open   func(context.Context, int) (telegram.CloseInvoker, error)
	wrap   func(tg.Invoker) tg.Invoker
	mu     sync.Mutex
	homeDC int
	pools  map[int]*dcPoolEntry
	closed bool
}

func newMigratingPool(home telegram.CloseInvoker, open func(context.Context, int) (telegram.CloseInvoker, error), wrap func(tg.Invoker) tg.Invoker) *migratingPool {
	return &migratingPool{home: home, api: wrap(home), open: open, wrap: wrap, pools: make(map[int]*dcPoolEntry)}
}

func (p *migratingPool) setHomeDC(dc int) {
	if dc <= 0 {
		return
	}
	p.mu.Lock()
	if p.homeDC == 0 {
		p.homeDC = dc
	}
	p.mu.Unlock()
}

func (p *migratingPool) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	hintDC, hasHint := targetDC(ctx)
	p.mu.Lock()
	closed := p.closed
	homeDC := p.homeDC
	_, hasTargetPool := p.pools[hintDC]
	p.mu.Unlock()
	if closed {
		return errMigratingPoolClosed
	}

	// Route directly to the hinted DC when we already know it is not the home DC
	// or when an authorized target pool for that DC already exists.
	if hasHint && ((homeDC > 0 && hintDC != homeDC) || (homeDC == 0 && hasTargetPool)) {
		err := p.invokeSub(ctx, hintDC, input, output)
		if rpcErr, ok := tgerr.As(err); ok && rpcErr.IsOneOf("FILE_MIGRATE", "STATS_MIGRATE") && rpcErr.Argument > 0 && rpcErr.Argument != hintDC {
			return p.invokeSub(ctx, rpcErr.Argument, input, output)
		}
		return err
	}

	err := p.api.Invoke(ctx, input, output)
	if err == nil {
		if hasHint && homeDC == 0 {
			p.setHomeDC(hintDC)
		}
		return nil
	}
	rpcErr, ok := tgerr.As(err)
	if !ok || !rpcErr.IsOneOf("FILE_MIGRATE", "STATS_MIGRATE") || rpcErr.Argument <= 0 {
		return err
	}
	return p.invokeSub(ctx, rpcErr.Argument, input, output)
}

func isFatalPoolError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errMigratingPoolClosed) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, fragment := range []string{
		"engine was closed",
		"connection dead",
		"no workers running",
		"memory limit exit",
	} {
		if strings.Contains(msg, fragment) {
			return true
		}
	}
	return false
}

func (p *migratingPool) invokeSub(ctx context.Context, dc int, input bin.Encoder, output bin.Decoder) error {
	entry, openErr := p.target(ctx, dc)
	if openErr != nil {
		return fmt.Errorf("open Telegram target DC %d: %w", dc, openErr)
	}
	// Like gotd's invokeSub, invoke directly on the authorized target rather
	// than recursively redirecting or changing the primary session.
	err := entry.api.Invoke(ctx, input, output)
	if err != nil && isFatalPoolError(err) {
		p.evict(dc, entry)
	}
	return err
}

func (p *migratingPool) evict(dc int, entry *dcPoolEntry) {
	p.mu.Lock()
	var pool telegram.CloseInvoker
	if !p.closed && p.pools[dc] == entry {
		delete(p.pools, dc)
		pool = entry.pool
		entry.pool = nil
	}
	p.mu.Unlock()
	if pool != nil {
		_ = pool.Close()
	}
}

func (p *migratingPool) target(ctx context.Context, dc int) (*dcPoolEntry, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errMigratingPoolClosed
	}
	if entry, ok := p.pools[dc]; ok {
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-entry.ready:
			return entry, entry.err
		}
	}
	entry := &dcPoolEntry{ready: make(chan struct{})}
	p.pools[dc] = entry
	p.mu.Unlock()

	pool, err := p.open(ctx, dc)
	p.mu.Lock()
	if p.closed && err == nil {
		err = errors.Join(errMigratingPoolClosed, pool.Close())
	}
	if err != nil {
		// A cancelled request or failed authorization must not poison later reads.
		delete(p.pools, dc)
	} else {
		entry.pool, entry.api = pool, p.wrap(pool)
	}
	entry.err = err
	close(entry.ready)
	p.mu.Unlock()
	return entry, entry.err
}

func (p *migratingPool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	var pools []telegram.CloseInvoker
	for _, entry := range p.pools {
		if entry.pool != nil {
			pools = append(pools, entry.pool)
		}
	}
	p.mu.Unlock()
	err := p.home.Close()
	for _, pool := range pools {
		err = errors.Join(err, pool.Close())
	}
	return err
}
