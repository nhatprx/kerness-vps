package backups

import (
	"context"
	"errors"
	"sync"
)

var errInterrupted = errors.New("The copy was interrupted and starts again later")

// turn lets one job at a time work with the place outside. What the owner asks for does not wait for a copy that
// runs in the background, which can take days. It ends that copy, and the copy goes on later.
type turn struct {
	taken chan struct{}

	mu        *sync.Mutex
	interrupt context.CancelCauseFunc // of the background job that runs now
	waiting   int                     // for a turn, and more important than the background
}

func newTurn() turn { return turn{taken: make(chan struct{}, 1), mu: &sync.Mutex{}} }

// urgent ends the background job and runs work.
func (t *turn) urgent(ctx context.Context, work func() error) error {
	t.mu.Lock()
	t.waiting++
	if t.interrupt != nil {
		t.interrupt(errInterrupted)
	}
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.waiting--
		t.mu.Unlock()
	}()
	select {
	case t.taken <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-t.taken }()
	return work()
}

// background runs work when nothing else does, or returns errInterrupted.
func (t *turn) background(ctx context.Context, work func(ctx context.Context) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	t.mu.Lock()
	if t.waiting > 0 {
		t.mu.Unlock()
		return errInterrupted
	}
	select {
	case t.taken <- struct{}{}:
	default:
		t.mu.Unlock()
		return errInterrupted
	}
	t.interrupt = cancel
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.interrupt = nil
		t.mu.Unlock()
		<-t.taken
	}()
	return work(ctx)
}
