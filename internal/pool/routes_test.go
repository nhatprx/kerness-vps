package pool

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestIsControl(t *testing.T) {
	for route, want := range map[string]bool{
		"/teamclaude": true, "/teamclaude/status": true, "/teamrouter/x": true, "/TeamClaude/x": true, "//teamclaude": true,
		"/./teamclaude": true, "/v1/../teamclaude/x": true, "/v1/..//TEAMROUTER": true, "/teamclaude/": true,
		"/": false, "": false, "/v1/messages": false, "/teamclaude-x": false, "/v1/teamclaude": false, "/teamclaude/../v1": false,
	} {
		if got := isControl(route); got != want {
			t.Errorf("isControl(%q) = %v, want %v", route, got, want)
		}
	}
}

// Extra slashes, dot segments and capitals must not get a control route past the check.
func FuzzIsControl(f *testing.F) {
	for _, seed := range []string{"status", "", "a/b", "é"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, rest string) {
		if slices.Contains(strings.Split(rest, "/"), "..") {
			return // that leads elsewhere
		}
		for _, prefix := range []string{"/teamclaude/", "//TEAMCLAUDE/", "/./teamrouter/", "/v1/../TeamRouter//"} {
			if !isControl(prefix + rest) {
				t.Errorf("isControl(%q) = false", prefix+rest)
			}
		}
	})
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// signIn is a Pool whose Codex sign-in answers with status, and notes what it was asked.
func signIn(status int, asked *[]*http.Request) *Pool {
	p := New(UIAddress, APIAddress)
	p.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		*asked = append(*asked, r)
		if status == 0 {
			return nil, errors.New("nobody listens")
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	return p
}

func TestCodexAddresses(t *testing.T) {
	const good = "http://localhost:1455/auth/callback?code=c&state=s"
	for _, tc := range []struct {
		address string
		status  int
		want    error
	}{
		{good, 200, nil},
		{"  " + good + " \n", 200, nil},
		{"localhost:1455/auth/callback?state=s", 200, nil},
		{good, 400, ErrOldAddress},
		{good, 0, ErrNoSignIn},
		{"http://localhost:1455/auth/callback?code=c", 200, ErrBadAddress},
		{"http://localhost:1456/auth/callback?state=s", 200, ErrBadAddress},
		{"http://127.0.0.1:1455/auth/callback?state=s", 200, ErrBadAddress},
		{"http://localhost:1455@evil.example/auth/callback?state=s", 200, ErrBadAddress},
		{"http://localhost:1455/auth/callback/x?state=s", 200, ErrBadAddress},
		{"http://localhost:1455/?state=s", 200, ErrBadAddress},
		{"", 200, ErrBadAddress},
		{"http://%zz", 200, ErrBadAddress},
	} {
		var asked []*http.Request
		err := signIn(tc.status, &asked).FinishCodex(t.Context(), tc.address)
		if err != tc.want {
			t.Errorf("%q with %d: %v, want %v", tc.address, tc.status, err, tc.want)
		}
		if (len(asked) > 0) != (tc.want != ErrBadAddress) {
			t.Errorf("%q: %d requests", tc.address, len(asked))
		}
	}
}

// The address is pasted by a person. It may only ever reach the sign-in of Codex, and no error may quote it.
func FuzzCodexAddress(f *testing.F) {
	for _, seed := range []string{
		"http://localhost:1455/auth/callback?code=c&state=s", "localhost:1455/auth/callback?state=%0d%0a",
		"http://localhost:1455/auth%2Fcallback?state=#x", "https://a@localhost:1455/auth/callback?state=1;2",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, address string) {
		var asked []*http.Request
		err := signIn(200, &asked).FinishCodex(t.Context(), address)
		if err != nil && err != ErrBadAddress {
			t.Errorf("%q: %v", address, err)
		}
		for _, r := range asked {
			if r.Method != http.MethodGet || r.URL.Scheme != "http" || r.URL.Host != codexAddress || r.URL.Path != codexPath || r.URL.User != nil {
				t.Errorf("%q led to %s %s", address, r.Method, r.URL)
			}
		}
	})
}

func TestAddKeyRefusals(t *testing.T) {
	const page = "<script>const TOKEN = 'a-b_1'</script>"
	for _, tc := range []struct {
		page   string
		status int
		answer string
		want   string // part of the error
	}{
		{"<html>", 200, `{"key":"k"}`, "cannot read the page"},
		{page, 200, `{"error":"name taken"}`, "said no: name taken"},
		{page, 200, `{}`, "said no: error 200"},
		{page, 500, `{"key":"k"}`, "said no: error 500"},
		{page, 502, `not JSON`, "said no: error 502"},
	} {
		p := New(UIAddress, APIAddress)
		p.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			status, body := 200, tc.page
			if r.Method == http.MethodPost {
				status, body = tc.status, tc.answer
				if r.Header.Get("X-Ui-Token") != "a-b_1" {
					t.Errorf("token %q", r.Header.Get("X-Ui-Token"))
				}
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		key, err := p.AddKey(t.Context(), "laptop")
		if key != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%d %s: %q, %v", tc.status, tc.answer, key, err)
		}
	}
}
