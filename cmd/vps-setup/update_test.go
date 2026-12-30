package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	vpshost "vps-control/internal/host"
	"vps-control/internal/hostkey"
	"vps-control/internal/hostupdate"
	"vps-control/internal/release"
)

// fakeUpdates is the updater of a computer. Each look at it is one step further in runs.
type fakeUpdates struct {
	status *hostupdate.Status
	runs   []hostupdate.Status
	isDeaf bool // it starts and writes nothing
	fails  error
	starts int
	isOn   bool

	isItself bool // the program has installed itself instead
}

func (c *computerOf) installed(context.Context) string { return c.version }

func (c *computerOf) startUpdater(context.Context) error {
	c.updates.starts++
	c.updates.isOn = !c.updates.isDeaf && c.updates.fails == nil
	return c.updates.fails
}

func (c *computerOf) updateStatus() (*hostupdate.Status, error) {
	u := &c.updates
	if u.isOn && len(u.runs) > 0 {
		next := u.runs[0]
		next.At = int64(100 - len(u.runs))
		u.status, u.runs = &next, u.runs[1:]
		if next.Stage == hostupdate.Done {
			c.version = next.Version
		}
	}
	return u.status, nil
}

// updating is a computer with a VPS, a dashboard and a release at GitHub.
type updating struct {
	*computerOf
	*app
	t      *testing.T
	owner  vpshost.Owner
	isAway atomic.Bool // the dashboard
	orders atomic.Int32
	shown  func() string
}

func newUpdating(t *testing.T, inVPS, here string) *updating {
	t.Helper()
	thisIs(t, here)
	every, order, begins, silent := lookAtUpdateEvery, updateOrderWithin, hostBeginsWithin, saysNothingFor
	lookAtUpdateEvery, updateOrderWithin, hostBeginsWithin = 20*time.Millisecond, 2*time.Second, 300*time.Millisecond
	t.Cleanup(func() {
		lookAtUpdateEvery, updateOrderWithin, hostBeginsWithin, saysNothingFor = every, order, begins, silent
	})
	u := &updating{t: t, computerOf: &computerOf{version: here, vpss: []vps{{Name: "vps", ID: "1", State: "running", IsMain: true}}}}
	top := t.TempDir()
	u.store = hostkey.Store{Folder: filepath.Join(top, "setup"), Agent: filepath.Join(top, "agent")}
	if err := errors.Join(os.Mkdir(u.store.Folder, 0o700), os.Mkdir(u.store.Agent, 0o700)); err != nil {
		t.Fatal(err)
	}
	public, err := u.store.Make()
	if err != nil {
		t.Fatal(err)
	}
	if inVPS != "" {
		u.owner = vpshost.Owner{PasswordHash: "x", HostKey: public, Challenge: "first", Version: inVPS}
		u.tell()
	}
	dashboard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if u.isAway.Load() {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	t.Cleanup(dashboard.Close)
	s, shown := talk(t)
	u.shown, u.app = shown, appOn(u.computerOf, s)
	u.dashboard = dashboard.URL
	u.latest = func(context.Context) (release.Release, error) {
		return release.Release{Version: v1_2, Notes: "Shorter restarts."}, nil
	}
	return u
}

const v1_0, v1_1, v1_2 = "1.0.0", "1.0.1", "1.0.2"

// tell is what the agent does with news of the VPS.
func (u *updating) tell() {
	raw, err := json.Marshal(u.owner)
	path := filepath.Join(u.store.Agent, vpshost.OwnerFile)
	if err = errors.Join(err, os.WriteFile(path+".test", raw, 0o600)); err == nil {
		for range 100 { // on Windows, somebody can be reading it
			if err = os.Rename(path+".test", path); err == nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	u.t.Error(err)
}

// obeys lets the VPS take one order, answer it, and go through these stages. The version changes with switching.
func (u *updating) obeys(refusal, reason string, stages ...string) {
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	u.t.Cleanup(func() { cancel(); <-stopped })
	go func() {
		defer close(stopped)
		file := filepath.Join(u.store.Agent, vpshost.OrderFile)
		for ctx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
			raw, err := os.ReadFile(file)
			var o vpshost.Order
			if err != nil || json.Unmarshal(raw, &o) != nil || os.Remove(file) != nil {
				continue
			}
			u.orders.Add(1)
			key, err := vpshost.ParseKey(u.owner.HostKey)
			if err != nil || o.Action != vpshost.OrderUpdate || o.Body != v1_2 || !o.IsSignedBy(ed25519.PublicKey(key)) {
				u.t.Errorf("order %+v", o)
			}
			u.owner.Challenge = "second"
			before := u.owner.Version
			u.tell() // the news of the challenge can be faster than that of the update
			answer, _ := json.Marshal(vpshost.OrderDone{ID: o.ID, Error: refusal})
			if err := os.WriteFile(filepath.Join(u.store.Agent, vpshost.AnswerFile), answer, 0o600); err != nil {
				u.t.Error(err)
			}
			for i, stage := range stages {
				time.Sleep(60 * time.Millisecond)
				switch stage {
				case "switching":
					u.isAway.Store(true)
					time.Sleep(200 * time.Millisecond)
				case "checking":
					u.owner.Version = v1_2 // it runs already, and can still go back
					u.isAway.Store(false)
				case "undone":
					u.owner.Version = before
					u.isAway.Store(false)
				}
				u.owner.Update = &vpshost.UpdateStatus{Stage: stage, Version: v1_2, From: before, At: int64(1000 + i)}
				if stage == "undone" || stage == "refused" {
					u.owner.Update.Error = reason
				}
				u.tell()
			}
			return
		}
	}()
}

func (u *updating) hostGoes(stages ...hostupdate.Status) { u.updates.runs = stages }

var (
	hostLoads    = hostupdate.Status{Stage: hostupdate.Downloading, Version: v1_2, From: v1_1}
	hostInstalls = hostupdate.Status{Stage: hostupdate.Installing, Version: v1_2, From: v1_1}
	hostIsDone   = hostupdate.Status{Stage: hostupdate.Done, Version: v1_2, From: v1_1}
	hostWentBack = hostupdate.Status{Stage: hostupdate.Undone, Version: v1_2, From: v1_1, Error: "VPS Agent does not run"}
	hostRefuses  = hostupdate.Status{Stage: hostupdate.Refused, Error: "The last try was only a moment ago"}
)

var allStages = []string{"starting", "downloading", "installing", "switching", "checking", "done"}

// says runs the command. want are parts of the window or of the error, with | between them, and not is what may not be there.
func (u *updating) says(wantCode int, want, not string, args ...string) {
	u.t.Helper()
	code, err := u.run(u.t.Context(), append([]string{"update"}, args...))
	text := u.shown()
	if err != nil {
		text += err.Error()
	}
	text = strings.Join(strings.Fields(strings.ReplaceAll(text, "│", "")), " ")
	if code != wantCode || (err != nil) != (wantCode != exitDone) {
		u.t.Errorf("%d, %v", code, err)
	}
	for part := range strings.SplitSeq(want, "|") {
		if !strings.Contains(text, part) {
			u.t.Errorf("%q is not in: %s", part, text)
		}
	}
	for part := range strings.SplitSeq(not, "|") {
		if part != "" && strings.Contains(text, part) {
			u.t.Errorf("%q is in: %s", part, text)
		}
	}
}

func TestUpdateToTheNewest(t *testing.T) {
	const nothingHere = "The programs on this computer were not changed"
	for _, tc := range []struct {
		name          string
		inVPS, here   string
		setUp         func(*updating)
		code          int
		want, not     string
		orders, hosts int // how often each was asked
	}{
		{"both", v1_1, v1_1, func(u *updating) { u.obeys("", "", allStages...); u.hostGoes(hostLoads, hostInstalls, hostIsDone) },
			exitDone, "SSH key detected|Version 1.0.2 runs|The dashboard, for about 1 second", "Projects|never", 1, 1},
		{"nobody sees the dashboard from here", v1_1, v1_1, func(u *updating) {
			u.dashboard = "http://127.0.0.1:1"
			u.obeys("", "", allStages...)
			u.hostGoes(hostIsDone)
		}, exitDone, "Version 1.0.2 runs", "Away", 1, 1},
		{"nothing new", v1_2, v1_2, nil, exitDone, "Everything is up to date|1.0.2", "SSH key", 0, 0},
		{"only here", v1_2, v1_1, func(u *updating) { u.hostGoes(hostLoads, hostIsDone) }, exitDone, "Version 1.0.2 runs|answered all the time", "Look again", 0, 1},
		{"only the VPS", v1_1, v1_2, func(u *updating) { u.obeys("", "", allStages...) }, exitDone, "Version 1.0.2 runs", "This computer", 1, 0},
		{"the VPS is off", v1_1, v1_1, func(u *updating) { u.vpss[0].State = "off"; u.hostGoes(hostIsDone) },
			exitDone, "This computer has version 1.0.2 now|It is off, with version 1.0.1. For its update, type: vps start, then vps update", "Look again", 0, 1},
		{"the VPS is off, and nothing is new here", v1_1, v1_2, func(u *updating) { u.vpss[0].State = "off" },
			exitDone, "The programs on this computer are up to date|It is off, with version 1.0.1", "Everything", 0, 0},
		{"it is off, and was never seen", "", v1_1, func(u *updating) { u.vpss[0].State = "off"; u.hostGoes(hostIsDone) },
			exitDone, "This computer has version 1.0.2 now|It is off, so it was not updated", "", 0, 1},
		{"still version 1.0.0 in it", "", v1_1, nil, exitFailed, "Update the VPS with the button in its dashboard", "", 0, 0},
		{"the VPS goes back", v1_1, v1_1, func(u *updating) {
			u.obeys("", "the UDP port 51820 is closed", "starting", "downloading", "installing", "switching", "checking", "undone")
		}, exitFailed, "the UDP port 51820 is closed. It went back to version 1.0.1. " + nothingHere, "runs", 1, 0},
		{"the VPS did not begin", v1_1, v1_1, func(u *updating) { u.obeys("", "The disk is full", "starting", "refused") },
			exitFailed, "nothing was changed: The disk is full", "runs", 1, 0},
		{"the VPS says no", v1_1, v1_1, func(u *updating) { u.obeys("There is no such version", "") }, exitFailed, "There is no such version", "", 1, 0},
		{"somebody has pressed the button", v1_1, v1_1, func(u *updating) {
			u.owner.Update = &vpshost.UpdateStatus{Stage: "downloading", Version: v1_2, From: v1_1, At: 5}
			u.tell()
			u.obeys("The update of the VPS is not finished yet", "", "installing", "switching", "checking", "done")
			u.hostGoes(hostIsDone)
		}, exitDone, "Version 1.0.2 runs", "", 1, 1},
		{"an older one that failed says nothing", v1_1, v1_1, func(u *updating) {
			u.owner.Update = &vpshost.UpdateStatus{Stage: "undone", Version: v1_2, From: v1_1, Error: "from yesterday", At: 5}
			u.tell()
			u.obeys("", "", allStages...)
			u.hostGoes(hostIsDone)
		}, exitDone, "Version 1.0.2 runs", "yesterday", 1, 1},
		{"no agent", v1_1, v1_1, nil, exitFailed, "The VPS could not be reached", "", 0, 0},
		{"the VPS is never heard of again", v1_1, v1_1, func(u *updating) { saysNothingFor = 400 * time.Millisecond; u.obeys("", "", "starting", "downloading") },
			exitFailed, "hears nothing of the VPS any more|" + nothingHere, "runs", 1, 0},
		{"this computer goes back", v1_1, v1_1, func(u *updating) { u.obeys("", "", allStages...); u.hostGoes(hostLoads, hostInstalls, hostWentBack) },
			exitFailed, "The VPS has version 1.0.2 now|VPS Agent does not run. They went back to version 1.0.1", "runs", 1, 1},
		{"this computer refuses", v1_2, v1_1, func(u *updating) { u.hostGoes(hostRefuses) }, exitFailed, "were not updated: The last try was only a moment ago", "The VPS has", 0, 1},
		{"the VPS was faster to ask", v1_2, v1_1, func(u *updating) {
			u.updates.status, u.updates.isOn = &hostupdate.Status{Stage: hostupdate.Done, Version: v1_1, At: 1}, true
			u.hostGoes(hostLoads, hostIsDone)
		}, exitDone, "Version 1.0.2 runs", "", 0, 0},
		{"the updater does not begin", v1_2, v1_1, func(u *updating) { u.updates.isDeaf = true }, exitFailed, "did not begin|vps update --older", "", 0, -1},
		{"there is no updater", v1_2, v1_1, func(u *updating) { u.updates.fails = errors.New("There is no service") }, exitFailed, "There is no service|vps update --older", "", 0, 1},
		{"no connection", v1_1, v1_1, func(u *updating) {
			u.latest = func(context.Context) (release.Release, error) {
				return release.Release{}, errors.New("GitHub is busy")
			}
		}, exitFailed, "GitHub is busy", "", 0, 0},
		{"no VPS", v1_1, v1_1, func(u *updating) { u.vpss = nil }, exitFailed, "There is no VPS on this computer", "", 0, 0},
		{"no key", v1_1, v1_1, func(u *updating) {
			if err := os.RemoveAll(u.store.Folder); err != nil {
				u.t.Fatal(err)
			}
		}, exitFailed, "No SSH key detected on this computer", "", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newUpdating(t, tc.inVPS, tc.here)
			if tc.setUp != nil {
				tc.setUp(u)
			}
			u.says(tc.code, tc.want, tc.not)
			if got := int(u.orders.Load()); got != tc.orders {
				t.Errorf("%d orders", got)
			}
			if got := u.updates.starts; got != tc.hosts && (tc.hosts >= 0 || got < 2) {
				t.Errorf("the updater was started %d times", got)
			}
			if u.updates.isItself {
				t.Error("this program has installed itself")
			}
		})
	}
}

// The way of version 1.0.0 stays for a program that is newer than the installed ones, for a repair, and for who wants it.
func TestWhoInstallsItself(t *testing.T) {
	for _, tc := range []struct {
		this, has, args string
		isOld           bool
	}{
		{v1_2, v1_1, "", true}, {v1_1, v1_1, "--older", true}, {v1_0, v1_1, "--older", true}, {v1_1, "", "", true}, {"", v1_1, "", true},
		{v1_1, v1_1, "", false},
	} {
		u := newUpdating(t, v1_2, v1_2)
		release.Version, u.computerOf.version = tc.this, tc.has
		u.latest = func(context.Context) (release.Release, error) { return release.Release{Version: v1_1}, nil }
		_, err := u.run(t.Context(), append([]string{"update"}, strings.Fields(tc.args)...))
		if isOld := u.updates.isItself; isOld != tc.isOld || isOld != (err != nil) {
			t.Errorf("%+v: installed itself %v, %v", tc, isOld, err)
		}
	}
}

func TestQuestionBeforeTheUpdate(t *testing.T) {
	for typed, isWanted := range map[string]bool{"1\n": true, "2\n": false} {
		s, shown := talk(t, exchange{"", typed})
		n := news{Release: release.Release{Version: v1_2, Notes: "Shorter restarts." + strings.Repeat(" more", 200)}, isForVPS: true, isHere: true, has: v1_1}
		n.owner.Version = v1_1
		got, err := appOn(&computerOf{}, s).askForUpdate(n, nil)
		if got != isWanted || err != nil || strings.Contains(shown(), "Nothing was changed") == isWanted {
			t.Errorf("%q: %v, %v\n%s", typed, got, err, shown())
		}
		for _, part := range []string{"Shorter restarts.", "1.0.1 to 1.0.2", "go on running"} {
			if !strings.Contains(shown(), part) {
				t.Errorf("%q is not in\n%s", part, shown())
			}
		}
		if len(shown()) > 1500 {
			t.Error("the question is not in the window any more")
		}
	}
}

// Whoever presses Ctrl+C hears what goes on without him. Main calls undo.stop then.
func TestStoppedWhileItUpdates(t *testing.T) {
	for _, tc := range []struct {
		name, want, not string
		setUp           func(*updating) (isThere func() bool)
	}{
		{"nothing has taken the order yet", "may have got the order", "goes on with its update without", func(u *updating) func() bool {
			return func() bool { return isThere(filepath.Join(u.store.Agent, vpshost.OrderFile)) }
		}},
		{"the VPS is at it", "The VPS goes on with its update without this window|Afterwards it asks this computer", "Nothing was changed", func(u *updating) func() bool {
			u.obeys("", "", "starting", "downloading", "installing")
			return func() bool { return strings.Contains(u.shown(), installing) }
		}},
		{"this computer is at it", "The update of the programs on this computer goes on without this window", "Nothing was changed|The VPS goes on", func(u *updating) func() bool {
			u.obeys("", "", allStages...)
			u.hostGoes(hostLoads)
			return func() bool { return strings.Contains(u.shown(), "  downloading") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := newUpdating(t, v1_1, v1_1)
			isThere := tc.setUp(u)
			ctx, cancel := context.WithCancel(t.Context())
			ended := make(chan struct{})
			go func() { defer close(ended); _, _ = u.run(ctx, []string{"update"}) }()
			for deadline := time.Now().Add(20 * time.Second); !isThere(); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("it did not get there: %s", u.shown())
				}
			}
			before := len(u.shown())
			u.undo.stop() // and keeps the lock, so nothing goes on
			u.undo.lock.Unlock()
			cancel()
			<-ended
			said := strings.Join(strings.Fields(u.shown()[before:]), " ")
			for part := range strings.SplitSeq(tc.want, "|") {
				if !strings.Contains(said, part) {
					t.Errorf("%q is not in: %s", part, said)
				}
			}
			for part := range strings.SplitSeq(tc.not, "|") {
				if strings.Contains(said, part) {
					t.Errorf("%q is in: %s", part, said)
				}
			}
		})
	}
}
