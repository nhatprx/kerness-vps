package server

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/tunnel"
)

// The owner sees a port of a project without a domain, with a pass that is good for nothing else.
func TestViewOfAProject(t *testing.T) {
	f := newLoggedInServer(t)
	session := f.cookie()
	send := func(h http.Handler, method, host, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Host = host
		r.Header.Set(keyHeader, f.key)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const shop, isOpen = "3000-shop." + tunnel.LocalSites, http.StatusBadGateway // nothing listens in a test
	if w := send(f.handler, "POST", f.network.host, "/api/projects/shop/open/3000", session); w.Code != 400 {
		t.Errorf("at an address without *.localhost = %d", w.Code)
	}
	for _, port := range []string{"x", "+3000", "03000"} {
		if w := send(f.handler, "POST", tunnel.LocalHost, "/api/projects/shop/open/"+port, session); w.Code != 400 {
			t.Errorf("port %s = %d", port, w.Code)
		}
	}
	w := send(f.handler, "POST", tunnel.LocalHost, "/api/projects/shop/open/3000", session)
	var got struct{ URL string }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	link, err := url.Parse(got.URL)
	if err != nil || link.Host != shop || !slices.Contains(f.machine.recorded(), "view shop 3000\n") {
		t.Fatalf("%v, %v, %q", link, err, f.machine.recorded())
	}
	w = send(f.sites.Previews, "GET", shop, link.RequestURI())
	if w.Code != 303 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("%d, %v", w.Code, w.Header())
	}
	pass := w.Result().Cookies()[0]
	for host, want := range map[string]int{
		shop: isOpen, "3001-shop." + tunnel.LocalSites: 401, "3000-blog." + tunnel.LocalSites: 401, "blog." + tunnel.LocalSites: 401,
		"03000-shop." + tunnel.LocalSites: 403, "99999-shop." + tunnel.LocalSites: 403, "3000-." + tunnel.LocalSites: 403, "3000-shop.evil.example": 403,
	} {
		if w := send(f.sites.Previews, "GET", host, "/", pass); w.Code != want {
			t.Errorf("%s = %d %s, want %d", host, w.Code, w.Body, want)
		}
	}
	f.expect(200, "POST", "/api/logout", "")
	if w := send(f.sites.Previews, "GET", shop, "/", pass); w.Code != 401 {
		t.Errorf("after signing out = %d", w.Code)
	}
}

// An app gets its own cookies and streams its answers, but never sees or changes the pass.
func TestViewKeepsThePass(t *testing.T) {
	dir, err := os.MkdirTemp("", "v")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	app := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "own=2")
		w.Header().Add("Set-Cookie", " "+previewCookie+"=stolen")
		_, _ = io.WriteString(w, r.Host+" "+r.Header.Get("Cookie")+" "+r.Header.Get("X-Forwarded-Proto"))
	}))
	app.Listener.Close()
	if app.Listener, err = net.Listen("unix", socket); err != nil {
		t.Fatal(err)
	}
	app.Start()
	defer app.Close()
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "3000-shop." + tunnel.LocalSites
	r.Header.Set("Cookie", "own=1; "+previewCookie+"=secret; other=3")
	w := httptest.NewRecorder()
	viewOn(socket, "").ServeHTTP(w, r)
	if got := strings.TrimSpace(w.Body.String()); got != r.Host+" own=1; other=3" {
		t.Errorf("the app got %q", got)
	}
	if got := w.Header().Values("Set-Cookie"); !slices.Equal(got, []string{"own=2"}) {
		t.Errorf("the browser gets %q", got)
	}
}
