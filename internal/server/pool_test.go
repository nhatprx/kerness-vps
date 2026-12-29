package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/pool"
	"vps-control/internal/poolsetup"
	"vps-control/internal/tunnel"
)

type fakePool struct{ streaming chan struct{} }

func (fakePool) AddKey(_ context.Context, name string) (string, error) {
	if name == "" {
		return "", pool.RefusedError{Reason: "no name"}
	}
	return "key of " + name, nil
}
func (fakePool) FinishCodex(_ context.Context, address string) error {
	if address == "" {
		return pool.ErrBadAddress
	}
	return nil
}
func (fakePool) API() http.Handler { return text("the API") }

// UI never ends for /stream, until the request is cancelled.
func (p fakePool) UI() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stream" {
			close(p.streaming)
			<-r.Context().Done()
			return
		}
		io.WriteString(w, "the page of the pool")
	})
}

type fakeSetup struct{ *fakeMachine }

func (f fakeSetup) State(context.Context) poolsetup.State {
	return poolsetup.State{Condition: poolsetup.Running, Step: f.poolStep}
}
func (f fakeSetup) Install(repository string) error {
	if repository == "busy/busy" {
		return poolsetup.ErrBusy
	}
	return errors.Join(deploykey.Check(repository), f.record("install", repository))
}
func (f fakeSetup) Check(_ context.Context, repository string) error {
	return f.record("check", repository)
}
func (f fakeSetup) Remove(withAccounts bool) error { return f.record("remove", withAccounts) }

func TestPoolSetup(t *testing.T) {
	f := newLoggedInServer(t)
	if got := f.expect(200, "GET", "/api/pool", ""); !strings.Contains(got, `"condition":"running"`) {
		t.Errorf("got %s", got)
	}
	f.expect(400, "POST", "/api/pool/install", `{"repository":"-x"}`)
	f.expect(400, "POST", "/api/pool/install", `{"repository":"a/b","version":"v1.0.0"}`)
	f.expect(409, "POST", "/api/pool/install", `{"repository":"busy/busy"}`)
	f.machine.actions = nil
	f.expect(400, "POST", "/api/pool/remove", `{}`)
	f.expect(200, "POST", "/api/pool/install", `{"repository":"a/b"}`)
	f.expect(200, "POST", "/api/pool/check", `{"repository":"a/b"}`)
	f.expect(200, "POST", "/api/pool/remove", `{"deleteAccounts":false}`)
	if got := strings.Join(f.machine.recorded(), ""); got != "install a/b\ncheck a/b\nremove false\n" {
		t.Errorf("got %q", got)
	}
}

func text(s string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, s) })
}

func TestPoolPageNeedsTheSessionOfTheDashboard(t *testing.T) {
	f := newLoggedInServer(t)
	cookie := f.client.Jar.Cookies(f.request("GET", "/", "").URL)[0]
	send := func(change func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/run", nil)
		r.Host = tunnel.LocalPool
		r.AddCookie(cookie)
		change(r)
		w := httptest.NewRecorder()
		f.sites.PoolUI.ServeHTTP(w, r)
		return w
	}
	w := send(func(*http.Request) {})
	if w.Code != 200 || w.Body.String() != "the page of the pool" {
		t.Errorf("signed in = %d %s", w.Code, w.Body)
	}
	if policy := w.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "frame-ancestors http://"+tunnel.LocalHost+" ") {
		t.Errorf("others may frame the page: %q", policy)
	}
	for name, tc := range map[string]struct {
		want   int
		change func(*http.Request)
	}{
		"no session":    {401, func(r *http.Request) { r.Header.Del("Cookie") }},
		"other host":    {403, func(r *http.Request) { r.Host = "evil.example" }},
		"the dashboard": {403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }},
		"other site":    {403, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }},
	} {
		if w := send(tc.change); w.Code != tc.want {
			t.Errorf("%s = %d, want %d", name, w.Code, tc.want)
		}
	}

	ended := make(chan struct{})
	go func() {
		defer close(ended)
		send(func(r *http.Request) { r.Method, r.URL.Path = "GET", "/stream" })
	}()
	<-f.pool.streaming
	f.expect(200, "POST", "/api/logout", "")
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Error("a live output is still open after logout")
	}
}

func TestPoolIsForDevicesOnly(t *testing.T) {
	f := newLoggedInServer(t)
	status := func(h http.Handler) int {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = tunnel.LocalPool
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := status(f.sites.PoolAPI); got != 200 {
		t.Errorf("a device = %d, want 200", got)
	}
	f.network.agent = true
	if ui, api := status(f.sites.PoolUI), status(f.sites.PoolAPI); ui != 403 || api != 403 {
		t.Errorf("the agent = %d and %d, want 403", ui, api)
	}
	f.network.agent, f.network.refuse = false, tunnel.ErrNoDevice
	if ui, api := status(f.sites.PoolUI), status(f.sites.PoolAPI); ui != 403 || api != 403 {
		t.Errorf("a stranger = %d and %d, want 403", ui, api)
	}
}

func TestPoolKeyIsNotLogged(t *testing.T) {
	f := newLoggedInServer(t)
	if got := f.expect(200, "POST", "/api/pool/keys", `{"name":"laptop"}`); !strings.Contains(got, "key of laptop") {
		t.Errorf("got %s", got)
	}
	if got := f.expect(200, "GET", "/api/events", ""); !strings.Contains(got, "laptop") || strings.Contains(got, "key of") {
		t.Errorf("events: %s", got)
	}
	f.expect(400, "POST", "/api/pool/keys", `{"name":""}`)
	f.expect(400, "POST", "/api/pool/codex", `{"address":""}`)
	f.expect(200, "POST", "/api/pool/codex", `{"address":"x"}`)
}
