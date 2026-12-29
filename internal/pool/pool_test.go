package pool

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func fake(t *testing.T, handle http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(handle)
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// closed is an address where nobody listens.
func closed(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(nil)
	defer srv.Close()
	return srv.Listener.Addr().String()
}

func TestAPINeedsAKeyAndHidesTheMachine(t *testing.T) {
	var got *http.Request
	api := New(closed(t), fake(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Header().Set("Set-Cookie", "vps_session=stolen")
		io.WriteString(w, "answer")
	})).API()
	send := func(target, key string) *httptest.ResponseRecorder {
		got = nil
		r := httptest.NewRequest("POST", "/", strings.NewReader("question"))
		r.URL, _ = url.ParseRequestURI(target) // as a server reads it
		r.RemoteAddr = "10.213.77.3:5000"
		r.Header.Set("Cookie", "vps_session=secret")
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("Connection", "X-Forwarded-For")
		if key != "" {
			r.Header.Set("X-Api-Key", key)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		return w
	}
	if w := send("/v1/messages", ""); w.Code != 401 || got != nil {
		t.Errorf("without a key = %d, reached the proxy: %v", w.Code, got != nil)
	}
	for _, path := range []string{"/teamclaude/status", "/TeamRouter/reload", "/%74eamclaude/status", "//teamclaude/status", "/v1/../teamclaude/status", "/teamclaude"} {
		if w := send(path, "apd-x"); w.Code != 403 || got != nil {
			t.Errorf("%s = %d, reached the proxy: %v", path, w.Code, got != nil)
		}
	}
	w := send("/v1/messages?beta=true", "apd-x")
	if w.Code != 200 || w.Body.String() != "answer" || got == nil {
		t.Fatalf("with a key = %d %s", w.Code, w.Body)
	}
	if got.RequestURI != "/v1/messages?beta=true" || got.Header.Get("X-Api-Key") != "apd-x" || !strings.HasPrefix(got.Host, "127.0.0.1:") {
		t.Errorf("the proxy got %s for %s with key %q", got.RequestURI, got.Host, got.Header.Get("X-Api-Key"))
	}
	if from := got.Header.Get("X-Forwarded-For"); from != "10.213.77.3" {
		t.Errorf("X-Forwarded-For = %q: the proxy would not ask for a key", from)
	}
	if got.Header.Get("Cookie") != "" || w.Header().Get("Set-Cookie") != "" {
		t.Error("the session of the dashboard and Agent Pool are not kept apart")
	}

	api = New(closed(t), closed(t)).API()
	if w := send("/v1/messages", "apd-x"); w.Code != 503 || !json.Valid(w.Body.Bytes()) {
		t.Errorf("while the proxy is off = %d %s", w.Code, w.Body)
	}
}

func TestAddKey(t *testing.T) {
	p := New(fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			io.WriteString(w, "<script>\nconst TOKEN = 'abc_-1';\n</script>")
			return
		}
		var in struct{ Name string }
		json.NewDecoder(r.Body).Decode(&in)
		switch {
		case r.URL.Path != "/api/remote/device-add" || r.Header.Get("X-Ui-Token") != "abc_-1":
			w.WriteHeader(401)
		case in.Name == "taken":
			w.WriteHeader(409)
			io.WriteString(w, `{"error":"exists"}`)
		default:
			io.WriteString(w, `{"name":"laptop","key":"apd-1"}`)
		}
	}), "")
	if key, err := p.AddKey(t.Context(), "laptop"); key != "apd-1" || err != nil {
		t.Errorf("AddKey = %q, %v", key, err)
	}
	var refused RefusedError
	if key, err := p.AddKey(t.Context(), "taken"); key != "" || !errors.As(err, &refused) || refused.Reason != "exists" {
		t.Errorf("a name in use = %q, %v", key, err)
	}
	off := New(closed(t), "")
	if _, err := off.AddKey(t.Context(), "laptop"); err != ErrOff || off.Running(t.Context()) || !p.Running(t.Context()) {
		t.Errorf("while it is off: %v", err)
	}
}

func TestFinishCodex(t *testing.T) {
	p := New("", "")
	p.codex = fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != codexPath || r.FormValue("state") != "s" || r.FormValue("code") != "secret" {
			w.WriteHeader(400)
		}
	})
	for address, want := range map[string]error{
		" http://localhost:1455/auth/callback?code=secret&state=s\n": nil,
		"localhost:1455/auth/callback?code=secret&state=s":           nil,
		"http://localhost:1455/auth/callback?code=secret&state=old":  ErrOldAddress,
		"http://localhost:1455/auth/callback?code=secret":            ErrBadAddress,
		"http://localhost:1455/other?code=secret&state=s":            ErrBadAddress,
		"https://auth.openai.com/oauth/authorize?state=s":            ErrBadAddress,
		"http://10.0.0.1:1455/auth/callback?code=secret&state=s":     ErrBadAddress,
		"secret": ErrBadAddress,
		"":       ErrBadAddress,
	} {
		if err := p.FinishCodex(t.Context(), address); err != want {
			t.Errorf("FinishCodex(%q) = %v, want %v", address, err, want)
		}
	}
	p.codex = closed(t)
	if err := p.FinishCodex(t.Context(), "localhost:1455/auth/callback?code=secret&state=s"); err != ErrNoSignIn {
		t.Errorf("with no sign-in waiting: %v", err)
	}
}
