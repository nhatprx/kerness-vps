package project

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Turns gives out a few places to many people. Nobody has more than one of them at a time, and of those who wait, the one
// goes next whose last turn is the longest ago. So a person with many projects cannot keep the others waiting.
type Turns struct {
	mu      sync.Mutex
	free    int
	waiting []*turn
	busy    map[string]bool
	last    map[string]time.Time // the end of the last one
}

type turn struct {
	person string
	begins chan struct{}
}

func NewTurns(places int) *Turns {
	return &Turns{free: places, busy: map[string]bool{}, last: map[string]time.Time{}}
}

// Take waits for a place. It calls waits first if there is none, which may be nil.
func (t *Turns) Take(ctx context.Context, person string, waits func()) (done func(), err error) {
	mine := &turn{person, make(chan struct{})}
	t.mu.Lock()
	t.waiting = append(t.waiting, mine)
	t.next()
	t.mu.Unlock()
	done = func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.free++
		delete(t.busy, person)
		t.last[person] = time.Now()
		t.next()
	}
	select {
	case <-mine.begins:
		return done, nil
	default:
	}
	if waits != nil {
		waits()
	}
	select {
	case <-mine.begins:
		return done, nil
	case <-ctx.Done():
	}
	t.mu.Lock()
	i := slices.Index(t.waiting, mine)
	if i >= 0 {
		t.waiting = slices.Delete(t.waiting, i, i+1)
	}
	t.mu.Unlock()
	if i < 0 { // it got one at the same moment
		done()
	}
	return nil, context.Cause(ctx)
}

// next needs the lock.
func (t *Turns) next() {
	for t.free > 0 {
		first := -1
		for i, one := range t.waiting { // whoever came first has the lowest number
			if !t.busy[one.person] && (first < 0 || t.last[one.person].Before(t.last[t.waiting[first].person])) {
				first = i
			}
		}
		if first < 0 {
			return
		}
		one := t.waiting[first]
		t.waiting = slices.Delete(t.waiting, first, first+1)
		t.free--
		t.busy[one.person] = true
		close(one.begins)
	}
}
