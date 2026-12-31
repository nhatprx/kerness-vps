package domains

import (
	"context"
	"slices"
	"sync"
	"time"
)

// A name is not done when Cloudflare has taken it: its DNS servers, its certificate and cloudflared follow a little later.
// Whoever opens it before that makes it worse, because their DNS server remembers for up to half an hour that there is no
// such name. So the VPS looks itself, without such a server in between (see internet.go), and the page shows no link until
// it has got an answer.

// fresh is a name that was made here and has not answered yet. It is saved, so that a restart does not make it look done.
type fresh struct {
	Since int64  `json:"since"` // in milliseconds
	Zone  string `json:"zone"`  // the domain at Cloudflare that it belongs to
}

// Progress is what the page says about such a name.
type Progress struct {
	State string `json:"state"`
	// Problem says for Late what is missing.
	Problem string `json:"problem,omitempty"`
}

const (
	Creating = "creating"
	Late     = "late" // it still does not work, and the VPS goes on looking
	// The next two may be opened. With Silent, the name works, but the app behind it does not answer. With Unchecked, the
	// VPS cannot find out, for example because the network at home lets nobody ask other DNS servers.
	Silent    = "silent"
	Unchecked = "unchecked"
)

const (
	followEvery = 2 * time.Second
	// Most names work within seconds. After this, the page says that something may be wrong.
	usualTime = 3 * time.Minute
	// An app may still be built when its port is published, but it may also stay away for good.
	silentFor = time.Hour
	// An empty 404 is what cloudflared says before it knows the name. An app can say that too, so it counts after a while.
	emptyFor    = time.Minute
	atOnce      = 4 // names that are asked for at the same time
	askedWithin = 15 * time.Second
)

// answer is what came back when the VPS asked for a name as a visitor does.
type answer int

const (
	unknown answer = iota // the VPS could not ask
	notYet
	empty // a 404 with nothing in it
	silent
	works
)

type sight struct {
	since   int64 // of the name, because it may have been removed and made again
	next    time.Time
	answer  answer
	problem string
}

// follow does nothing for a door: it has its own state, and would take this for a visitor who is not allowed.
func (s *settings) follow(d Domain, zone string) {
	if d.Door != "" {
		return
	}
	if s.Fresh == nil {
		s.Fresh = map[string]fresh{}
	}
	s.Fresh[d.Name] = fresh{time.Now().UnixMilli(), zone}
}

func (f fresh) age(now time.Time) time.Duration { return now.Sub(time.UnixMilli(f.Since)) }

func lookAgain(age time.Duration) time.Duration {
	switch {
	case age < usualTime:
		return followEvery
	case age < time.Hour:
		return 30 * time.Second
	}
	return 5 * time.Minute
}

// progress needs mu.
func (m *Manager) progress(now time.Time) map[string]Progress {
	return progressOf(m.settings.Fresh, m.seen, now)
}

func progressOf(names map[string]fresh, sights map[string]sight, now time.Time) map[string]Progress {
	list := map[string]Progress{}
	for name, f := range names {
		seen, isSeen := sights[name]
		isSeen = isSeen && seen.since == f.Since
		switch {
		case isSeen && seen.answer == works:
		case isSeen && seen.answer == silent:
			list[name] = Progress{State: Silent}
		case !isSeen || f.age(now) < usualTime:
			list[name] = Progress{State: Creating}
		case seen.answer == unknown:
			list[name] = Progress{State: Unchecked}
		default:
			list[name] = Progress{Late, seen.problem}
		}
	}
	return list
}

func (m *Manager) followFresh(ctx context.Context) {
	tick := time.NewTicker(followEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			m.checkFresh(ctx, time.Now())
		}
	}
}

// checkFresh only asks for names that were made here, so nobody can have the VPS call an address of their choice.
func (m *Manager) checkFresh(ctx context.Context, now time.Time) {
	m.mu.Lock()
	due := dueOf(m.settings.Fresh, m.seen, now)
	m.mu.Unlock()
	lookAtAll(ctx, m.ask, due, now, func(name string, seen sight) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.seen[name] = seen
	})
	m.forgetFresh()
}

func dueOf(names map[string]fresh, sights map[string]sight, now time.Time) map[string]fresh {
	due := map[string]fresh{}
	for name, f := range names {
		if seen, ok := sights[name]; !ok || seen.since != f.Since || seen.answer != works && !now.Before(seen.next) {
			due[name] = f
		}
	}
	return due
}

type asker func(ctx context.Context, zone, name string) (found answer, problem string)

// lookAtAll tells what it has seen from several goroutines.
func lookAtAll(ctx context.Context, ask asker, due map[string]fresh, now time.Time, tell func(name string, seen sight)) {
	var all sync.WaitGroup
	turns := make(chan struct{}, atOnce)
	for name, f := range due {
		all.Go(func() {
			turns <- struct{}{}
			defer func() { <-turns }()
			asked, cancel := context.WithTimeout(ctx, askedWithin)
			defer cancel()
			found, problem := ask(asked, f.Zone, name)
			if ctx.Err() != nil {
				return
			}
			age := f.age(now)
			switch {
			case found == empty && age < emptyFor:
				found = notYet
			case found == empty, found == silent && age >= silentFor:
				found = works
			}
			tell(name, sight{f.Since, now.Add(lookAgain(age)), found, problem})
		})
	}
	all.Wait()
}

// forgetFresh saves which names work. When something else is being changed, it is done the next time.
func (m *Manager) forgetFresh() {
	m.mu.Lock()
	var done []string
	for name, seen := range m.seen {
		f, isFresh := m.settings.Fresh[name]
		if !isFresh {
			delete(m.seen, name)
		} else if seen.answer == works && seen.since == f.Since {
			done = append(done, name)
		}
	}
	m.mu.Unlock()
	if len(done) == 0 || !m.busy.TryLock() {
		return
	}
	defer m.busy.Unlock()
	s := m.current()
	for name := range s.Fresh {
		if slices.Contains(done, name) {
			delete(s.Fresh, name)
		}
	}
	_ = m.save(s) // it is tried again, and the page shows the right thing meanwhile
}
