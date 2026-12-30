package pool

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"vps-control/internal/domains"
	"vps-control/internal/system"
	"vps-control/internal/unixtest"
)

// machine is systemd. It notes what it is asked to do, and do stands for the services themselves.
type machine struct {
	did      []string
	do       func(name string, verb system.Verb) error
	active   string
	restarts int
	err      error
}

func (m *machine) ServiceAction(_ context.Context, name string, verb system.Verb) error {
	m.did = append(m.did, string(verb)+" "+name)
	if m.do != nil {
		return m.do(name, verb)
	}
	return nil
}
func (m *machine) ServiceState(context.Context, string) (string, int, error) {
	return m.active, m.restarts, m.err
}

// newPool is one that is installed and off, in folders of the test.
func newPool(t *testing.T) (*Pool, *machine) {
	t.Helper()
	dir, m := t.TempDir(), &machine{active: "inactive"}
	p := New(dir, m)
	p.code, p.engine = filepath.Join(dir, "agent-pool.tar"), filepath.Join(dir, "node")
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	p.user = me.Username
	for _, path := range []string{p.code, p.engine} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A socket cannot have a long path, and the folder of the test may have one.
	short, err := os.MkdirTemp("", "pool")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	p.page, p.share = filepath.Join(short, "page.sock"), filepath.Join(short, "share.sock")
	return p, m
}

// listen has handle answer on a socket until stop.
func listen(t *testing.T, socket string, handle http.HandlerFunc) (stop func()) {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handle}
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })
	return func() { srv.Close() }
}

// standIn is the page of Agent Pool with what the dashboard uses of its API.
type standIn struct {
	t        *testing.T
	token    string
	hostname any
	names    []string
	up       bool
	pages    int // how often the token was asked for
}

func (s *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != pageHost {
		s.t.Errorf("asked as %s", r.Host)
	}
	if r.URL.Path == "/" {
		s.pages++
		io.WriteString(w, "<script>\nconst TOKEN = '"+s.token+"';\n</script>")
		return
	}
	say := func(status int, value any) { w.WriteHeader(status); json.NewEncoder(w).Encode(value) }
	if r.Header.Get("X-Ui-Token") != s.token {
		say(401, map[string]string{"error": "token"})
		return
	}
	in := map[string]any{}
	json.NewDecoder(r.Body).Decode(&in)
	switch r.Method + " " + r.URL.Path {
	case "GET /api/overview":
		say(200, map[string]any{"up": s.up, "accounts": []any{map[string]int{}, map[string]int{}}, "remote": map[string]any{"hostname": s.hostname}})
	case "GET /api/remote":
		devices := []map[string]string{}
		for _, name := range s.names {
			devices = append(devices, map[string]string{"name": name})
		}
		say(200, map[string]any{"devices": devices})
	case "POST /api/remote/address":
		var ok bool
		if s.hostname, ok = in["hostname"]; !ok {
			s.t.Error("no name")
		}
		say(200, map[string]bool{"ok": true})
	case "POST /api/remote/device-add":
		limit, ok := in["weeklyUsd"]
		if name := in["name"].(string); !ok || slices.Contains(s.names, name) {
			say(409, map[string]string{"error": "taken"})
			return
		} else {
			s.names = append(s.names, name)
		}
		key := "apd-1"
		if limit != nil {
			key = "apd-limited"
		}
		say(200, map[string]string{"key": key})
	case "POST /api/remote/device-remove":
		s.names = slices.DeleteFunc(s.names, func(name string) bool { return name == in["name"] })
		say(200, map[string]bool{"ok": true})
	default:
		say(404, map[string]string{"error": "not found"})
	}
}

func TestOnOffAndErase(t *testing.T) {
	p, m := newPool(t)
	check := func(when string, condition Condition, isOn bool) {
		t.Helper()
		if got := p.State(t.Context(), ""); got != (State{Condition: condition}) || p.IsOn() != isOn {
			t.Errorf("%s: %+v, on %v", when, got, p.IsOn())
		}
	}
	check("at first", Off, false)

	started := errors.New("it does not start")
	m.do = func(string, system.Verb) error { return started }
	if err := p.TurnOn(t.Context()); err != started {
		t.Errorf("a start that fails: %v", err)
	}
	check("after a start that failed", Starting, true) // systemd tries again
	m.do = nil
	m.active, m.restarts = "activating", 1
	check("after it ended by itself", Failed, true)
	m.active, m.restarts = "failed", 0
	check("after it failed", Failed, true)

	if err := p.Erase(t.Context()); err != ErrOn {
		t.Errorf("deleted while it is on: %v", err)
	}
	stuck := errors.New("systemd does not answer")
	m.do = func(string, system.Verb) error { return stuck }
	if err := p.TurnOff(t.Context()); err != stuck || !p.IsOn() {
		t.Errorf("it may still run, and says it is off: %v", err)
	}
	m.do = func(string, system.Verb) error {
		if !p.IsOn() {
			t.Error("says that it is off before the service has ended")
		}
		return nil
	}
	if err := p.TurnOff(t.Context()); err != nil {
		t.Fatal(err)
	}
	m.do = nil
	if err := p.TurnOff(t.Context()); err != nil {
		t.Errorf("twice: %v", err)
	}
	check("turned off", Off, false)

	m.did = nil
	m.do = func(string, system.Verb) error { return errors.New("no room") }
	if err := p.Erase(t.Context()); err == nil || !strings.Contains(err.Error(), "no room") {
		t.Errorf("deleting failed: %v", err)
	}
	m.do = nil
	for range 2 {
		if err := p.Erase(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	check("deleted", Off, false)
	if want := []string{"start " + EraseUnit, "start " + EraseUnit, "start " + EraseUnit}; !slices.Equal(m.did, want) {
		t.Errorf("did %q", m.did)
	}
}

// What the owner does while a backup comes back would be lost, or undone.
func TestNothingChangesDuringARestore(t *testing.T) {
	p, m := newPool(t)
	release := p.Hold()
	for name, change := range map[string]func(context.Context) error{"on": p.TurnOn, "off": p.TurnOff, "erase": p.Erase} {
		if err := change(t.Context()); err != errHeld {
			t.Errorf("%s: %v", name, err)
		}
	}
	if p.IsOn() || len(m.did) != 0 {
		t.Errorf("on %v, did %q", p.IsOn(), m.did)
	}
	for _, on := range []bool{true, false} {
		if err := p.Switch(t.Context(), on); err != nil || p.IsOn() != on {
			t.Errorf("for the restore, %v: %v", on, err)
		}
	}
	release()
	if err := p.TurnOn(t.Context()); err != nil {
		t.Errorf("afterwards: %v", err)
	}
}

// Somebody who has taken over Agent Pool could have a socket of root answer in the place of its own.
func TestOnlyAgentPoolAnswers(t *testing.T) {
	unixtest.Needs(t, "the owner of a connection")
	p, _ := newPool(t)
	for _, socket := range []string{p.page, p.share} {
		listen(t, socket, func(http.ResponseWriter, *http.Request) { t.Error("somebody else was asked") })
	}
	if err := os.WriteFile(p.file(switchFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"daemon", "a user that is not there"} {
		p.user = name
		if got := p.condition(t.Context()); got == Running {
			t.Errorf("%s: runs", name)
		}
		if _, err := p.AddKey(t.Context(), "laptop", nil); err != ErrOff {
			t.Errorf("%s: %v", name, err)
		}
		for what, h := range map[string]http.Handler{"page": p.UI(), "API": p.API()} {
			w := httptest.NewRecorder()
			if h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil)); w.Code < 500 {
				t.Errorf("%s: the %s = %d", name, what, w.Code)
			}
		}
	}
}

// One that runs but is slow is not one that is off.
func TestASlowAnswerIsNotOff(t *testing.T) {
	p, _ := newPool(t)
	p.client.Timeout = 100 * time.Millisecond
	listen(t, p.page, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	if _, err := p.AddKey(t.Context(), "laptop", nil); err == nil || errors.Is(err, ErrOff) || !strings.Contains(err.Error(), "did not answer") {
		t.Errorf("%v", err)
	}
}

// A release can come without Agent Pool, and the download of its program can fail. Then nothing starts it.
func TestNotInstalled(t *testing.T) {
	p, m := newPool(t)
	os.Remove(p.engine)
	if got, err := p.State(t.Context(), ""), p.TurnOn(t.Context()); got.Condition != Incomplete || err != errIncomplete {
		t.Errorf("without its program: %+v, %v", got, err)
	}
	os.Remove(p.code)
	if got, err := p.State(t.Context(), ""), p.TurnOn(t.Context()); got.Condition != Missing || err != errMissing {
		t.Errorf("without its code: %+v, %v", got, err)
	}
	if p.IsOn() || len(m.did) != 0 {
		t.Errorf("on %v, did %q", p.IsOn(), m.did)
	}
}

// Right after the start of the VPS, or when somebody has restarted it, it needs a moment. But not for ever.
func TestStartingEndsInRunningOrFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, m := newPool(t)
		os.WriteFile(p.file(switchFile), nil, 0o600)
		for _, tc := range []struct {
			after time.Duration
			err   error
			want  Condition
		}{{0, nil, Starting}, {0, errors.New("busy"), Starting}, {startsWithin + time.Second, nil, Failed}, {0, errors.New("busy"), Failed}} {
			time.Sleep(tc.after)
			m.err = tc.err
			if got := p.condition(t.Context()); got != tc.want {
				t.Errorf("after %v with %v: %s", tc.after, tc.err, got)
			}
		}
		p.expect()
		if got := p.condition(t.Context()); got != Starting {
			t.Errorf("turned on again: %s", got)
		}
	})
}

func TestRunning(t *testing.T) {
	p, m := newPool(t)
	s := &standIn{t: t, token: "a-b_1", up: true}
	stop := listen(t, p.page, s.ServeHTTP)
	if got := p.State(t.Context(), ""); got != (State{Condition: Off}) {
		t.Errorf("while it is stopping: %+v", got)
	}
	if err := p.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	m.restarts = 3 // some time ago
	for range 2 {
		if got := p.State(t.Context(), "pool.example.com"); got != (State{Running, true, 2, "pool.example.com"}) || p.Accounts(t.Context()) != 2 {
			t.Errorf("%+v", got)
		}
		if s.hostname != "pool.example.com" {
			t.Errorf("it is called %v", s.hostname)
		}
		s.hostname = "old.example.com" // as after an update that went back, or a restored backup
	}
	if s.pages != 1 {
		t.Errorf("asked %d times for the token", s.pages)
	}
	s.token = "another" // it has started again
	if got := p.State(t.Context(), ""); !got.Proxy || s.hostname != nil || s.pages != 2 {
		t.Errorf("%+v, %v, %d pages", got, s.hostname, s.pages)
	}
	stop()
	if got := p.State(t.Context(), ""); got.Condition != Failed || p.Accounts(t.Context()) != 0 {
		t.Errorf("after it ended: %+v", got)
	}
}

func TestKeys(t *testing.T) {
	p, _ := newPool(t)
	if _, err := p.AddKey(t.Context(), "laptop", nil); err != ErrOff {
		t.Errorf("while it is off: %v", err)
	}
	s := &standIn{t: t, token: "x"}
	listen(t, p.page, s.ServeHTTP)
	if key, err := p.AddKey(t.Context(), "laptop", nil); key != "apd-1" || err != nil {
		t.Errorf("%q, %v", key, err)
	}
	if key, err := p.AddKey(t.Context(), "phone", new(2.5)); key != "apd-limited" || err != nil {
		t.Errorf("with a limit: %q, %v", key, err)
	}
	var refused RefusedError
	if key, err := p.AddKey(t.Context(), "phone", nil); key != "" || !errors.As(err, &refused) || refused.Reason != "taken" {
		t.Errorf("a name in use: %q, %v", key, err)
	}
	if names, err := p.Keys(t.Context()); err != nil || !slices.Equal(names, []string{"laptop", "phone"}) {
		t.Errorf("%q, %v", names, err)
	}
	for range 2 {
		if err := p.RemoveKey(t.Context(), "laptop"); err != nil || !slices.Equal(s.names, []string{"phone"}) {
			t.Errorf("%v, left %q", err, s.names)
		}
	}
}

func TestAnswersThatCannotBeRead(t *testing.T) {
	const page = "<script>const TOKEN = 'a-b_1'</script>"
	for _, tc := range []struct {
		page   string
		status int
		answer string
		want   string // part of the error
	}{
		{"<html>", 200, `{"key":"k"}`, "cannot read the page"},
		{page, 200, `{}`, "did not say which key"},
		{page, 200, `not JSON`, "cannot read the answer"},
		{page, 500, `{"key":"k"}`, "said no: error 500"},
		{page, 401, `{"error":"token"}`, "said no: token"}, // and does not ask for ever
		{page, 502, `not JSON`, "said no: error 502"},
	} {
		p, _ := newPool(t)
		listen(t, p.page, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" {
				io.WriteString(w, tc.page)
				return
			}
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.answer)
		})
		key, err := p.AddKey(t.Context(), "laptop", nil)
		if key != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%d %s: %q, %v", tc.status, tc.answer, key, err)
		}
	}
}

// What goes wrong with Agent Pool is told in the events, and somebody who has taken it over writes the text.
func TestErrorsAreShort(t *testing.T) {
	long := strings.Repeat("ü", 1<<19)
	for name, answer := range map[string]func(net.Conn){
		"refused":     func(c net.Conn) { fmt.Fprintf(c, "HTTP/1.1 409 No\r\n\r\n{\"error\":%q}", long) },
		"not an HTTP": func(c net.Conn) { fmt.Fprintf(c, "%s\r\n\r\n", long) },
	} {
		p, _ := newPool(t)
		p.token = "known"
		listener, err := net.Listen("unix", p.page)
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = http.ReadRequest(bufio.NewReader(conn))
			answer(conn)
		}()
		if _, err := p.AddKey(t.Context(), "laptop", nil); err == nil || len(err.Error()) > 500 || !utf8.ValidString(err.Error()) {
			t.Errorf("%s: %d bytes, %.200v", name, len(fmt.Sprint(err)), err)
		}
	}
}

// Requests of devices reach the gateway of Agent Pool as they were sent, because it decides what gets in.
func TestAPIPassesOnWhatWasSent(t *testing.T) {
	p, _ := newPool(t)
	send := func(target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/", strings.NewReader("question"))
		r.URL, _ = url.ParseRequestURI(target) // as a server reads it
		r.RemoteAddr = "10.213.77.3:5000"
		r.Header.Set("Cookie", "vps_session=secret")
		r.Header.Set("X-Api-Key", "apd-x")
		w := httptest.NewRecorder()
		p.API().ServeHTTP(w, r)
		return w
	}
	if w := send("/v1/messages"); w.Code != 503 || !json.Valid(w.Body.Bytes()) {
		t.Errorf("while it is off = %d %s", w.Code, w.Body)
	}
	var got *http.Request
	var body string
	listen(t, p.share, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got, body = r, string(raw)
		w.Header().Set("Set-Cookie", "vps_session=stolen")
		w.WriteHeader(418)
		io.WriteString(w, "answer")
	})
	for _, target := range []string{"/v1/messages?beta=true", "/%74eamclaude/status", "//teamclaude/status", "/v1/../teamclaude/status"} {
		w := send(target)
		if w.Code != 418 || w.Body.String() != "answer" {
			t.Errorf("%s = %d %s", target, w.Code, w.Body)
		}
		if got.RequestURI != target || got.Method != "POST" || got.Header.Get("X-Api-Key") != "apd-x" || body != "question" {
			t.Errorf("the gateway got %s %s with key %q and %q", got.Method, got.RequestURI, got.Header.Get("X-Api-Key"), body)
		}
		if got.Header.Get("Cookie") != "" || w.Header().Get("Set-Cookie") != "" {
			t.Error("the session of the dashboard and Agent Pool are not kept apart")
		}
	}
}

// The tunnel to Cloudflare must lead to the gateway, and never to the page.
func TestSockets(t *testing.T) {
	if ShareSocket != domains.PoolSocket || ShareSocket == PageSocket {
		t.Errorf("the tunnel leads to %s, not to %s", domains.PoolSocket, ShareSocket)
	}
}
