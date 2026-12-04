package scheduler

import "context"

type Pool struct{ slots chan struct{} }

func New(n int) *Pool {
	if n < 1 {
		n = 1
	}
	return &Pool{make(chan struct{}, n)}
}
func (p *Pool) Acquire(ctx context.Context) (func(), error) {
	select {
	case p.slots <- struct{}{}:
		return func() { <-p.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
