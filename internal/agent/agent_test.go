package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"vps-control/internal/host"
	"vps-control/internal/store"
)

// fakeVM is a machine whose restart also cuts the agent's connection, as the real one does.
type fakeVM struct {
	mu      sync.Mutex
	now     host.Status
	calls   []bool // the restart argument of each change
	failure error
	broken  bool // it does not even tell its status
	// answered holds a restart back until the dashboard has its answer. The real one takes many seconds.
	answered chan struct{}

	asking, most atomic.Int32
	asked        int
}

func (f *fakeVM) Status(context.Context) (host.Status, bool, error) {
	if n := f.asking.Add(1); n > f.most.Load() {
		f.most.Store(n)
	}
	defer f.asking.Add(-1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	if f.broken {
		return host.Status{}, false, errors.New("Hyper-V does not answer")
	}
	return f.now, true, nil
}

func (f *fakeVM) Configure(_ context.Context, c host.Config, restart bool) error {
	if restart {
		<-f.answered
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, restart)
	if f.failure != nil {
		return f.failure
	}
	f.now.CPU, f.now.MinGB, f.now.MaxGB, f.now.DynamicMemory = c.CPU, float64(c.MinGB), float64(c.MaxGB), true
	return nil
}

type fakeSensors struct{}

func (fakeSensors) Read() (host.Machine, error) { return host.Machine{CPU: 12, MemUsed: 5}, nil }

type fixture struct {
	hub     *host.Hub
	store   *store.Store
	vm      *fakeVM
	notices chan string
}

// connect runs a real agent against a real hub, without the tunnel, and reconnects like Run does.
func connect(t *testing.T, prepare ...func(*Agent)) fixture {
	t.Helper()
	f := fixture{vm: &fakeVM{now: host.Status{VMName: "vps", CPU: 4, MinGB: 16, MaxGB: 16}, answered: make(chan struct{})}, notices: make(chan string, 1)}
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if f.hub, err = host.NewHub(st, func(message string, ok bool) { f.notices <- message }); err != nil {
		t.Fatal(err)
	}
	f.store = st
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		f.hub.Serve(r.Context(), conn)
	}))
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	t.Cleanup(func() { cancel(); running.Wait(); srv.Close() })
	a := New(Settings{VMName: "vps", LimitCPU: 8, LimitMemoryGB: 24}, f.vm, fakeSensors{})
	for _, set := range prepare {
		set(a)
	}
	running.Go(func() {
		for ctx.Err() == nil {
			if conn, _, err := websocket.Dial(ctx, srv.URL, nil); err == nil {
				_ = a.Serve(ctx, conn)
			}
		}
	})
	f.waitForStatus(t)
	return f
}

func (f fixture) waitForStatus(t *testing.T) host.Status {
	t.Helper()
	for range 200 {
		if s, err := f.hub.State(t.Context()); err == nil && s.Connected && s.Status != nil {
			return *s.Status
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the agent did not connect")
	return host.Status{}
}

func TestChanges(t *testing.T) {
	f := connect(t)
	ctx := t.Context()
	if s := f.waitForStatus(t); s.LimitCPU != 8 || s.LimitMemoryGB != 24 || f.hub.MemoryCeiling() != 16<<30 {
		t.Errorf("status %+v, ceiling %d", s, f.hub.MemoryCeiling())
	}
	for _, c := range []host.Config{{CPU: 9, MinGB: 2, MaxGB: 16}, {CPU: 0, MinGB: 2, MaxGB: 16}, {CPU: 4, MinGB: 2, MaxGB: 25}, {CPU: 4, MinGB: 8, MaxGB: 4}, {CPU: 4, MaxGB: 4}} {
		if _, err := f.hub.Configure(ctx, c, true); err == nil || errors.Is(err, host.ErrNeedsRestart) {
			t.Errorf("%+v was accepted: %v", c, err)
		}
	}
	want := host.Config{CPU: 8, MinGB: 2, MaxGB: 16}
	if _, err := f.hub.Configure(ctx, want, false); !errors.Is(err, host.ErrNeedsRestart) {
		t.Errorf("a change that needs a restart: %v", err)
	}
	if len(f.vm.calls) != 0 {
		t.Fatalf("changes were made without leave: %v", f.vm.calls)
	}
	if restarting, err := f.hub.Configure(ctx, want, true); err != nil || !restarting {
		t.Fatalf("restart: %v, %v", restarting, err)
	}
	close(f.vm.answered)
	// The result arrives on a new connection.
	if got := <-f.notices; !strings.Contains(got, "8 vCPU") {
		t.Errorf("notice %q", got)
	}
	if s := f.waitForStatus(t); s.CPU != 8 || !s.DynamicMemory || s.MinGB != 2 {
		t.Errorf("after the restart: %+v", s)
	}
	// Now a wider range works at once.
	if restarting, err := f.hub.Configure(ctx, host.Config{CPU: 8, MinGB: 1, MaxGB: 24}, false); err != nil || restarting {
		t.Errorf("live change: %v, %v", restarting, err)
	}
	if f.hub.MemoryCeiling() != 24<<30 {
		t.Error("the hub does not know the new ceiling")
	}
	if again, err := host.NewHub(f.store, nil); err != nil || again.MemoryCeiling() != 24<<30 {
		t.Errorf("after a restart the dashboard forgot the ceiling: %v", err)
	}
	if !reflect.DeepEqual(f.vm.calls, []bool{true, false}) {
		t.Errorf("changes: %v", f.vm.calls)
	}
}

// A VPS that was taken over must not be able to start any number of PowerShells on Windows.
func TestFlood(t *testing.T) {
	const flood = 200
	vm := &fakeVM{}
	answers := make(chan int, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var first host.Reply
		_ = wsjson.Read(r.Context(), conn, &first)
		vm.mu.Lock() // no answer can be finished
		for i := range flood {
			_ = wsjson.Write(r.Context(), conn, host.Request{ID: int64(i + 1)})
		}
		refused := 0
		for refused < flood-maxRequests {
			var reply host.Reply
			if wsjson.Read(r.Context(), conn, &reply) != nil {
				break
			}
			if reply.Error != "" {
				refused++
			}
		}
		vm.mu.Unlock()
		answers <- refused
	}))
	defer srv.Close()
	conn, _, err := websocket.Dial(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = New(Settings{VMName: "vps"}, vm, fakeSensors{}).Serve(t.Context(), conn)
	if refused := <-answers; refused != flood-maxRequests || vm.most.Load() > maxRequests {
		t.Errorf("refused %d, %d at the same time", refused, vm.most.Load())
	}
}

func TestFailedRestartIsReported(t *testing.T) {
	f := connect(t)
	f.vm.failure = errors.New("out of memory")
	if _, err := f.hub.Configure(t.Context(), host.Config{CPU: 8, MinGB: 2, MaxGB: 16}, true); err != nil {
		t.Fatal(err)
	}
	close(f.vm.answered)
	if got := <-f.notices; !strings.Contains(got, "out of memory") {
		t.Errorf("notice %q", got)
	}
}

func TestOffline(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub, err := host.NewHub(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := hub.State(t.Context()); err != nil || s.Connected || s.Status != nil {
		t.Errorf("state %+v, %v", s, err)
	}
	if _, err := hub.Configure(t.Context(), host.Config{}, false); !errors.Is(err, host.ErrOffline) {
		t.Errorf("configure: %v", err)
	}
}

func TestReadingsReachTheDashboard(t *testing.T) {
	f := connect(t)
	for range 200 {
		if m := f.hub.Machine(); m != nil {
			if m.CPU != 12 || m.MemUsed != 5 {
				t.Errorf("reading %+v", m)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no reading arrived")
}

// On a computer that is the VPS itself there is nothing to share out, whatever an old dashboard asks for.
func TestTheWholeComputer(t *testing.T) {
	f := connect(t, func(a *Agent) { a.settings.Whole = true })
	if _, err := f.hub.Configure(t.Context(), host.Config{CPU: 2, MinGB: 2, MaxGB: 4}, true); err == nil || !strings.Contains(err.Error(), "is the VPS itself") {
		t.Errorf("%v", err)
	}
	if len(f.vm.calls) != 0 {
		t.Errorf("changes: %v", f.vm.calls)
	}
}
