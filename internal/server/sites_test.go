package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"vps-control/internal/accounts"
	"vps-control/internal/sites"
	"vps-control/internal/tunnel"
)

// fakeSites knows blog and shop.
type fakeSites struct{ *fakeMachine }

func (fakeSites) List() []sites.View      { return []sites.View{} }
func (f fakeSites) IsBuilding() bool      { return f.isBuilding }
func (fakeSites) Exists(name string) bool { return name == "blog" || name == "shop" }
func (f fakeSites) Create(_ context.Context, c sites.Config, env map[string]*string) error {
	return f.record("create site", c.Name, c.Repository, len(env))
}
func (f fakeSites) Update(_ context.Context, c sites.Config, _ map[string]*string) error {
	return f.record("update site", c.Name)
}
func (f fakeSites) Delete(_ context.Context, name string) error { return f.record("delete site", name) }
func (f fakeSites) Deploy(_ context.Context, name string) error { return f.record("deploy", name) }
func (f fakeSites) GoTo(name string, deployment int) error {
	return f.record("go to", name, deployment)
}
func (fakeSites) Log(string, int) (string, error) { return "the log", nil }

func TestSites(t *testing.T) {
	f := newLoggedInServer(t)
	f.expect(200, "POST", "/api/sites", `{"name":"blog","repository":"a/b","branch":"main","command":"","output":".","env":{"KEY":"a-secret-value"}}`)
	f.expect(200, "PUT", "/api/sites/blog", `{"name":"shop","repository":"a/b","env":{"KEY":null}}`) // the address counts
	f.expect(200, "POST", "/api/sites/blog/deploy", "")
	f.expect(200, "POST", "/api/sites/blog/live", `{"deployment":3}`)
	f.expect(200, "GET", "/api/sites/blog/log?deployment=3", "")
	f.expect(400, "DELETE", "/api/sites/blog", `{"confirm":"shop"}`)
	f.expect(200, "DELETE", "/api/sites/blog", `{"confirm":"blog"}`)
	f.expect(200, "PUT", "/api/sites/blog/domains/blog.example.com", `{}`)
	f.expect(400, "PUT", "/api/sites/none/domains/blog.example.com", `{}`)
	f.expect(200, "DELETE", "/api/sites/blog/domains/blog.example.com", "")
	want := []string{"create site blog a/b 1\n", "update site blog\n", "deploy blog\n", "go to blog 3\n", "delete site blog\n", "forget statistics site blog\n", "remove domains of {  0 false blog false}\n", "domain {blog.example.com  0 false blog false}\n", "remove domain {blog.example.com  0 false blog false}\n"}
	if got := f.machine.recorded(); !reflect.DeepEqual(got, want) {
		t.Errorf("did %q, want %q", got, want)
	}
	if body := f.expect(200, "GET", "/api/events", ""); strings.Contains(body, "a-secret-value") {
		t.Errorf("the log contains a variable: %s", body)
	}
}

func TestPreviewNeedsAPass(t *testing.T) {
	f := newLoggedInServer(t)
	session := f.cookie()
	send := func(h http.Handler, host, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		method := "GET"
		if strings.HasPrefix(path, "/api/") && strings.HasSuffix(path, "/open") {
			method = "POST"
		}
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
	const blog, shop = "blog." + tunnel.LocalSites, "shop." + tunnel.LocalSites
	// Nothing listens in a test, so the proxy cannot get further than this.
	const isOpen = http.StatusBadGateway

	if w := send(f.handler, f.network.host, "/api/sites/blog/open", session); w.Code != 400 {
		t.Errorf("at an address that shares its cookies with the sites = %d", w.Code)
	}
	open := func() *url.URL {
		t.Helper()
		w := send(f.handler, tunnel.LocalHost, "/api/sites/blog/open", session)
		var got struct{ URL string }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		link, err := url.Parse(got.URL)
		if err != nil || link.Host != blog {
			t.Fatalf("%v, %v", link, err)
		}
		return link
	}
	f.expect(404, "GET", "/api/sites/blog/open", "") // an address that anybody could have the browser open
	if w := send(f.handler, tunnel.LocalHost, "/api/sites/none/open", session); w.Code != 400 {
		t.Errorf("an unknown site = %d", w.Code)
	}
	link := open()
	if w := send(f.sites.Previews, shop, link.RequestURI()); w.Code != 401 {
		t.Errorf("the link opens another site: %d", w.Code)
	}
	w := send(f.sites.Previews, blog, link.RequestURI())
	if w.Code != 303 || w.Header().Get("Location") != "/" || len(w.Result().Cookies()) != 1 {
		t.Fatalf("%d, %v", w.Code, w.Header())
	}
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.Domain != "" || cookie.Value == session.Value || cookie.Value == link.Query().Get("pass") {
		t.Errorf("cookie %v", cookie)
	}
	asPass := &http.Cookie{Name: previewCookie, Value: open().Query().Get("pass")}
	for name, tc := range map[string]struct {
		host, path string
		cookie     *http.Cookie
		want       int
	}{
		"with the pass":         {blog, "/", cookie, isOpen},
		"another site":          {shop, "/", cookie, 401},
		"no pass":               {blog, "/", &http.Cookie{Name: "x", Value: "y"}, 401},
		"the dashboard session": {blog, "/", session, 401},
		"the link again":        {blog, link.RequestURI(), session, 401},
		"a link as a cookie":    {blog, "/", asPass, 401},
		"no site":               {tunnel.LocalSites, "/", cookie, 403},
		"unknown site":          {"none." + tunnel.LocalSites, "/", cookie, 403},
		"other host":            {"blog.evil.example", "/", cookie, 403},
	} {
		if w := send(f.sites.Previews, tc.host, tc.path, tc.cookie); w.Code != tc.want {
			t.Errorf("%s = %d %s, want %d", name, w.Code, w.Body, tc.want)
		}
	}
	f.network.callers["10.213.77.9:1"] = tunnel.Caller{Device: "ipad", Person: accounts.Owner}
	r := httptest.NewRequest("GET", "/", nil)
	r.Host, r.RemoteAddr = blog, "10.213.77.9:1"
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	f.sites.Previews.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Errorf("on another device = %d", w.Code)
	}
	// The pass is no good for the dashboard, and ends with the session.
	if w := send(f.handler, tunnel.LocalHost, "/api/sites", &http.Cookie{Name: cookieName, Value: cookie.Value}); w.Code != 401 {
		t.Errorf("the dashboard = %d", w.Code)
	}
	f.network.agent = true
	if w := send(f.sites.Previews, blog, "/", cookie); w.Code != 403 {
		t.Errorf("the agent = %d", w.Code)
	}
	f.network.agent = false
	f.expect(200, "POST", "/api/logout", "")
	if w := send(f.sites.Previews, blog, "/", cookie); w.Code != 401 {
		t.Errorf("after signing out = %d", w.Code)
	}
}
