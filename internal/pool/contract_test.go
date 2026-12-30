package pool

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"vps-control/internal/unixtest"
)

// realPool starts what the VPS runs, with the same environment as its unit. The builds work without the folder, so it may
// be missing. On the machine that decides about a release, Node must not be.
func realPool(t *testing.T, config string) *Pool {
	t.Helper()
	server, err := filepath.Abs("../../agent-pool/src/server/server.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if !exists(server) {
		t.Skip("this copy of the repository has no Agent Pool")
	}
	unixtest.Needs(t, "the owners of ports, in /proc")
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("needs Node")
		}
		t.Skip("needs Node")
	}
	p, _ := newPool(t)
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "agent-pool.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	cmd := exec.Command(node, server)
	cmd.WaitDelay = time.Second // its proxy also writes to our pipe, and may live on when the server is killed
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "AP_HOSTED=1", "AP_DATA_DIR=" + data, "TC_PORT=" + strconv.Itoa(port),
		"AP_PAGE_SOCKET=" + p.page, "AP_SHARE_SOCKET=" + p.share, "TEAMCLAUDE_PASTE=1", "AP_TELEGRAM_API=http://127.0.0.1:9"}
	var said strings.Builder
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { cmd.Wait(); close(ended) }()
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM) // it ends the proxy
		select {
		case <-ended:
		case <-time.After(25 * time.Second):
			cmd.Process.Kill()
			<-ended
		}
		if t.Failed() {
			t.Log(said.String())
		}
	})
	if err := p.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	wait(t, "the page", func() bool { return p.State(t.Context(), "").Condition == Running })
	return p
}

func wait(t *testing.T, what string, isThere func() bool) {
	t.Helper()
	for end := time.Now().Add(40 * time.Second); !isThere(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited too long for %s", what)
		}
	}
}

// The dashboard and Agent Pool are written apart from each other, so this has the two of them talk. The accounts are made
// up, and a stand-in takes the place of Anthropic.
func TestContract(t *testing.T) {
	var others atomic.Int32 // requests with an account that are not for a model
	anthropic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			others.Add(1)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"content": []string{}, "by": r.Header.Get("Authorization")})
	}))
	defer anthropic.Close()
	config, err := json.Marshal(map[string]any{
		"autoUpdate": false, "upstream": anthropic.URL, "proxy": map[string]string{"apiKey": "tc-made-up"},
		"accounts": []any{map[string]string{"id": "id-a", "name": "a@example.com", "type": "oauth", "accessToken": "access-a", "refreshToken": "refresh-a"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := realPool(t, string(config))
	wait(t, "the proxy", func() bool { return p.State(t.Context(), "").Proxy })

	const name = "pool.example.com"
	for _, domain := range []string{name, ""} {
		if got := p.State(t.Context(), domain); got != (State{Running, true, 1, domain}) {
			t.Errorf("%+v", got)
		}
		var now struct{ Remote struct{ Hostname *string } }
		if err := p.call(t.Context(), http.MethodGet, "/api/overview", nil, &now); err != nil {
			t.Fatal(err)
		}
		if is := now.Remote.Hostname; (is == nil) != (domain == "") || is != nil && *is != domain {
			t.Errorf("it is called %v, not %q", is, domain)
		}
	}
	if err := p.SetAddress(t.Context(), "not a name"); err == nil || !strings.Contains(err.Error(), "said no: Not a host name") {
		t.Errorf("a bad name: %v", err)
	}

	laptop, err := p.AddKey(t.Context(), "laptop", nil)
	if err != nil || !strings.HasPrefix(laptop, "apd-") {
		t.Fatalf("%q, %v", laptop, err)
	}
	if key, err := p.AddKey(t.Context(), "phone", new(2.5)); err != nil || key == laptop {
		t.Errorf("%q, %v", key, err)
	}
	if _, err := p.AddKey(t.Context(), "laptop", nil); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("a name in use: %v", err)
	}
	if _, err := p.AddKey(t.Context(), "tablet", new(0.0)); err == nil || !strings.Contains(err.Error(), "weekly limit") {
		t.Errorf("no limit at all: %v", err)
	}

	// The way of the devices with vps-connect. The one through Cloudflare ends at the same socket.
	send := func(path, key string) (int, string) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(`{"model":"claude-sonnet-5-5","max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`))
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("X-Api-Key", key)
		}
		w := httptest.NewRecorder()
		p.API().ServeHTTP(w, r)
		body, _ := io.ReadAll(w.Result().Body)
		return w.Code, string(body)
	}
	if status, body := send("/v1/messages", laptop); status != 200 || !strings.Contains(body, "Bearer access-a") {
		t.Errorf("a device = %d %s", status, body)
	}
	for _, tc := range []struct {
		name, path, key string
		want            int
	}{
		{"no key", "/v1/messages", "", 401},
		{"a made-up key", "/v1/messages", "apd-x", 401},
		{"the key of the pool itself", "/v1/messages", "tc-made-up", 401},
		{"a control route", "/teamclaude/status", laptop, 403},
		{"the same in disguise", "/%74eamclaude/status", laptop, 403},
		{"the owner at Anthropic", "/api/oauth/profile", laptop, 404},
		{"the same with an empty part", "//api/oauth/claude_cli/create_api_key", laptop, 400},
		{"the same with one that is escaped", "/%2fapi/oauth/profile", laptop, 400},
		{"the same with dots", "/v1/messages/../../api/oauth/profile", laptop, 400},
		{"the files of the owner", "/v1/files", laptop, 404},
	} {
		if status, body := send(tc.path, tc.key); status != tc.want || !json.Valid([]byte(body)) {
			t.Errorf("%s = %d %s, want %d", tc.name, status, body, tc.want)
		}
	}
	if n := others.Load(); n != 0 {
		t.Errorf("%d requests went to Anthropic that are not for a model", n)
	}
	for range 2 {
		if err := p.RemoveKey(t.Context(), "laptop"); err != nil {
			t.Error(err)
		}
	}
	if status, _ := send("/v1/messages", laptop); status != 401 {
		t.Errorf("a key that was taken back = %d, want 401", status)
	}

	// Its page, as the dashboard passes it on.
	w := httptest.NewRecorder()
	p.UI().ServeHTTP(w, httptest.NewRequest("GET", "http://localhost:8788/", nil))
	if w.Code != 200 || !pageToken.Match(w.Body.Bytes()) || !strings.Contains(w.Body.String(), "data-hosted") {
		t.Errorf("the page = %d %.300s", w.Code, w.Body)
	}
}
