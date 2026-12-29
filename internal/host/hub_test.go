package host

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type fakeMemory struct{ saved *Status }

func (f *fakeMemory) Host(v any) error {
	if f.saved != nil {
		s := *f.saved
		*v.(**Status) = &s
	}
	return nil
}

func (f *fakeMemory) SetHost(v any) error {
	s := *v.(*Status)
	f.saved = &s
	return nil
}

func TestMemoryCeiling(t *testing.T) {
	for _, tc := range []struct {
		saved *Status
		want  uint64
	}{
		{nil, 0}, {&Status{}, 0}, {&Status{MaxGB: 16}, 16 << 30}, {&Status{MaxGB: 1.5}, 3 << 29},
	} {
		h, err := NewHub(&fakeMemory{tc.saved}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := h.MemoryCeiling(); got != tc.want {
			t.Errorf("MemoryCeiling with %+v = %d, want %d", tc.saved, got, tc.want)
		}
	}
}

type notice struct {
	message string
	ok      bool
}

// dial connects a fake agent to the hub and returns its end.
func dial(t *testing.T, h *Hub) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		h.Serve(r.Context(), conn)
	}))
	t.Cleanup(srv.Close)
	h.mu.Lock()
	before := h.link
	h.mu.Unlock()
	conn, _, err := websocket.Dial(t.Context(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	until(t, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.link != nil && h.link != before
	})
	return conn
}

func until(t *testing.T, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("did not happen in time")
		}
	}
}

// answer reads one request as the agent, and sends back the reply with its ID.
func answer(t *testing.T, conn *websocket.Conn, reply Reply) <-chan Request {
	got := make(chan Request, 1)
	go func() {
		var r Request
		if err := wsjson.Read(t.Context(), conn, &r); err != nil {
			close(got)
			return
		}
		got <- r
		reply.ID = r.ID
		_ = wsjson.Write(t.Context(), conn, reply)
	}()
	return got
}

func TestConfigure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reply      Reply
		restarting bool
		err        string
	}{
		{name: "done", reply: Reply{}},
		{name: "restarting", reply: Reply{Restarting: true}, restarting: true},
		{name: "needs a restart", reply: Reply{NeedsRestart: true}, err: ErrNeedsRestart.Error()},
		{name: "refused", reply: Reply{Error: "too much"}, err: "too much"},
	} {
		h, _ := NewHub(&fakeMemory{}, func(string, bool) {})
		conn := dial(t, h)
		asked := answer(t, conn, tc.reply)
		restarting, err := h.Configure(t.Context(), Config{CPU: 2, MinGB: 3, MaxGB: 4}, true)
		text := ""
		if err != nil {
			text = err.Error()
		}
		if restarting != tc.restarting || text != tc.err {
			t.Errorf("%s: %v, %q", tc.name, restarting, text)
		}
		r := <-asked
		if r.Config == nil || *r.Config != (Config{CPU: 2, MinGB: 3, MaxGB: 4}) || !r.Restart {
			t.Errorf("%s: asked %+v", tc.name, r)
		}
	}
}

func TestOffline(t *testing.T) {
	h, _ := NewHub(&fakeMemory{&Status{CPU: 3}}, nil)
	if _, err := h.Configure(t.Context(), Config{}, false); !errors.Is(err, ErrOffline) {
		t.Errorf("Configure without an agent: %v", err)
	}
	s, err := h.State(t.Context())
	if err != nil || s.Connected || s.Status == nil || s.Status.CPU != 3 {
		t.Errorf("State without an agent = %+v, %v; want the last status", s, err)
	}
}

func TestAgentLeavesWhileAsked(t *testing.T) {
	h, _ := NewHub(&fakeMemory{}, nil)
	conn := dial(t, h)
	go func() {
		var r Request
		_ = wsjson.Read(t.Context(), conn, &r)
		conn.CloseNow()
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := h.Configure(ctx, Config{}, false); !errors.Is(err, ErrOffline) {
		t.Errorf("err = %v, want ErrOffline", err)
	}
}

func TestStateAsksOnlyWhenStale(t *testing.T) {
	memory := &fakeMemory{}
	h, _ := NewHub(memory, nil)
	conn := dial(t, h)
	asked := answer(t, conn, Reply{Status: &Status{CPU: 6}})
	s, err := h.State(t.Context())
	if err != nil || !s.Connected || s.Status == nil || s.Status.CPU != 6 {
		t.Fatalf("State = %+v, %v", s, err)
	}
	<-asked
	h.mu.Lock() // receive saves under the lock
	saved := memory.saved
	h.mu.Unlock()
	if saved == nil || saved.CPU != 6 {
		t.Errorf("saved %+v", saved)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := h.State(ctx); err != nil { // nobody answers now, so asking again would fail
		t.Errorf("a fresh status was asked for again: %v", err)
	}
}

func TestReadingsAndNotices(t *testing.T) {
	notices := make(chan notice, 2)
	h, _ := NewHub(&fakeMemory{}, func(m string, ok bool) { notices <- notice{m, ok} })
	old := dial(t, h)
	send := func(conn *websocket.Conn, r Reply) {
		t.Helper()
		if err := wsjson.Write(t.Context(), conn, r); err != nil {
			t.Fatal(err)
		}
	}
	send(old, Reply{Machine: &Machine{CPU: 7}, Notice: "changed"})
	if n := <-notices; n != (notice{"changed", true}) {
		t.Errorf("notice %+v", n)
	}
	if m := h.Machine(); m == nil || m.CPU != 7 {
		t.Errorf("Machine = %+v", m)
	}
	send(old, Reply{Notice: "failed: no", Error: "no"})
	if n := <-notices; n != (notice{"failed: no", false}) {
		t.Errorf("notice %+v", n)
	}

	// A second connection replaces the first, which is closed.
	replacement := dial(t, h)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := old.Read(ctx); err == nil || ctx.Err() != nil {
		t.Errorf("the old connection stays open: %v", err)
	}
	send(replacement, Reply{Machine: &Machine{CPU: 8}})
	until(t, func() bool { m := h.Machine(); return m != nil && m.CPU == 8 })

	replacement.Close(websocket.StatusNormalClosure, strings.Repeat("x", 3))
	until(t, func() bool { return h.Machine() == nil })
}

func TestLateReadingsOfAReplacedConnectionAreDropped(t *testing.T) {
	h, _ := NewHub(&fakeMemory{}, nil)
	replaced := &link{waiting: map[int64]chan Reply{}}
	h.link = &link{waiting: map[int64]chan Reply{}}
	h.receive(replaced, Reply{Machine: &Machine{CPU: 1}})
	if h.Machine() != nil {
		t.Error("took a reading from a connection that is gone")
	}
}
