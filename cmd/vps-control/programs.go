package main

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"vps-control/internal/host"
	"vps-control/internal/release"
	"vps-control/internal/update"
)

const (
	lookEvery = 10 * time.Second // costs next to nothing: nobody is asked
	// askAgainAfter is a little more than the agent wants to have between two requests.
	askAgainAfter = 70 * time.Second
	// restsFor is a little more than the time in which package hostupdate refuses another try, whoever asked for the last one.
	restsFor = 11 * time.Minute
	mostAsks = 5
)

// hostStore remembers across restarts what was asked and told already.
type hostStore interface {
	HostPrograms(value any) error
	SetHostPrograms(value any) error
}

// hostNews is what hostStore keeps.
type hostNews struct {
	Asked string `json:"asked"` // the version of the VPS for which the host computer was asked to update
	Told  int64  `json:"told"`  // the time of the last result that is in the events
}

// hostPrograms keeps the programs on the computer that runs the VPS as new as the VPS. After an update of the VPS it asks
// that computer once to do the same. What it installs is up to that computer. A failure is told and not tried again by
// itself: the owner has a button for that.
type hostPrograms struct {
	*host.Hub
	programs func() *host.Programs
	ask      func(ctx context.Context) error
	state    func() (update.State, error)
	store    hostStore
	notice   func(message string, ok bool)

	mu    sync.Mutex // one request at a time, also with those of the owner
	news  hostNews
	last  time.Time // when it was last asked
	asks  int       // without success, for the version tried
	tried string
}

func newHostPrograms(hub *host.Hub, updates *update.Updater, store hostStore, notice func(message string, ok bool)) (*hostPrograms, error) {
	h := &hostPrograms{Hub: hub, programs: hub.Programs, ask: hub.UpdatePrograms, state: updates.State, store: store, notice: notice}
	return h, store.HostPrograms(&h.news)
}

// UpdatePrograms is for the owner. The same version is then not asked for once more.
func (h *hostPrograms) UpdatePrograms(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last = time.Now()
	err := h.ask(ctx)
	if err == nil {
		h.remember(func(n *hostNews) { n.Asked = release.Version })
	}
	return err
}

func (h *hostPrograms) Run(ctx context.Context) {
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	for {
		h.look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (h *hostPrograms) look(ctx context.Context) {
	now, state, err := h.programs(), update.State{}, error(nil)
	if now != nil {
		state, err = h.state()
	}
	// During an update of the VPS nothing is changed: the memory of it could go back.
	if now == nil || err != nil || state.IsRunning {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tell(*now)
	if !h.isDue(*now, state) {
		return
	}
	if h.tried != state.Current {
		h.tried, h.asks = state.Current, 0
	}
	h.last = time.Now()
	err = h.ask(ctx)
	switch {
	case err == nil:
		h.remember(func(n *hostNews) { n.Asked = state.Current })
		h.notice("The VPS has version "+state.Current+" now, so it asked the host computer to look for new programs too", true)
	case errors.Is(err, host.ErrOffline), ctx.Err() != nil: // it can be off for days, and that is no failure
	default:
		if h.asks++; h.asks < mostAsks {
			log.Printf("Could not ask the host computer to update its programs: %v", err)
			return
		}
		h.remember(func(n *hostNews) { n.Asked = state.Current })
		h.notice("The update of the programs on the host computer did not start: "+reason(err.Error())+". Try it under Settings", false)
	}
}

// isDue says whether to ask now. The VPS goes first, and only once it keeps its new version: the programs on the host
// computer do not go back together with it.
func (h *hostPrograms) isDue(now host.Programs, vps update.State) bool {
	isProved := vps.Run != nil && vps.Run.Stage == update.Done && vps.Run.Version == vps.Current
	return isProved && h.news.Asked != vps.Current && now.IsConnected && now.CanUpdate && release.IsNewer(vps.Current, now.Version) &&
		!isOnTheWay(now.Run) && !isResting(now.Run) && (h.last.IsZero() || time.Since(h.last) >= askAgainAfter)
}

// isOnTheWay is also true for an update that was cut off. The host computer ends or undoes that by itself.
func isOnTheWay(run *host.UpdateStatus) bool {
	return run != nil && !hasEnded(run) && time.Since(time.UnixMilli(run.At)) < time.Hour
}

// isResting is false when the clocks of the two computers have nothing to do with each other.
func isResting(run *host.UpdateStatus) bool {
	return run != nil && time.Since(time.UnixMilli(run.At)).Abs() < restsFor
}

func hasEnded(run *host.UpdateStatus) bool {
	stage := update.Stage(run.Stage)
	return stage == update.Done || stage == update.Refused || stage == update.Undone
}

// tell puts the result of each update into the events once, whoever asked for it.
func (h *hostPrograms) tell(now host.Programs) {
	run := now.Run
	if run == nil || !hasEnded(run) || run.At == h.news.Told {
		return
	}
	isOld := h.news.Told == 0 && time.Since(time.UnixMilli(run.At)) > 24*time.Hour
	h.remember(func(n *hostNews) { n.Told = run.At })
	if isOld { // from before this VPS
		return
	}
	to := ""
	if run.Version != "" {
		to = " to version " + run.Version
	}
	switch update.Stage(run.Stage) {
	case update.Done:
		h.notice("Updated the programs on the host computer"+to, true)
	case update.Undone:
		h.notice("The update of the programs on the host computer"+to+" did not work, so they went back to version "+run.From+": "+reason(run.Error), false)
	default:
		// Not an alert when there is nothing newer: the owner has only asked once more.
		isCurrent := run.Version != "" && now.Version != "" && !release.IsNewer(run.Version, now.Version)
		h.notice("The programs on the host computer were not updated"+to+": "+reason(run.Error), isCurrent)
	}
}

func reason(text string) string { return strings.TrimRight(text, ".") }

// remember counts for this run of the dashboard also when it cannot be saved.
func (h *hostPrograms) remember(change func(*hostNews)) {
	change(&h.news)
	if err := h.store.SetHostPrograms(h.news); err != nil {
		log.Printf("Could not save what is known about the programs on the host computer: %v", err)
	}
}
