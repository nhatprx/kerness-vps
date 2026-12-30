package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// standIn is a dashboard with the routes that a removal needs. What it was asked for is in did.
type standIn struct {
	hasKey  bool // as since version 1.0.0
	isOld   bool // before there was a way to disconnect
	isBusy  bool // locked after too many wrong passwords
	left    string
	problem string // of disconnect
	did     []string
}

const rightPassword = "right password"

func (s *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, text string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": text})
	}
	if r.Host != tunnel.LocalHost || r.Method != http.MethodPost {
		fail(http.StatusForbidden, "a strange request")
		return
	}
	switch r.URL.Path {
	case "/api/login":
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.did = append(s.did, "login")
		switch {
		case s.isBusy:
			fail(http.StatusTooManyRequests, "Too many wrong passwords. Try again later")
		case len(in) != 1 || in["password"] != rightPassword:
			fail(http.StatusUnauthorized, "Wrong password")
		default:
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "abc", HttpOnly: true})
			answer := map[string]any{"ok": true}
			if s.hasKey {
				answer = map[string]any{"key": "second"}
			}
			_ = json.NewEncoder(w).Encode(answer)
		}
	case "/api/cloudflare/disconnect":
		cookie, err := r.Cookie("session")
		if err != nil || cookie.Value != "abc" || s.hasKey != (r.Header.Get("X-Vps-Key") == "second") {
			fail(http.StatusUnauthorized, "Not signed in")
			return
		}
		if s.isOld {
			http.NotFound(w, r)
			return
		}
		var in map[string]bool
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.did = append(s.did, fmt.Sprint("disconnect ", in["removeDomains"], " ", in["removeAddress"]))
		if s.problem != "" {
			fail(http.StatusBadGateway, s.problem)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"left": s.left})
	default:
		http.NotFound(w, r)
	}
}

// connectionTo leads to handler, whatever address is asked for, like the tunnel.
func connectionTo(t *testing.T, handler http.Handler) connection {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return connection{&http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}}, func() {}}
}

// reachable has one VPS that can be asked, or not.
type reachable struct {
	*computerOf
	conn    connection
	problem error
	wentOn  bool // VPS Connect was started again
}

func (r *reachable) reach(_ context.Context, _ vps, atStop func(func())) (connection, error) {
	atStop(func() { r.wentOn = true })
	return r.conn, r.problem
}

func TestLeaveCloudflare(t *testing.T) {
	const askedToGoOn = "did not take back what it has at Cloudflare"
	stop, goOn := exchange{askedToGoOn, "\n"}, exchange{askedToGoOn, "2\n"}
	for _, tc := range []struct {
		name      string
		vps       standIn
		reach     error
		isQuiet   bool
		passwords []string
		answer    exchange
		stops     bool
		did       string
		says      string
	}{
		{name: "the right password", passwords: []string{rightPassword}, did: "login|disconnect true true", says: "the connection of vps are gone there"},
		{name: "with a second key", vps: standIn{hasKey: true}, passwords: []string{rightPassword}, did: "login|disconnect true true", says: "the connection of vps are gone there"},
		{name: "wrong once", passwords: []string{"no", rightPassword}, did: "login|login|disconnect true true", says: "are gone there"},
		{name: "wrong three times, stop", passwords: []string{"a", "b", "c"}, answer: stop, stops: true, did: "login|login|login", says: "Wrong password"},
		{name: "wrong three times, go on", passwords: []string{"a", "b", "c"}, answer: goOn, did: "login|login|login", says: "If vps had domains there, they stay"},
		{name: "locked", vps: standIn{isBusy: true}, passwords: []string{"a"}, answer: stop, stops: true, did: "login", says: "Try again later"},
		{name: "skipped", passwords: []string{""}, says: "If vps had domains there, they stay"},
		{name: "skipped after a wrong one", passwords: []string{"a", ""}, did: "login", says: "they stay"},
		{name: "off, stop", reach: tunnel.ErrNoAnswer, answer: stop, stops: true, says: "Perhaps it is off"},
		{name: "off, go on", reach: tunnel.ErrNoAnswer, answer: goOn, says: "they stay"},
		{name: "no key", reach: errNoKey, says: "they stay"},
		{name: "without questions", isQuiet: true, says: "they stay"},
		{name: "an old version", vps: standIn{isOld: true}, passwords: []string{rightPassword}, answer: goOn, did: "login", says: "has an old version"},
		{name: "something is left", vps: standIn{left: "The API token still exists."}, passwords: []string{rightPassword}, did: "login|disconnect true true", says: "left of vps. The API token still exists."},
		{name: "the disk of the VPS is full", vps: standIn{problem: "no space"}, passwords: []string{rightPassword}, answer: stop, stops: true, did: "login|disconnect true true", says: "no space"},
	} {
		for _, command := range []string{"uninstall", "delete"} {
			if tc.isQuiet && command == "delete" {
				continue // it always asks
			}
			t.Run(tc.name+", "+command, func(t *testing.T) {
				t.Parallel()
				v := vps{Name: "vps", ID: "1", Folder: filepath.Join("x", "vps")}
				c := &reachable{computerOf: &computerOf{there: []string{"vps", "Task", "Apps"}, vpss: []vps{v}}, problem: tc.reach}
				s := tc.vps
				if tc.reach == nil {
					c.conn = connectionTo(t, &s)
				}
				talks := []exchange{{agree, "delete\n"}}
				if tc.answer.sees != "" {
					talks = append(talks, tc.answer)
				}
				if command == "delete" && !tc.stops {
					talks = append(talks, exchange{"last VPS", "\n"})
				}
				screen, shown := talk(t, talks...)
				a := appOn(c, screen)
				passwords := tc.passwords
				a.askPassword = func() (string, error) {
					if len(passwords) == 0 {
						return "", errors.New("asked too often")
					}
					next := passwords[0]
					passwords = passwords[1:]
					return next, nil
				}
				args := []string{command}
				if tc.isQuiet {
					args = append(args, "--yes")
				}
				code, err := a.run(t.Context(), args)
				text := strings.Join(strings.Fields(shown()), " ")
				if !strings.Contains(text, tc.says) || len(passwords) > 0 || strings.Join(s.did, "|") != tc.did {
					t.Errorf("did %q, %d passwords left\n%s", s.did, len(passwords), shown())
				}
				if strings.Contains(shown(), rightPassword) {
					t.Error("the password is on the screen")
				}
				isDeleted := len(c.there) < 3
				if tc.stops {
					wantError(t, err, "Nothing was deleted")
					if code != exitFailed || isDeleted || !c.wentOn {
						t.Errorf("%d, left %q, VPS Connect goes on: %v", code, c.there, c.wentOn)
					}
					return
				}
				want := map[string]int{"uninstall": exitGone, "delete": exitDone}[command]
				if code != want || err != nil || !isDeleted || c.wentOn {
					t.Errorf("%d, %v, left %q, VPS Connect goes on: %v\n%s", code, err, c.there, c.wentOn, shown())
				}
			})
		}
	}
}

// Somebody can stop at every question. Then all of it is as before, also at Cloudflare and with the connection.
func TestStopBeforeARemoval(t *testing.T) {
	for _, command := range []string{"uninstall", "delete"} {
		s := &standIn{}
		c := &reachable{computerOf: &computerOf{there: []string{"vps", "Apps"}, vpss: []vps{{Name: "vps", ID: "1"}}}, conn: connectionTo(t, s)}
		window, _ := talk(t, exchange{agree, "delete\n"})
		a := appOn(c, window)
		a.askPassword = func() (string, error) { return "", terminal.ErrStopped }
		if code, err := a.run(t.Context(), []string{command}); code != exitInterrupted || err != nil || !c.wentOn || len(c.there) != 2 || len(s.did) > 0 {
			t.Errorf("%s: %d, %v, left %q, did %q, VPS Connect goes on: %v", command, code, err, c.there, s.did, c.wentOn)
		}
	}
	s := &standIn{}
	c := &reachable{computerOf: &computerOf{there: []string{"vps", "Apps"}, vpss: []vps{{Name: "vps", ID: "1"}}, problem: terminal.ErrStopped}, conn: connectionTo(t, s)}
	window, _ := talk(t, exchange{agree, "delete\n"})
	a := appOn(c, window)
	a.askPassword = func() (string, error) { return rightPassword, nil }
	if code, err := a.run(t.Context(), []string{"uninstall"}); code != exitInterrupted || err != nil || len(c.there) != 2 || len(s.did) > 0 {
		t.Errorf("at a question about settings: %d, %v, left %q, did %q", code, err, c.there, s.did)
	}
}

// Ctrl+C comes at any moment, in another goroutine.
func TestUndo(t *testing.T) {
	var u undo
	var did string
	put := func(name string) func() { return func() { did += name } }
	u.add(put("a"))
	u.forget()
	u.add(put("b"))
	u.add(put("c"))
	u.run()
	u.run()
	u.add(put("d"))
	u.stop()
	if did != "cbd" {
		t.Errorf("did %q", did)
	}
	began := make(chan struct{})
	go func() { u.forget(); close(began) }()
	select {
	case <-began:
		t.Error("a removal begins while the program ends")
	case <-time.After(50 * time.Millisecond):
	}
	u.lock.Unlock()
	<-began
}

// The first one has taken back its domains already when somebody stops at the second one.
func TestStopAtTheSecondVPS(t *testing.T) {
	c := &reachable{computerOf: &computerOf{}, conn: connectionTo(t, &standIn{})}
	s, shown := talk(t)
	a := appOn(c, s)
	passwords := []string{rightPassword}
	a.askPassword = func() (string, error) {
		if len(passwords) == 0 {
			return "", terminal.ErrStopped
		}
		passwords = nil
		return rightPassword, nil
	}
	_, err := a.leaveCloudflare(t.Context(), false, vps{Name: "one", ID: "1"}, vps{Name: "two", ID: "2"})
	if !errors.Is(err, terminal.ErrStopped) || !c.wentOn || !strings.Contains(shown(), "the domains and the tunnel of one are gone already") {
		t.Errorf("%v, VPS Connect goes on: %v\n%s", err, c.wentOn, shown())
	}
}

// A real Ctrl+C does not wait for the question to end: another goroutine runs undo.stop, and then the program is gone.
func TestCtrlCAtTheSecondVPS(t *testing.T) {
	c := &reachable{computerOf: &computerOf{}, conn: connectionTo(t, &standIn{})}
	s, shown := talk(t)
	a := appOn(c, s)
	asked := 0
	a.askPassword = func() (string, error) {
		if asked++; asked == 1 {
			return rightPassword, nil
		}
		a.undo.stop()
		if text := "the domains and the tunnel of one are gone already"; !strings.Contains(shown(), text) || !c.wentOn {
			t.Errorf("this is all that somebody sees:\n%s", shown())
		}
		a.undo.lock.Unlock() // in reality the program has ended here
		return "", terminal.ErrStopped
	}
	_, err := a.leaveCloudflare(t.Context(), false, vps{Name: "one", ID: "1"}, vps{Name: "two", ID: "2"})
	if !errors.Is(err, terminal.ErrStopped) || strings.Count(shown(), "are gone already") != 1 {
		t.Errorf("%v\n%s", err, shown())
	}
}

// Each VPS has its own domains, and one that says stop leaves all of them there.
func TestLeaveCloudflareWithSeveral(t *testing.T) {
	c := &reachable{computerOf: &computerOf{}, problem: tunnel.ErrNoAnswer}
	s, _ := talk(t, exchange{"did not take back", "2\n"}, exchange{"did not take back", "2\n"})
	rows, err := appOn(c, s).leaveCloudflare(t.Context(), false, vps{Name: "one", ID: "1"}, vps{Name: "files"}, vps{Name: "two", ID: "2"})
	if err != nil || len(rows) != 2 || !strings.Contains(rows[0].Text, "one") || !strings.Contains(rows[1].Text, "two") {
		t.Errorf("%+v, %v", rows, err)
	}
}

func TestDashboardThatIsStrange(t *testing.T) {
	for text, want := range map[string]string{"<html>": "does not understand", `{"key":5}`: "does not understand"} {
		d := dashboard{conn: connectionTo(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, text) }))}
		wantError(t, d.signIn(t.Context(), "x"), want)
	}
	d := dashboard{conn: connectionTo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusTemporaryRedirect)
	}))}
	wantError(t, d.signIn(t.Context(), "x"), "answered with 307") // the password goes nowhere else
	d = dashboard{conn: connectionTo(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))}
	wantError(t, d.signIn(t.Context(), "x"), "connection to the VPS broke")
}
