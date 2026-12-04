package lifecycle

import (
	"context"
	"sync"
)

type Group struct {
	Context context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	mu      sync.Mutex
	closed  bool
}

func New(ctx context.Context) *Group {
	ctx, cancel := context.WithCancel(ctx)
	return &Group{Context: ctx, cancel: cancel}
}
func (g *Group) Go(fn func(context.Context)) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.wg.Add(1)
	go func() { defer g.wg.Done(); fn(g.Context) }()
	return true
}
func (g *Group) Close() { g.mu.Lock(); g.closed = true; g.cancel(); g.mu.Unlock(); g.wg.Wait() }
