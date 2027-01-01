package stats

import (
	"fmt"
	"time"
)

// The states of an instance.
const (
	Good     = "good"
	Trouble  = "trouble"
	NoAnswer = "no answer"
	Stopped  = "stopped"
	Unknown  = "unknown" // right after the start of the dashboard, or while something is being done with it
)

// Health says how an instance is, and why, in words for people.
type Health struct {
	State   string   `json:"state"`
	Reasons []string `json:"reasons"`
}

const (
	nearlyFull = 90 // percent of a limit
	// Errors count when there are some, and when they are a good part of the last minutes.
	errorsWithin = 15 // minutes
	leastErrors  = 5
	manyErrors   = 5 // percent
	// One look can meet an app that restarts.
	missedLooks = 2
	killsWithin = hour
)

type signs struct {
	kind, state      string
	silent           []int // ports that did not answer several times in a row
	hasLive          bool  // a site has something to show, or a function something that answers
	requests, errors int64 // in the last minutes
	memory, disk     float64
	kills            int64
}

func judge(s signs) Health {
	h := Health{State: Good, Reasons: []string{}}
	because := func(state, format string, args ...any) {
		if h.State == Good || state == NoAnswer {
			h.State = state
		}
		h.Reasons = append(h.Reasons, fmt.Sprintf(format, args...))
	}
	switch s.state {
	case "running":
	case "stopped":
		return Health{Stopped, []string{"It is turned off"}}
	default:
		return Health{Unknown, []string{"Its state is not known yet"}}
	}
	if s.kind == "site" && !s.hasLive {
		return Health{Stopped, []string{"Nothing is published yet"}}
	}
	if s.kind == OfFunction && !s.hasLive {
		return Health{Stopped, []string{"It has no version that works yet"}}
	}
	if s.kind == "site" && len(s.silent) > 0 {
		because(NoAnswer, "The web server for static sites does not answer")
	} else {
		for _, port := range s.silent {
			because(NoAnswer, "Nothing answers at port %d", port)
		}
	}
	if share := percent(float64(s.errors), float64(s.requests)); s.errors >= leastErrors && share >= manyErrors {
		because(Trouble, "%.0f%% of the requests of the last %d minutes failed", share, errorsWithin)
	}
	if s.memory >= nearlyFull {
		because(Trouble, "It uses %.0f%% of its RAM", s.memory)
	}
	if s.disk >= nearlyFull {
		what := "Its disk"
		if s.kind == OfFunction {
			what = "The disk that all functions of the person share"
		}
		because(Trouble, "%s is %.0f%% full", what, s.disk)
	}
	if s.kills > 0 {
		because(Trouble, "Programs in it ended in the last hour because RAM ran out")
	}
	return h
}

func percent(part, all float64) float64 {
	if all <= 0 {
		return 0
	}
	return part / all * 100
}

func millis(minute int64) int64 { return minute * time.Minute.Milliseconds() }
