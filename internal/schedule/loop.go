package schedule

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"
)

// Entry is one schedule of something.
type Entry struct {
	Key  string // tells it from all others, for as long as it is the same
	Cron string
	Zone string // such as Asia/Ho_Chi_Minh, or "" for UTC
}

var validZone = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`) // it becomes the name of a file

// Check says what is wrong with an entry.
func (e Entry) Check() error {
	_, _, err := e.parse()
	return err
}

func (e Entry) parse() (Spec, *time.Location, error) {
	spec, err := Parse(e.Cron)
	if err != nil {
		return spec, nil, err
	}
	if e.Zone == "" {
		return spec, time.UTC, nil
	}
	if e.Zone == "Local" || len(e.Zone) > 60 || !validZone.MatchString(e.Zone) {
		return spec, nil, errors.New("This time zone is not known")
	}
	zone, err := time.LoadLocation(e.Zone)
	if err != nil {
		return spec, nil, errors.New("This time zone is not known")
	}
	return spec, zone, nil
}

// Next is when an entry runs the next time, or zero when it is not valid.
func (e Entry) Next(after time.Time) time.Time {
	spec, zone, err := e.parse()
	if err != nil {
		return time.Time{}
	}
	return spec.Next(after.In(zone))
}

// lateBy is how late something may start. After a longer pause, such as one in which the VPS slept, nothing is made up for.
const lateBy = 2 * time.Minute

// Loop starts what is due. Nothing is made up for that was due while it did not run.
type Loop struct {
	Entries func() []Entry
	// Run is called on its own for each time, with a key of Entries.
	Run func(ctx context.Context, key string)
	// Skipped is for a time at which the last run of the same key has not ended yet.
	Skipped func(key string)

	mu      sync.Mutex
	running map[string]bool
}

type planned struct {
	entry Entry
	at    time.Time
}

// Start works until ctx ends, and then waits for what runs.
func (l *Loop) Start(ctx context.Context) {
	l.running = map[string]bool{}
	plan := map[string]planned{}
	var all sync.WaitGroup
	defer all.Wait()
	for {
		now := time.Now()
		l.plan(plan, now)
		select {
		case <-ctx.Done():
			return
		// Right after each full minute.
		case <-time.After(now.Truncate(time.Minute).Add(time.Minute + 50*time.Millisecond).Sub(now)):
		}
		l.plan(plan, now) // once more, for what has changed since
		for _, key := range l.due(plan, time.Now()) {
			if !l.begin(key) {
				l.Skipped(key)
				continue
			}
			all.Go(func() {
				defer l.end(key)
				l.Run(ctx, key)
			})
		}
	}
}

// plan looks for entries that are new or have changed, and forgets those that are gone.
func (l *Loop) plan(plan map[string]planned, now time.Time) {
	isThere := map[string]bool{}
	for _, e := range l.Entries() {
		isThere[e.Key] = true
		if old, ok := plan[e.Key]; !ok || old.entry != e {
			plan[e.Key] = planned{e, e.Next(now)}
		}
	}
	for key := range plan {
		if !isThere[key] {
			delete(plan, key)
		}
	}
}

// due returns what has to run now, and plans its next time.
func (l *Loop) due(plan map[string]planned, now time.Time) (keys []string) {
	for key, p := range plan {
		if p.at.IsZero() || now.Before(p.at) {
			// The clock of the VPS can have been set back. Then a time that is far away is planned again.
			if next := p.entry.Next(now); next.Before(p.at) {
				plan[key] = planned{p.entry, next}
			}
			continue
		}
		if now.Sub(p.at) < lateBy {
			keys = append(keys, key)
		}
		plan[key] = planned{p.entry, p.entry.Next(now)}
	}
	return keys
}

func (l *Loop) begin(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running[key] {
		return false
	}
	l.running[key] = true
	return true
}

func (l *Loop) end(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.running, key)
}
