package scheduler

import (
	"context"
	"sync"
)

// Resources allows concurrent readers while serializing all workspace mutations.
// A waiting writer blocks new readers so a stream of reads cannot starve writes.
type Resources struct {
	mu                      sync.Mutex
	changed                 chan struct{}
	readers, waitingWriters int
	writer                  bool
}

func NewResources() *Resources { return &Resources{changed: make(chan struct{})} }
func (r *Resources) signal()   { close(r.changed); r.changed = make(chan struct{}) }
func (r *Resources) Acquire(ctx context.Context, read bool) (func(), error) {
	r.mu.Lock()
	if !read {
		r.waitingWriters++
	}
	for {
		if ctx.Err() != nil {
			if !read {
				r.waitingWriters--
				r.signal()
			}
			r.mu.Unlock()
			return nil, ctx.Err()
		}
		available := !r.writer
		if read {
			available = available && r.waitingWriters == 0
		} else {
			available = available && r.readers == 0
		}
		if available {
			if read {
				r.readers++
			} else {
				r.waitingWriters--
				r.writer = true
			}
			r.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					r.mu.Lock()
					if read {
						r.readers--
					} else {
						r.writer = false
					}
					r.signal()
					r.mu.Unlock()
				})
			}, nil
		}
		changed := r.changed
		r.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		r.mu.Lock()
	}
}
