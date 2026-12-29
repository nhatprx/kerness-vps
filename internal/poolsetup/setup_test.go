package poolsetup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/system"
)

type fakeStore struct{ raw []byte }

func (f *fakeStore) Pool(v any) error {
	if f.raw == nil {
		return nil
	}
	return json.Unmarshal(f.raw, v)
}
func (f *fakeStore) SetPool(v any) (err error) { f.raw, err = json.Marshal(v); return err }

type fakeGitHub struct {
	tag   string
	err   error
	begun chan struct{}
	wait  chan struct{}
}

func (f *fakeGitHub) newest(context.Context, deploykey.Key, string) (string, error) {
	if f.wait != nil {
		close(f.begun)
		<-f.wait
	}
	return f.tag, f.err
}
func (f *fakeGitHub) download(_ context.Context, _ deploykey.Key, _, tag, file string) error {
	return os.WriteFile(file, []byte(tag), 0o600)
}

// fakeMachine stands for systemd and the installer behind it.
type fakeMachine struct {
	*Setup
	requests []string
	active   string
	restarts int
	refuses  error
	fails    string
}

func (f *fakeMachine) ServiceState(context.Context, string) (string, int, error) {
	return f.active, f.restarts, nil
}
func (f *fakeMachine) ServiceAction(_ context.Context, name string, verb system.Verb) error {
	if f.refuses != nil {
		return f.refuses
	}
	raw, err := os.ReadFile(filepath.Join(f.folder, requestFile))
	if err != nil || name != installer || verb != "start" {
		return errors.New("not expected")
	}
	f.requests = append(f.requests, string(raw))
	var r request
	json.Unmarshal(raw, &r)
	if f.fails == "" && r.Action == install {
		tag, _ := os.ReadFile(filepath.Join(f.folder, codeFile))
		os.MkdirAll(f.program, 0o755)
		os.WriteFile(filepath.Join(f.program, "package.json"), []byte(`{"version":"`+strings.TrimPrefix(string(tag), "v")+`"}`), 0o644)
	} else if f.fails == "" {
		os.RemoveAll(f.program)
	}
	os.WriteFile(f.status, []byte(`{"error":"`+f.fails+`"}`), 0o644)
	os.Remove(filepath.Join(f.folder, requestFile))
	return errors.New("the answer of systemctl does not count")
}

func newSetup(t *testing.T) (*Setup, *fakeMachine, *fakeGitHub) {
	t.Helper()
	dir, machine, hub := t.TempDir(), &fakeMachine{active: "active"}, &fakeGitHub{tag: "v1.2.0"}
	s, err := New(dir, &fakeStore{}, machine, func(context.Context) bool { return false }, func(string, bool) {})
	if err != nil {
		t.Fatal(err)
	}
	machine.Setup, s.fetch = s, hub
	s.program, s.accounts, s.status = filepath.Join(dir, "program"), filepath.Join(dir, "accounts"), filepath.Join(dir, "status")
	return s, machine, hub
}

func settled(t *testing.T, s *Setup) State {
	t.Helper()
	for range 500 {
		if now := s.State(t.Context()); now.Step == "" {
			return now
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("it does not end")
	return State{}
}

func TestSetup(t *testing.T) {
	s, machine, hub := newSetup(t)
	now := s.State(t.Context())
	if now.Condition != Missing || now.Repository != usualRepository || now.IsConnected || !strings.HasPrefix(now.PublicKey, "ssh-ed25519 ") {
		t.Fatalf("at first: %+v", now)
	}

	hub.err = deploykey.ErrDenied
	if err := s.Install("a/b"); err != nil {
		t.Fatal(err)
	}
	if now = settled(t, s); now.Error != deploykey.ErrDenied.Error() || now.IsConnected || len(machine.requests) > 0 {
		t.Errorf("without the key at GitHub: %+v", now)
	}

	hub.err = nil
	s.Install("a/b")
	if now = settled(t, s); now.Error != "" || now.Version != "v1.2.0" || now.Newer != "" || now.Condition != Starting || now.Repository != "a/b" || !now.IsConnected {
		t.Errorf("installed: %+v", now)
	}
	if _, err := os.Stat(filepath.Join(s.folder, codeFile)); err == nil {
		t.Error("the download is still there")
	}

	hub.tag = "v1.10.0"
	if err := s.Check(t.Context(), "a/b"); err != nil {
		t.Fatal(err)
	}
	if now = s.State(t.Context()); now.Newer != "v1.10.0" {
		t.Errorf("a newer release: %+v", now)
	}
	machine.fails = "it did not start"
	s.Install("a/b")
	if now = settled(t, s); now.Error != "it did not start" || now.Version != "v1.2.0" || now.Newer != "v1.10.0" {
		t.Errorf("an update that failed: %+v", now)
	}

	machine.fails = ""
	key := now.PublicKey
	s.Remove(false)
	if now = settled(t, s); now.Condition != Missing || now.IsConnected || now.PublicKey == key || now.Newer != "" {
		t.Errorf("removed: %+v", now)
	}
	s.Remove(true)
	key = settled(t, s).PublicKey
	if again := settled(t, s); again.PublicKey != key {
		t.Error("deleting old accounts changed a key that may be at GitHub already")
	}
	if last := machine.requests[len(machine.requests)-2:]; last[0] != `{"action":"remove","deleteAccounts":false}` || last[1] != `{"action":"remove","deleteAccounts":true}` {
		t.Errorf("%q", last)
	}
}

func TestConditions(t *testing.T) {
	s, machine, _ := newSetup(t)
	s.Install("a/b")
	settled(t, s)
	for _, tc := range []struct {
		active   string
		restarts int
		want     Condition
	}{{"inactive", 0, Stopped}, {"activating", 0, Starting}, {"active", 1, Starting}, {"activating", 5, Failing}, {"failed", 0, Failing}} {
		machine.active, machine.restarts = tc.active, tc.restarts
		if got := s.State(t.Context()).Condition; got != tc.want {
			t.Errorf("%s after %d restarts = %s, want %s", tc.active, tc.restarts, got, tc.want)
		}
	}
	s.running = func(context.Context) bool { return true }
	if got := s.State(t.Context()).Condition; got != Running {
		t.Errorf("answering = %s", got)
	}
}

func TestOneAtATime(t *testing.T) {
	s, _, hub := newSetup(t)
	hub.begun, hub.wait = make(chan struct{}), make(chan struct{})
	s.Install("a/b")
	<-hub.begun
	if err := s.Install("a/b"); err != ErrBusy {
		t.Errorf("twice: %v", err)
	}
	close(hub.wait)
	settled(t, s)
	os.WriteFile(s.status, []byte(`{"step":"Starting"}`), 0o644) // since before the dashboard started
	if err := s.Remove(true); err != ErrBusy || s.State(t.Context()).Step != "Starting" {
		t.Errorf("while root works: %v", err)
	}
	if err := s.Install("--upload-pack=x/y"); err != deploykey.ErrBadRepository {
		t.Errorf("a bad name: %v", err)
	}
}

func TestBadRepositoryNames(t *testing.T) {
	s, _, hub := newSetup(t)
	hub.err = errors.New("GitHub was asked")
	for _, name := range []string{"", "https://evil.example/a/b", "git@evil.example:a/b", "--upload-pack=x/y", "a/..", "a/b/c", "a/b'", "a/b x", "a/b\n"} {
		if a, b := s.Install(name), s.Check(t.Context(), name); a != deploykey.ErrBadRepository || b != deploykey.ErrBadRepository {
			t.Errorf("%q: %v, %v", name, a, b)
		}
	}
}

func TestInstallerThatDoesNotStart(t *testing.T) {
	s, machine, _ := newSetup(t)
	machine.refuses = errors.New("sudo says no")
	s.Install("a/b")
	if now := settled(t, s); !strings.Contains(now.Error, "sudo says no") {
		t.Errorf("%+v", now)
	}
	if _, err := os.Stat(filepath.Join(s.folder, requestFile)); err == nil {
		t.Error("the request would be done at the next start of the VPS")
	}
}

func TestNewestOf(t *testing.T) {
	refs := map[string]string{"refs/heads/v9.0.0": "1"}
	if _, err := newestOf(refs); err != errNoRelease {
		t.Error(err)
	}
	for _, tag := range []string{"v1.9.0", "v1.10.0", "v2.0.0-beta", "v02.0.0", "v3.0.0;id", "v9.9", "latest"} {
		refs["refs/tags/"+tag] = "1"
	}
	if got, err := newestOf(refs); got != "v1.10.0" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
}
