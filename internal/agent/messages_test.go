package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vps-control/internal/host"
	"vps-control/internal/release"
)

type fakeUpdater struct {
	mu      sync.Mutex
	last    *host.UpdateStatus
	missing bool
	failure error
	starts  int
	during  func() // runs while it starts
}

func (f *fakeUpdater) Start(context.Context) error {
	if f.during != nil {
		f.during()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	return f.failure
}

func (f *fakeUpdater) Status() (*host.UpdateStatus, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last, !f.missing
}

type brokenSensors struct{}

func (brokenSensors) Read() (host.Machine, error) { return host.Machine{}, errors.New("no numbers") }

// talk connects an agent to a dashboard that only has the messages of the test. told gets everything that the agent says.
func talk(t *testing.T, a *Agent) (ask func(text string), told <-chan map[string]any) {
	t.Helper()
	dashboard := make(chan *websocket.Conn, 1)
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if conn, err := websocket.Accept(w, r, nil); err == nil {
			dashboard <- conn
			<-done
		}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	conn, _, err := websocket.Dial(ctx, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	var running sync.WaitGroup
	running.Go(func() { _ = a.Serve(ctx, conn) })
	t.Cleanup(func() { cancel(); running.Wait(); close(done); srv.Close() })
	other := <-dashboard
	said := make(chan map[string]any, 100)
	running.Go(func() {
		for {
			_, raw, err := other.Read(ctx)
			if err != nil {
				return
			}
			var r map[string]any
			if json.Unmarshal(raw, &r) == nil && r["machine"] == nil {
				said <- r
			}
		}
	})
	return func(text string) {
		if err := other.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
			t.Error(err)
		}
	}, said
}

func next(t *testing.T, told <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case r := <-told:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("the agent says nothing")
		return nil
	}
}

func quick(t *testing.T) {
	before := readEvery
	readEvery = 5 * time.Millisecond
	t.Cleanup(func() { readEvery = before }) // runs after the agent of the test has stopped
}

// A VPS that was taken over may choose the moment of an update, and nothing else.
func TestUpdatePassesNothingOn(t *testing.T) {
	vm, updater := &fakeVM{now: host.Status{CPU: 4, MinGB: 4, MaxGB: 8, DynamicMemory: true}}, &fakeUpdater{}
	a := New(Settings{VMName: "vps", LimitCPU: 8, LimitMemoryGB: 32}, vm, fakeSensors{})
	a.Updater = updater
	ask, told := talk(t, a)
	next(t, told) // the greeting
	ask(`{"id":7,"update":true,"version":"0.0.1","url":"https://bad.example/x.exe","file":"TVo=","args":["-x"],
		"config":{"cpu":8,"minGB":1,"maxGB":32},"restart":true}`)
	if got := next(t, told); !reflect.DeepEqual(got, map[string]any{"id": 7.0, "updating": true}) {
		t.Errorf("answered %v", got)
	}
	if updater.starts != 1 || len(vm.calls) != 0 {
		t.Errorf("started %d times, changes %v", updater.starts, vm.calls)
	}
	// The way to the updater has no place for anything of the VPS.
	start, _ := reflect.TypeFor[Updater]().MethodByName("Start")
	if start.Type.NumIn() != 1 || start.Type.In(0) != reflect.TypeFor[context.Context]() {
		t.Errorf("an updater is started with %v", start.Type)
	}
}

func TestUpdateRefused(t *testing.T) {
	vm := &fakeVM{now: host.Status{CPU: 4, MinGB: 4, MaxGB: 8, DynamicMemory: true}}
	a := New(Settings{LimitCPU: 8, LimitMemoryGB: 32}, vm, fakeSensors{})
	want := host.Request{Update: true}
	// Without an updater it answers like an agent that does not know the request.
	if got := a.answer(t.Context(), want); got.Updating || got.Error != "" || got.Status == nil || got.Status.CanUpdate {
		t.Errorf("no updater: %+v", got)
	}
	updater := &fakeUpdater{missing: true}
	a.Updater = updater
	if got := a.answer(t.Context(), want); got.Updating || got.Status == nil || got.Status.CanUpdate || updater.starts != 0 {
		t.Errorf("not installed: %+v", got)
	}
	updater.missing = false
	a.busy.Lock() // a change of resources
	if got := a.answer(t.Context(), want); got.Error != errBusy || got.Updating || updater.starts != 0 {
		t.Errorf("busy: %+v", got)
	}
	a.busy.Unlock()
	updater.during = func() {
		if got := a.answer(t.Context(), want); got.Error != errBusy {
			t.Errorf("a second one at the same time: %+v", got)
		}
		if got := a.answer(t.Context(), host.Request{Config: &host.Config{CPU: 4, MinGB: 1, MaxGB: 8}}); got.Error != errBusy {
			t.Errorf("a change at the same time: %+v", got)
		}
	}
	if got := a.answer(t.Context(), want); !got.Updating || got.Error != "" || updater.starts != 1 {
		t.Errorf("started: %+v", got)
	}
	updater.during, updater.failure = nil, errors.New("access denied")
	a.started = time.Now().Add(-startEvery) // a minute later
	if got := a.answer(t.Context(), want); got.Updating || !strings.Contains(got.Error, "access denied") {
		t.Errorf("failed: %+v", got)
	}
	if got := a.answer(t.Context(), host.Request{Config: &host.Config{CPU: 4, MinGB: 1, MaxGB: 8}}); got.Error != "" {
		t.Errorf("a change afterwards: %+v", got)
	}
}

// A VPS that was taken over must not fill the disk of the computer with log lines, or start the updater all the time. A start
// that fails counts too, and a new connection does not help.
func TestUpdateFlood(t *testing.T) {
	var logged strings.Builder
	log.SetOutput(&logged) // the log package lets one goroutine write at a time
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	updater := &fakeUpdater{failure: errors.New("already running")}
	a := New(Settings{LimitCPU: 8, LimitMemoryGB: 32}, &fakeVM{now: host.Status{CPU: 4}}, fakeSensors{})
	a.Updater = updater
	flood := func(first string) {
		t.Helper()
		t.Run("connection", func(t *testing.T) { // its end is the end of the connection
			ask, told := talk(t, a)
			next(t, told)
			for i := range 200 {
				ask(`{"id":1,"update":true}`)
				want := errTooSoon
				if i == 0 {
					want = first
				}
				if got := next(t, told); got["updating"] != nil || !strings.Contains(fmt.Sprint(got["error"]), want) {
					t.Fatalf("request %d: %v", i, got)
				}
			}
		})
	}
	check := func(want int) {
		t.Helper()
		if n := strings.Count(logged.String(), "asks for an update"); updater.starts != want || n != want {
			t.Errorf("%d starts and %d log lines, want %d", updater.starts, n, want)
		}
		if n := strings.Count(logged.String(), "\n"); n > 10 { // with the lines of the connections
			t.Errorf("%d log lines:\n%s", n, logged.String())
		}
	}
	flood("already running")
	flood(errTooSoon)
	check(1)
	a.started = time.Now().Add(-startEvery) // a minute later
	flood("already running")
	check(2)
}

// A dashboard from before the new fields sends these, word for word.
func TestOldDashboard(t *testing.T) {
	a := New(Settings{VMName: "vps", LimitCPU: 8, LimitMemoryGB: 32}, &fakeVM{now: host.Status{CPU: 4, MinGB: 4, MaxGB: 8, DynamicMemory: true}}, fakeSensors{})
	a.Updater = &fakeUpdater{}
	ask, told := talk(t, a)
	next(t, told)
	for _, tc := range []struct{ asks, field string }{
		{`{"id":1}`, "status"},
		{`{"id":2,"config":{"cpu":4,"minGB":2,"maxGB":16}}`, "status"},
		{`{"id":3,"config":{"cpu":2,"minGB":2,"maxGB":16}}`, "needsRestart"},
		{`{"id":4,"config":{"cpu":9,"minGB":2,"maxGB":16}}`, "error"},
	} {
		ask(tc.asks)
		if got := next(t, told); len(got) != 2 || got[tc.field] == nil {
			t.Errorf("%s: %v", tc.asks, got)
		}
	}
	if n := a.Updater.(*fakeUpdater).starts; n != 0 {
		t.Errorf("%d updates that nobody asked for", n)
	}
}

// The dashboard hears of a new address and of the end of an update without asking, even when the sensors do not work.
func TestNews(t *testing.T) {
	quick(t)
	var mu sync.Mutex
	address, real := "192.0.2.9:51821", ownAddress
	ownAddress = func(port uint16) string {
		mu.Lock()
		defer mu.Unlock()
		if port != 51821 {
			t.Errorf("asked for port %d", port)
		}
		return address
	}
	t.Cleanup(func() { ownAddress = real })
	version := release.Version
	release.Version = "1.0.0"
	t.Cleanup(func() { release.Version = version })
	set := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }

	vm, updater := &fakeVM{now: host.Status{CPU: 4, MinGB: 8, MaxGB: 8, FixedMemory: true}}, &fakeUpdater{missing: true}
	a := New(Settings{LimitCPU: 8, LimitMemoryGB: 32, Port: 51821}, vm, brokenSensors{})
	a.Updater = updater
	_, told := talk(t, a)
	status := func(addresses string, canUpdate bool, stage string) {
		t.Helper()
		r := next(t, told)
		raw, _ := json.Marshal(r["status"])
		var s host.Status
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		got := ""
		if s.Update != nil {
			got = s.Update.Stage
		}
		if r["id"] != 0.0 || strings.Join(s.Addresses, ",") != addresses || s.CanUpdate != canUpdate || got != stage || !s.FixedMemory || s.Version != "1.0.0" ||
			!slices.Contains([]string{"windows", "linux", "macos"}, s.OS) || s.LimitCPU != 8 {
			t.Errorf("told %s; want %s, %v, %q", raw, addresses, canUpdate, stage)
		}
	}
	status("192.0.2.9:51821", false, "")
	set(func() { address = "192.0.2.10:51821" })
	status("192.0.2.10:51821", false, "")
	updater.mu.Lock()
	updater.missing, updater.last = false, &host.UpdateStatus{Stage: "installing"}
	updater.mu.Unlock()
	status("192.0.2.10:51821", true, "installing")
	for _, none := range []string{"169.254.3.4:51821", ""} { // the cable was pulled for a moment
		set(func() { address = none })
		time.Sleep(50 * time.Millisecond)
	}
	updater.mu.Lock()
	updater.last = &host.UpdateStatus{Stage: "done"}
	updater.mu.Unlock()
	status("192.0.2.10:51821", true, "done")
	time.Sleep(50 * time.Millisecond)
	select {
	case r := <-told:
		t.Errorf("without news it said %v", r)
	default:
	}
}

// Under Hyper-V the VPS has an address of its own, and every status costs a PowerShell.
func TestNoNewsUnderHyperV(t *testing.T) {
	quick(t)
	real := ownAddress
	ownAddress = func(uint16) string { t.Error("looked for an address"); return "" }
	t.Cleanup(func() { ownAddress = real })
	_, told := talk(t, New(Settings{LimitCPU: 8, LimitMemoryGB: 32}, &fakeVM{}, fakeSensors{}))
	next(t, told)
	time.Sleep(50 * time.Millisecond)
	select {
	case r := <-told:
		t.Errorf("without news it said %v", r)
	default:
	}
}

// News must not start one PowerShell after the other while Hyper-V does not work.
func TestNewsWithoutAVirtualMachine(t *testing.T) {
	quick(t)
	vm := &fakeVM{broken: true}
	a := New(Settings{}, vm, fakeSensors{})
	a.Updater = &fakeUpdater{}
	_, told := talk(t, a)
	if r := next(t, told); r["error"] == nil {
		t.Errorf("greeting %v", r)
	}
	time.Sleep(100 * time.Millisecond)
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if vm.asked != 2 { // the greeting and the news
		t.Errorf("asked %d times", vm.asked)
	}
}

func TestFixedMemory(t *testing.T) {
	now := host.Status{CPU: 4, MinGB: 8, MaxGB: 8, FixedMemory: true}
	for _, tc := range []struct {
		name         string
		c            host.Config
		err          string
		needsRestart bool
	}{
		{"nothing new", host.Config{CPU: 4, MinGB: 8, MaxGB: 8}, "", false},
		{"more vCPU", host.Config{CPU: 5, MinGB: 8, MaxGB: 8}, "", true},
		{"more memory", host.Config{CPU: 4, MinGB: 16, MaxGB: 16}, "", true},
		{"less memory", host.Config{CPU: 4, MinGB: 4, MaxGB: 4}, "", true},
		{"a range", host.Config{CPU: 4, MinGB: 4, MaxGB: 8}, "must be the same", false},
		{"too much", host.Config{CPU: 4, MinGB: 33, MaxGB: 33}, "from 1 to 32 GB", false},
	} {
		vm := &fakeVM{now: now}
		a := New(Settings{LimitCPU: 8, LimitMemoryGB: 32}, vm, fakeSensors{})
		got := a.answer(t.Context(), host.Request{Config: &tc.c})
		if !strings.Contains(got.Error, tc.err) || (got.Error == "") != (tc.err == "") || got.NeedsRestart != tc.needsRestart {
			t.Errorf("%s: %+v", tc.name, got)
		}
		if len(vm.calls) != 0 { // the supervisor would restart the VPS
			t.Errorf("%s: changed without leave", tc.name)
		}
		if !a.busy.TryLock() {
			t.Errorf("%s: no change is possible afterwards", tc.name)
		}
	}
}

// The real agent and the real hub, with an updater.
func TestUpdateFromTheDashboard(t *testing.T) {
	every := startEvery
	startEvery = 0
	t.Cleanup(func() { startEvery = every }) // runs after the agent of the test has stopped
	updater := &fakeUpdater{last: &host.UpdateStatus{Stage: "done", Version: "1.0.0"}}
	f := connect(t, func(a *Agent) { a.Updater = updater })
	if p := f.hub.Programs(); p == nil || !p.IsConnected || !p.CanUpdate || p.Run == nil || p.Run.Stage != "done" {
		t.Errorf("programs %+v", p)
	}
	if err := f.hub.UpdatePrograms(t.Context()); err != nil || updater.starts != 1 {
		t.Errorf("update: %v, started %d times", err, updater.starts)
	}
	updater.mu.Lock()
	updater.failure = errors.New("access denied")
	updater.mu.Unlock()
	if err := f.hub.UpdatePrograms(t.Context()); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Errorf("a failed start: %v", err)
	}
}
