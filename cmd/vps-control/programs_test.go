package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"vps-control/internal/host"
	"vps-control/internal/release"
	"vps-control/internal/store"
	"vps-control/internal/update"
)

// fakeHost is the VPS and the computer that runs it.
type fakeHost struct {
	*hostPrograms
	now   *host.Programs
	vps   update.State
	fails error // when it is asked
	asked int
	told  []string
}

func newFakeHost(t *testing.T, st hostStore) *fakeHost {
	t.Helper()
	before := release.Version
	release.Version = "1.2.0"
	t.Cleanup(func() { release.Version = before })
	f := &fakeHost{
		now: &host.Programs{IsConnected: true, Version: "1.1.0", CanUpdate: true},
		vps: update.State{Current: "1.2.0", Run: &update.Status{Stage: update.Done, Version: "1.2.0"}},
	}
	h, err := newHostPrograms(nil, nil, st, func(message string, ok bool) {
		f.told = append(f.told, map[bool]string{true: "+", false: "-"}[ok]+message)
	})
	if err != nil {
		t.Fatal(err)
	}
	h.programs = func() *host.Programs { return f.now }
	h.state = func() (update.State, error) { return f.vps, nil }
	h.ask = func(context.Context) error { f.asked++; return f.fails }
	f.hostPrograms = h
	return f
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "dashboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// minutes lets the time go by, with a look every ten seconds.
func (f *fakeHost) minutes(t *testing.T, n int) {
	for range n * 6 {
		f.look(t.Context())
		time.Sleep(lookEvery)
	}
}

func TestTheHostIsAskedOncePerVersion(t *testing.T) {
	st := newStore(t)
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, st)
		done := f.vps
		for name, vps := range map[string]update.State{
			"never updated":   {Current: "1.2.0"},
			"checking":        {Current: "1.2.0", IsRunning: true, Run: &update.Status{Stage: update.Checking, Version: "1.2.0"}},
			"cut off":         {Current: "1.2.0", Run: &update.Status{Stage: update.Checking, Version: "1.2.0"}},
			"went back":       {Current: "1.2.0", Run: &update.Status{Stage: update.Undone, Version: "1.3.0"}},
			"refused":         {Current: "1.2.0", Run: &update.Status{Stage: update.Refused, Version: "1.3.0"}},
			"another version": {Current: "1.2.0", Run: &update.Status{Stage: update.Done, Version: "1.1.0"}},
		} {
			f.vps = vps
			if f.minutes(t, 3); f.asked != 0 {
				t.Errorf("%s: asked", name)
			}
		}
		f.vps = done
		for name, now := range map[string]*host.Programs{
			"no agent":    nil,
			"off":         {Version: "1.1.0", CanUpdate: true},
			"no updater":  {IsConnected: true, Version: "1.1.0"},
			"same":        {IsConnected: true, Version: "1.2.0", CanUpdate: true},
			"newer":       {IsConnected: true, Version: "1.3.0", CanUpdate: true},
			"development": {IsConnected: true, CanUpdate: true},
			"at it":       {IsConnected: true, Version: "1.1.0", CanUpdate: true, Run: &host.UpdateStatus{Stage: "installing", At: time.Now().UnixMilli()}},
		} {
			f.now = now
			if f.minutes(t, 3); f.asked != 0 {
				t.Errorf("%s: asked", name)
			}
		}
		if len(f.told) != 0 {
			t.Errorf("told %q", f.told)
		}

		f.now = &host.Programs{IsConnected: true, Version: "1.1.0", CanUpdate: true}
		if f.minutes(t, 10); f.asked != 1 || len(f.told) != 1 || !strings.HasPrefix(f.told[0], "+The VPS has version 1.2.0 now") {
			t.Errorf("asked %d times, told %q", f.asked, f.told)
		}
		f = newFakeHost(t, st) // the dashboard has started again
		if f.minutes(t, 10); f.asked != 0 {
			t.Error("asked again after a restart")
		}
		f.vps = update.State{Current: "1.3.0", Run: &update.Status{Stage: update.Done, Version: "1.3.0"}}
		if f.minutes(t, 10); f.asked != 1 {
			t.Errorf("the next version: asked %d times", f.asked)
		}
	})
}

func TestTheHostIsNotAskedTooOften(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, newStore(t))
		var at []time.Time
		f.ask = func(context.Context) error { at = append(at, time.Now()); return f.fails }
		f.fails = host.ErrOffline // it went to sleep just then
		f.minutes(t, 60)
		if len(at) < 30 || len(f.told) != 0 {
			t.Errorf("asked %d times, told %q", len(at), f.told)
		}
		f.fails, at = errors.New("Another change is in progress."), nil
		f.minutes(t, 60)
		if len(at) != mostAsks || len(f.told) != 1 || !strings.HasPrefix(f.told[0], "-") || !strings.Contains(f.told[0], "in progress. Try it") {
			t.Errorf("asked %d times, told %q", len(at), f.told)
		}
		for i := range at[1:] {
			if pause := at[i+1].Sub(at[i]); pause < time.Minute {
				t.Errorf("asked again after %v, which the agent refuses", pause)
			}
		}
	})
}

// The owner has just tried it, before the VPS had its new version. The host computer would refuse, and this version would
// never be asked for again.
func TestTheHostRestsAfterATry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, newStore(t))
		tried := time.Now()
		f.now.Run = &host.UpdateStatus{Stage: "refused", Version: "1.1.0", From: "1.1.0", Error: "Nothing newer", At: tried.UnixMilli()}
		var asked time.Duration
		f.ask = func(context.Context) error { f.asked++; asked = time.Since(tried); return nil }
		f.minutes(t, 30)
		if f.asked != 1 || asked < 10*time.Minute || asked > 15*time.Minute {
			t.Errorf("asked %d times, after %v", f.asked, asked)
		}
	})
}

// The owner was first, so there is nothing left to do by itself.
func TestTheOwnersRequestCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, newStore(t))
		f.fails = host.ErrNoUpdater
		if err := f.UpdatePrograms(t.Context()); !errors.Is(err, host.ErrNoUpdater) || f.news.Asked != "" {
			t.Errorf("%v, %+v", err, f.news)
		}
		f.fails = nil
		if err := f.UpdatePrograms(t.Context()); err != nil {
			t.Error(err)
		}
		if f.minutes(t, 5); f.asked != 2 || len(f.told) != 0 { // the server puts the click into the events
			t.Errorf("asked %d times, told %q", f.asked, f.told)
		}
	})
}

func TestResultsOfTheHostAreToldOnce(t *testing.T) {
	st := newStore(t)
	synctest.Test(t, func(t *testing.T) {
		f := newFakeHost(t, st)
		f.now.CanUpdate = false // only the results count here
		at := time.Now()
		f.now.Run = &host.UpdateStatus{Stage: "undone", Version: "1.0.5", At: at.AddDate(0, 0, -30).UnixMilli()}
		if f.minutes(t, 1); len(f.told) != 0 {
			t.Errorf("from before this VPS: %q", f.told)
		}
		var told []string
		for i, run := range []host.UpdateStatus{
			{Stage: "installing", Version: "1.2.0", From: "1.1.0"},
			{Stage: "done", Version: "1.2.0", From: "1.1.0"},
			{Stage: "undone", Version: "1.2.0", From: "1.1.0", Error: "The service did not start."},
			{Stage: "refused", Version: "1.1.0", From: "1.1.0", Error: "Nothing newer"},
			{Stage: "refused", From: "1.1.0", Error: "No network"},
		} {
			run.At = at.Add(time.Duration(i) * time.Second).UnixMilli()
			f.now.Run = &run
			f.minutes(t, 1)
			told, f = append(told, f.told...), newFakeHost(t, st) // each time with a restart in between
			f.now.CanUpdate, f.now.Run = false, &run
			f.minutes(t, 1)
			told = append(told, f.told...)
		}
		want := []string{
			"+Updated the programs on the host computer to version 1.2.0",
			"-The update of the programs on the host computer to version 1.2.0 did not work, so they went back to version 1.1.0: The service did not start",
			"+The programs on the host computer were not updated to version 1.1.0: Nothing newer",
			"-The programs on the host computer were not updated: No network",
		}
		if !slices.Equal(told, want) {
			t.Errorf("told %q", told)
		}
	})
}
