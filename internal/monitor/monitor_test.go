package monitor

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"vps-control/internal/host"
	"vps-control/internal/store"
	"vps-control/internal/system"
)

type fakeMachine struct {
	mu         sync.Mutex
	metrics    system.Metrics
	containers []system.Container
}

func (f *fakeMachine) Metrics() (system.Metrics, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.metrics, nil
}

func (f *fakeMachine) Containers(context.Context, bool) ([]system.Container, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.containers, nil
}

func (f *fakeMachine) setCPU(cpu float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metrics.CPU = cpu
}

func (f *fakeMachine) setContainer(state, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.containers = []system.Container{{Name: "web", State: state, Status: status}}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// start runs a monitor inside a synctest bubble. Later sleeps land between ticks, never on one.
func start(t *testing.T, machine *fakeMachine) (*Monitor, *store.Store) {
	st := openStore(t)
	m := New("vps", st, machine, noWindows{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	time.Sleep(time.Second)
	return m, st
}

// expectKinds compares every event so far, oldest first.
func expectKinds(t *testing.T, st *store.Store, when string, want ...store.EventKind) {
	t.Helper()
	synctest.Wait()
	events, err := st.Events()
	if err != nil {
		t.Fatal(err)
	}
	var got []store.EventKind
	for _, e := range events {
		got = append([]store.EventKind{e.Kind}, got...)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: events = %v, want %v", when, got, want)
	}
}

func TestCPUAlertFiresOnceAndRecoversOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		machine := &fakeMachine{}
		m, st := start(t, machine)

		machine.setCPU(99)
		time.Sleep(4 * time.Minute)
		machine.setCPU(10)
		time.Sleep(time.Minute)
		expectKinds(t, st, "a spike shorter than the hold time")

		machine.setCPU(99)
		time.Sleep(4*time.Minute + 50*time.Second)
		expectKinds(t, st, "before the hold time")
		time.Sleep(20 * time.Second)
		expectKinds(t, st, "after the hold time", store.Alert)
		if s, err := m.Snapshot(); err != nil || len(s.ActiveAlerts) != 1 {
			t.Errorf("active alerts = %v, %v; want one", s.ActiveAlerts, err)
		}
		time.Sleep(time.Hour)
		expectKinds(t, st, "an hour later", store.Alert)

		machine.setCPU(10)
		time.Sleep(time.Hour)
		expectKinds(t, st, "after recovery", store.Alert, store.Recovery)
		if s, err := m.Snapshot(); err != nil || len(s.ActiveAlerts) != 0 {
			t.Errorf("active alerts = %v, %v; want none", s.ActiveAlerts, err)
		}
	})
}

func TestContainerAlerts(t *testing.T) {
	const pause = 2 * time.Minute // several container checks
	for _, tc := range []struct {
		name  string
		steps func(*Monitor, *fakeMachine)
		want  []store.EventKind
	}{
		{"crash and return", func(_ *Monitor, f *fakeMachine) {
			f.setContainer("running", "Up")
			time.Sleep(pause)
			f.setContainer("exited", "Exited (1)")
			time.Sleep(pause)
			f.setContainer("running", "Up")
		}, []store.EventKind{store.Alert, store.Recovery}},
		{"unhealthy", func(_ *Monitor, f *fakeMachine) {
			f.setContainer("running", "Up 1 hour (unhealthy)")
		}, []store.EventKind{store.Alert}},
		{"never seen running", func(_ *Monitor, f *fakeMachine) {
			f.setContainer("exited", "Exited (0)")
		}, nil},
		{"requested stop", func(m *Monitor, f *fakeMachine) {
			f.setContainer("running", "Up")
			time.Sleep(pause)
			m.ExpectContainer("web", true)
			f.setContainer("exited", "Exited (0)")
		}, nil},
		{"crash after a requested stop and a start from the dashboard", func(m *Monitor, f *fakeMachine) {
			f.setContainer("running", "Up")
			time.Sleep(pause)
			m.ExpectContainer("web", true)
			f.setContainer("exited", "Exited (0)")
			time.Sleep(pause)
			m.ExpectContainer("web", false)
			f.setContainer("running", "Up")
			time.Sleep(pause)
			f.setContainer("exited", "Exited (1)")
		}, []store.EventKind{store.Alert}},
		// "docker start" over SSH never goes through ExpectContainer.
		{"crash after a requested stop and a start from outside", func(m *Monitor, f *fakeMachine) {
			f.setContainer("running", "Up")
			time.Sleep(pause)
			m.ExpectContainer("web", true)
			f.setContainer("exited", "Exited (0)")
			time.Sleep(pause)
			f.setContainer("running", "Up")
			time.Sleep(pause)
			f.setContainer("exited", "Exited (1)")
		}, []store.EventKind{store.Alert}},
		{"crash after a requested stop and a quick start from outside", func(m *Monitor, f *fakeMachine) {
			f.setContainer("running", "Up")
			time.Sleep(pause)
			m.ExpectContainer("web", true)
			m.ContainerStopped("web") // no look at it while it was stopped
			time.Sleep(pause)
			f.setContainer("exited", "Exited (1)")
		}, []store.EventKind{store.Alert}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				machine := &fakeMachine{}
				m, st := start(t, machine)
				tc.steps(m, machine)
				time.Sleep(pause)
				expectKinds(t, st, "at the end", tc.want...)
			})
		})
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTelegramErrorsHideTheToken(t *testing.T) {
	old := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	called := false
	http.DefaultClient.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("network down")
	})

	st := openStore(t)
	m := New("vps", st, &fakeMachine{}, noWindows{})
	if err := m.SendTelegram(t.Context(), "hi"); !errors.Is(err, errTelegramUnset) {
		t.Errorf("without a token: err = %v, want errTelegramUnset", err)
	}
	if err := errors.Join(st.SetTelegramToken("123:secret"), st.SaveSettings(store.Settings{TelegramChatID: "1"})); err != nil {
		t.Fatal(err)
	}
	err := m.SendTelegram(t.Context(), "hi")
	if !called || err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("called = %v, err = %v; want an error without the token", called, err)
	}
}

type noWindows struct{}

func (noWindows) Machine() *host.Machine { return nil }
func (noWindows) SetGuest(host.Guest)    {}
