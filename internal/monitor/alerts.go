package monitor

import (
	"sort"
	"strings"
	"sync"
	"time"
)

type alertState struct {
	since   time.Time
	fired   bool
	message string
}

type change int

const (
	unchanged change = iota
	fired
	recovered
)

// alerts turns raw conditions into announcements: once after a hold time, and once on recovery.
type alerts struct {
	mu     sync.Mutex
	states map[string]*alertState
}

func newAlerts() *alerts { return &alerts{states: map[string]*alertState{}} }

// check reports whether the condition just fired or recovered, with the message to announce.
func (a *alerts) check(key string, bad bool, hold time.Duration, message string, now time.Time) (change, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.states[key]
	if !bad {
		delete(a.states, key)
		if s != nil && s.fired {
			return recovered, "Đã ổn định: " + s.message
		}
		return unchanged, ""
	}
	if s == nil {
		s = &alertState{since: now}
		a.states[key] = s
	}
	if s.fired || now.Sub(s.since) < hold {
		return unchanged, ""
	}
	s.fired, s.message = true, message
	return fired, message
}

// retain drops keys under prefix that are no longer wanted, without announcing a recovery.
func (a *alerts) retain(prefix string, wanted map[string]bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for key := range a.states {
		if name, ok := strings.CutPrefix(key, prefix); ok && !wanted[name] {
			delete(a.states, key)
		}
	}
}

func (a *alerts) active() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	list := []string{}
	for _, s := range a.states {
		if s.fired {
			list = append(list, s.message)
		}
	}
	sort.Strings(list)
	return list
}
