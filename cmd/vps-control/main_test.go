package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/backups"
	"vps-control/internal/cloudflare"
	"vps-control/internal/config"
	"vps-control/internal/domains"
	"vps-control/internal/dyndns"
	"vps-control/internal/pool"
	"vps-control/internal/project"
	"vps-control/internal/server"
	"vps-control/internal/store"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// answer types this for the programs that ask.
func answer(t *testing.T, typed string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "in"), []byte(typed), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err1 := os.Open(filepath.Join(dir, "in"))
	out, err2 := os.Create(filepath.Join(dir, "out"))
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	stdin, stdout, stderr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = in, out, out
	t.Cleanup(func() { os.Stdin, os.Stdout, os.Stderr = stdin, stdout, stderr; in.Close(); out.Close() })
}

func TestSetup(t *testing.T) {
	const password, other = "long enough", "another password"
	dir := filepath.Join(t.TempDir(), "data")
	file := filepath.Join(dir, firstKey)
	check := func(step, password, endpoint string) *tunnel.State {
		t.Helper()
		cfg, err := config.Load(dir)
		if err != nil || !config.VerifyPassword(password, cfg.PasswordHash) {
			t.Errorf("%s: the password is wrong: %v", step, err)
		}
		state, err := tunnel.LoadState(dir)
		if err != nil {
			t.Fatal(err)
		}
		if state.Endpoint != endpoint || len(state.Peers) != 1 || !state.HasDeviceOf(accounts.Owner) {
			t.Errorf("%s: %q, %d devices", step, state.Endpoint, len(state.Peers))
		}
		return state
	}

	// Nothing is kept when nobody answers to the end.
	answer(t, password+"\n"+password+"\n")
	if err := setup(dir); err == nil {
		t.Error("no address, and no error")
	}
	if _, err := config.Load(dir); err == nil {
		t.Error("half of the answers were saved")
	}

	answer(t, password+"\n"+password+"\nnot an address!\nvps.example.com\n")
	if err := setup(dir); err != nil {
		t.Fatal(err)
	}
	state := check("first", password, "vps.example.com:51820")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	client, err := tunnel.ParseClient(string(raw))
	if err != nil || client.Address != state.Peers[0].IP {
		t.Errorf("the key file does not fit: %v", err)
	}

	// A forgotten password: the devices and the address stay.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	answer(t, other+"\n"+other+"\n\n")
	if err := setup(dir); err != nil {
		t.Fatal(err)
	}
	if again := check("new password", other, "vps.example.com:51820"); again.PrivateKey != state.PrivateKey {
		t.Error("the VPS has another key, so no device gets in")
	}
	answer(t, "\n192.0.2.7\n")
	if err := setup(dir); err != nil {
		t.Fatal(err)
	}
	check("new address", other, "192.0.2.7:51820")
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("made another key file: %v", err)
	}
}

func TestAskEndpoint(t *testing.T) {
	for _, tc := range []struct {
		before, typed, want string
		fails               bool
	}{
		{typed: "192.0.2.7\n", want: "192.0.2.7:51820"},
		{typed: "192.0.2.7", want: "192.0.2.7:51820"}, // no line end
		{typed: "\nvps.example.com\n", want: "vps.example.com:51820"},
		{before: "192.0.2.1", typed: "\n", want: "192.0.2.1"},
		{before: "192.0.2.1", typed: "bad address\n", want: "192.0.2.1", fails: true},
		{before: "192.0.2.1", want: "192.0.2.1", fails: true},
	} {
		state, err := tunnel.LoadState(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		state.Endpoint = tc.before
		answer(t, tc.typed)
		screen := terminal.Open("VPS Control")
		if err := askEndpoint(screen, state); (err != nil) != tc.fails || state.Endpoint != tc.want {
			t.Errorf("%q: %q, %v", tc.typed, state.Endpoint, err)
		}
		screen.Close()
	}
}

// A restart lets the answers that are on their way arrive. Without that, vps-connect would not even learn that they do not come.
func TestServeHTTPFinishesItsAnswers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	begun, finished := make(chan struct{}), make(chan struct{})
	ended, got := make(chan error, 1), make(chan string, 1)
	go func() {
		ended <- serveHTTP(ctx, listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(begun)
			time.Sleep(300 * time.Millisecond)
			io.WriteString(w, "done")
			close(finished)
		}))
	}()
	go func() {
		res, err := http.Get("http://" + listener.Addr().String())
		if err != nil {
			got <- err.Error()
			return
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		got <- string(body)
	}()
	<-begun
	stop()
	if err := <-ended; !errors.Is(err, http.ErrServerClosed) {
		t.Error(err)
	}
	select {
	case <-finished:
	default:
		t.Error("ended before the answer, and with it the program")
	}
	if text := <-got; text != "done" {
		t.Error(text)
	}
}

func TestServeHTTPReturnsWhenItCannotGoOn(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
	if err := serveHTTP(t.Context(), listener, http.NotFoundHandler()); err == nil || errors.Is(err, http.ErrServerClosed) {
		t.Error(err)
	}
}

// A restore must turn Agent Pool off and on again itself, while the owner cannot.
func TestTheFolderOfAgentPool(t *testing.T) {
	dir := t.TempDir()
	p := pool.New(dir, nil)
	folder := poolFolder(dir, p)
	if folder.Name != "pool" || folder.Path != backups.PoolDir || folder.InUse == nil || folder.Restore == nil {
		t.Errorf("%+v", folder)
	}
	// The dashboard, the backups, the projects and the tunnel to Cloudflare each name the same places.
	if pool.ShareSocket != project.PoolSocket || project.PoolSocket != domains.PoolSocket {
		t.Errorf("%s, %s and %s", pool.ShareSocket, project.PoolSocket, domains.PoolSocket)
	}
}

// The files bring keys that had ended. They count as working from the moment that the first file changes.
func TestAgentPoolComesBackWithoutOldKeys(t *testing.T) {
	st := newStore(t)
	people, err := accounts.New(st, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	access, err := server.NewPoolAccess(server.PoolAccessParts{
		Store: st, Projects: project.New(filepath.Join(t.TempDir(), "no-incus"), nil), Pool: pool.New(t.TempDir(), nil), Accounts: people,
		HasData: func() bool { return true }, Notice: func(string, bool) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPoolAccess(map[string]any{"of": map[string]string{"shop": "ended"}}); err != nil {
		t.Fatal(err)
	}
	if err := access.Import(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		var saved struct{ Of map[string]string }
		if err := st.PoolAccess(&saved); err != nil {
			t.Fatal(err)
		}
		return saved.Of["shop"]
	}
	failed := errors.New("no network")
	folder := withoutOldKeys(backups.Folder{Name: "pool", Restore: func(ctx context.Context, size uint64, raw json.RawMessage, fill func(context.Context) error) error {
		if size != 7 || string(raw) != "{}" || state() != "ended" {
			t.Errorf("%d, %s, %s", size, raw, state())
		}
		return fill(ctx)
	}}, access)
	err = folder.Restore(t.Context(), 7, json.RawMessage("{}"), func(context.Context) error {
		if state() != "ending" {
			t.Errorf("while the files come: %s", state())
		}
		return failed
	})
	if !errors.Is(err, failed) || folder.Name != "pool" || state() != "ending" { // half of the files may be there
		t.Errorf("%v, %s", err, state())
	}
}

// Agent Pool was off, so only the worker has seen that there are accounts. It says so before it replaces anything.
func TestARefusedRestoreOfAgentPoolEndsNoKeys(t *testing.T) {
	source, err := os.ReadFile("../../internal/backups/pool.go")
	if err != nil {
		t.Fatal(err)
	}
	refusal := regexp.MustCompile(`const errAccounts = "(.*)"`).FindSubmatch(source)
	if refusal == nil {
		t.Fatal("package backups has another refusal now")
	}
	st := newStore(t)
	people, err := accounts.New(st, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPoolAccess(map[string]any{"of": map[string]string{"shop": "works", "blog": "ended"}}); err != nil {
		t.Fatal(err)
	}
	access, err := server.NewPoolAccess(server.PoolAccessParts{
		Store: st, Projects: project.New(filepath.Join(t.TempDir(), "no-incus"), nil), Pool: pool.New(t.TempDir(), nil), Accounts: people,
		HasData: func() bool { return true }, Notice: func(string, bool) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	folder := withoutOldKeys(backups.Folder{Restore: func(ctx context.Context, _ uint64, _ json.RawMessage, fill func(context.Context) error) error {
		return fill(ctx)
	}}, access)
	refused := errors.New(string(refusal[1]))
	if err := folder.Restore(t.Context(), 0, nil, func(context.Context) error { return refused }); err != refused {
		t.Error(err)
	}
	var saved struct {
		Of       map[string]string
		CameBack bool
	}
	if err := st.PoolAccess(&saved); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(saved.Of, map[string]string{"shop": "works", "blog": "ended"}) || saved.CameBack {
		t.Errorf("%+v", saved)
	}
}

func TestProtectTriesAgain(t *testing.T) {
	for _, tc := range []struct{ fails, tries, told int }{{0, 1, 0}, {3, 4, 0}, {9, 5, 1}} {
		tried, told := 0, 0
		protect(t.Context(), 0, func(context.Context) error {
			if tried++; tried <= tc.fails {
				return errors.New("Incus is starting")
			}
			return nil
		}, func(message string, ok bool) {
			if ok || !strings.Contains(message, "Incus is starting") {
				t.Errorf("%q, %v", message, ok)
			}
			told++
		})
		if tried != tc.tries || told != tc.told {
			t.Errorf("fails %d times: tried %d, told %d", tc.fails, tried, told)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	protect(ctx, time.Hour, func(context.Context) error { cancel(); return errors.New("ended") }, func(message string, _ bool) { t.Error(message) })
}

func TestMissingDevices(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "dashboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	people, err := accounts.New(st, config.HashPassword("long enough"), func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	owner, ok := people.Find(accounts.Owner)
	if !ok {
		t.Fatal("there is no owner")
	}
	saved := t.TempDir()
	old, err1 := tunnel.LoadState(saved)
	now, err2 := tunnel.LoadState(t.TempDir())
	if err := errors.Join(err1, err2, old.SetEndpoint("192.0.2.7"), now.SetEndpoint("192.0.2.7")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"phone", "mac", "windows"} {
		if _, err := old.AddDevice(name); err != nil {
			t.Fatal(err)
		}
	}
	_, err1 = old.AddDeviceOf("m-9", "of-nobody")
	_, err2 = old.AddAgent()
	_, err3 := now.AddDevice("windows")
	if err := errors.Join(err1, err2, err3, old.Save()); err != nil {
		t.Fatal(err)
	}
	tun, err := tunnel.Listen(now, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	var told []string
	notice := func(message string, _ bool) { told = append(told, message) }
	if err := missingDevices(saved, tun, people, notice); err != nil {
		t.Fatal(err)
	}
	if want := ": mac of " + owner.Name + ", phone of " + owner.Name; len(told) != 1 || !strings.HasSuffix(told[0], want) {
		t.Errorf("%q, want the end %q", told, want)
	}
	told = nil
	if err := missingDevices(t.TempDir(), tun, people, notice); err != nil || told != nil {
		t.Errorf("a backup without devices: %q, %v", told, err)
	}
}

func TestMissingCloudflare(t *testing.T) {
	address, webs := dyndns.State{Name: "vps.example.com"}, domains.State{Domains: []domains.Domain{{Name: "shop.example.com"}}}
	for _, tc := range []struct {
		cloud   cloudflare.State
		address dyndns.State
		webs    domains.State
		want    int
	}{
		{webs: webs, want: 1}, {address: address, want: 1}, {address: address, webs: webs, want: 1}, {want: 0},
		{cloud: cloudflare.State{Kind: "token"}, address: address, webs: webs, want: 0},
	} {
		told := 0
		if missingCloudflare(tc.cloud, tc.address, tc.webs, func(string, bool) { told++ }); told != tc.want {
			t.Errorf("%+v: told %d times, want %d", tc, told, tc.want)
		}
	}
}
