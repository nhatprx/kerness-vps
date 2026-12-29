package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// The tests start copies of this program, which then stand for the installed vps-connect.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "background":
			standIn(os.Args[2])
			return
		case "remove-files":
			self, _ := os.Executable()
			if err := removeFiles(os.Args[2], self); err != nil {
				os.Stderr.WriteString(err.Error())
				os.Exit(1)
			}
			return
		}
	}
	os.Exit(m.Run())
}

// standIn does what others see of a copy in the background: it notes its number.
func standIn(key string) {
	key, _ = filepath.Abs(key)
	_ = os.WriteFile(filepath.Join(filepath.Dir(key), pidFile), []byte(strconv.Itoa(os.Getpid())), 0o600)
	_ = os.WriteFile(filepath.Join(filepath.Dir(key), "started"), []byte(key), 0o600)
	time.Sleep(20 * time.Second)
}

// inTemp keeps everything away from the vps-connect that may run on this computer.
func inTemp(t *testing.T) (dir string) {
	t.Helper()
	base := t.TempDir()
	for _, name := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(name, base)
	}
	oldHost, oldSystem := localHost, system
	t.Cleanup(func() { localHost, system = oldHost, oldSystem })
	localHost = freeTCP(t)
	// The sign-in entry of Windows and the service of macOS are not in one of these folders.
	nothing := func() error { return nil }
	system.check, system.stop, system.forget = nothing, nothing, nothing
	system.start = func(string, string, string) error { t.Error("it started something in the background"); return nil }
	dir, err := programFiles()
	if err != nil || !strings.HasPrefix(dir, base) {
		t.Fatalf("the program files would be in %s: %v", dir, err)
	}
	return dir
}

func freeTCP(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func within(t *testing.T, limit time.Duration, what string, is func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !is(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not within %s: %s", limit, what)
		}
	}
}

// vps is the far end of the tunnel. It keeps its port and keys when it starts again.
type vps struct {
	state *tunnel.State
	port  int
}

func newVPS(t *testing.T) (*vps, string) {
	t.Helper()
	if runtime.GOOS == "windows" && os.Getenv("CI") == "" {
		t.Skip("Windows would ask the person at the screen about the firewall")
	}
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	state, err := tunnel.LoadState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SetEndpoint("127.0.0.1:" + strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	key, err := state.AddDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	return &vps{state, port}, key
}

func (v *vps) start(t *testing.T, sshServer string) *tunnel.Server {
	t.Helper()
	server, err := tunnel.Listen(v.state, v.port)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	listener, err := server.HTTP()
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+r.Header.Get("Upgrade")+"\r\n\r\n")
				io.Copy(conn, conn)
			}
			return
		}
		if r.URL.Path == "/slow" {
			w.(http.Flusher).Flush()
			select {} // the VPS ends before it is done
		}
		io.WriteString(w, r.Host+" "+r.URL.RequestURI())
	}))
	go server.ServeSSH(sshServer)
	return server
}

func get(url string) string {
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Get(url)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return string(body)
}

// echo stands for the SSH server of the VPS.
func echo(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return l.Addr().String()
}

// talk sends a word over a connection that sends everything back.
func talk(t *testing.T, conn net.Conn) {
	t.Helper()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, 5)
	if _, err := io.WriteString(conn, "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "hello" {
		t.Fatalf("%q, %v", got, err)
	}
}

func ends(t *testing.T, name string, conn net.Conn) {
	t.Helper()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("%s stays open without a VPS: %v", name, err)
	}
}

func TestBackgroundComesBackAfterTheVPS(t *testing.T) {
	inTemp(t)
	oldForwards, oldCheck, oldRetry := tunnel.Forwards, checkEvery, retryEvery
	t.Cleanup(func() { tunnel.Forwards, checkEvery, retryEvery = oldForwards, oldCheck, oldRetry })
	checkEvery, retryEvery = 100*time.Millisecond, 100*time.Millisecond
	ssh, taken := oldForwards[0], oldForwards[1]
	ssh.Local, taken.Local = freeTCP(t), echo(t) // the second port belongs to another program
	tunnel.Forwards = []tunnel.Forward{taken, ssh}

	far, key := newVPS(t)
	sshServer := echo(t)
	server := far.start(t, sshServer)
	keyFile := filepath.Join(t.TempDir(), installedKey)
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- background(ctx, keyFile) }()
	defer cancel()

	// The VPS sees the name that the browser used, not its own.
	page := func() bool { return get("http://"+localHost+"/projects?x=1") == localHost+" /projects?x=1" }
	within(t, 10*time.Second, "the dashboard", page)
	if raw, err := os.ReadFile(filepath.Join(filepath.Dir(keyFile), pidFile)); err != nil || string(raw) != strconv.Itoa(os.Getpid()) {
		t.Errorf("the number of the process: %q, %v", raw, err)
	}
	shell, err := net.Dial("tcp", ssh.Local)
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	talk(t, shell)
	socket, err := net.Dial("tcp", localHost)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	io.WriteString(socket, "GET /terminal HTTP/1.1\r\nHost: "+localHost+"\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
	head := make([]byte, 0, 256)
	for one := make([]byte, 1); !strings.HasSuffix(string(head), "\r\n\r\n"); head = append(head, one[0]) {
		socket.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := socket.Read(one); err != nil {
			t.Fatalf("%q, %v", head, err)
		}
	}
	talk(t, socket)

	server.Close()
	within(t, 15*time.Second, "noticing that the VPS is gone", func() bool {
		c, err := net.Dial("tcp", localHost)
		if err == nil {
			c.Close()
		}
		return err != nil
	})
	ends(t, "SSH", shell)
	ends(t, "a terminal in the dashboard", socket)

	far.start(t, sshServer)
	within(t, 15*time.Second, "the dashboard again", page)
	again, err := net.Dial("tcp", ssh.Local)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	talk(t, again)

	cancel()
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it does not stop")
	}
	if page() {
		t.Error("the dashboard is still open")
	}
}

// The dashboard can start again so fast that every other check goes well, but it does not know the old connections any more.
// Every update does this, so it may not end the program in the window either.
func TestRequestsEndWhenTheDashboardStartsAgain(t *testing.T) {
	inTemp(t)
	oldForwards, oldCheck, oldRetry, oldAllowed := tunnel.Forwards, checkEvery, retryEvery, failuresAllowed
	t.Cleanup(func() {
		tunnel.Forwards, checkEvery, retryEvery, failuresAllowed = oldForwards, oldCheck, oldRetry, oldAllowed
	})
	tunnel.Forwards, checkEvery, retryEvery, failuresAllowed = nil, time.Second, 100*time.Millisecond, 1000
	far, key := newVPS(t)
	server := far.start(t, "127.0.0.1:1")
	keyFile := filepath.Join(t.TempDir(), installedKey)
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opened, stopped := 0, make(chan error, 1)
	go func() { stopped <- foreground(ctx, keyFile, func() { opened++ }) }()
	page := func() bool { return get("http://"+localHost+"/") != "" }
	within(t, 10*time.Second, "the dashboard", page)
	res, err := http.Get("http://" + localHost + "/slow")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	ended := make(chan struct{})
	go func() { defer close(ended); io.Copy(io.Discard, res.Body) }()
	server.Close()
	far.start(t, "127.0.0.1:1")
	began := time.Now()
	select {
	case <-ended:
		t.Logf("ended after %s", time.Since(began))
	case <-time.After(60 * time.Second):
		t.Fatalf("the request still waits. New ones work: %v", page())
	}
	within(t, 15*time.Second, "the dashboard again", page)
	cancel()
	select {
	case err := <-stopped:
		if err != nil || opened != 1 {
			t.Errorf("%v, opened the browser %d times", err, opened)
		}
	case <-time.After(5 * time.Second):
		t.Error("it does not stop")
	}
}

func TestConnectNeedsItsPort(t *testing.T) {
	far, key := newVPS(t)
	far.start(t, "127.0.0.1:1")
	inTemp(t)
	localHost = echo(t)
	keyFile := filepath.Join(t.TempDir(), "mac.conf")
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := foreground(t.Context(), keyFile, func() { t.Error("ready without a port") }); err == nil {
		t.Error("no error")
	}
}

func screen(t *testing.T) *terminal.Screen {
	t.Helper()
	s := terminal.Open("VPS Connect")
	t.Cleanup(s.Close)
	return s
}

func TestArguments(t *testing.T) {
	inTemp(t)
	for _, tc := range []struct {
		args string
		want string
	}{
		{"-h", "This is how to use it"},
		{"--help", "This is how to use it"},
		{"install a.conf b.conf", "This is how to use it"},
		{"uninstall a.conf", "This is how to use it"},
		{"missing.conf", "missing.conf"},
	} {
		if err := run(screen(t), strings.Fields(tc.args)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.args, err)
		}
	}
	// There is nothing to update on a computer without vps-connect.
	if err := update(t.Context(), screen(t)); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Error(err)
	}
}

func deviceKey(t *testing.T) string {
	t.Helper()
	state, err := tunnel.LoadState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SetEndpoint("vps.example.com"); err != nil {
		t.Fatal(err)
	}
	key, err := state.AddDeviceOf(accounts.Owner, "mac")
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestInstallChangesNothingWhenItCannotWork(t *testing.T) {
	dir := inTemp(t)
	folder := t.TempDir()
	good, bad := filepath.Join(folder, "good.conf"), filepath.Join(folder, "bad.conf")
	if err := errors.Join(os.WriteFile(good, []byte(deviceKey(t)), 0o600), os.WriteFile(bad, []byte("not a key"), 0o600)); err != nil {
		t.Fatal(err)
	}
	// This is what a vps-connect that lost its VPS answers.
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer busy.Close()
	localHost = busy.Listener.Addr().String()
	for _, key := range []string{filepath.Join(folder, "missing.conf"), bad, good} {
		err := install(key)
		if err == nil {
			t.Errorf("%s: no error", key)
		} else if key == good && !strings.Contains(err.Error(), "Another program") {
			t.Error(err)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("there is something in %s: %v", dir, err)
	}
}

func TestInstallAndUninstall(t *testing.T) {
	dir := inTemp(t)
	var steps []string
	step := func(name string) func() error { return func() error { steps = append(steps, name); return nil } }
	system.check, system.stop, system.forget = step("check"), step("stop"), step("forget")
	system.start = func(program, key, logFile string) error {
		steps = append(steps, "start")
		for _, path := range []string{program, key} {
			if _, err := os.Stat(path); err != nil || filepath.Dir(path) != dir {
				t.Errorf("starts with %s: %v", path, err)
			}
		}
		if filepath.Dir(logFile) != dir {
			t.Errorf("the log is %s", logFile)
		}
		return nil
	}
	key := filepath.Join(t.TempDir(), "mac.conf")
	if err := os.WriteFile(key, []byte(deviceKey(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(install(key), uninstall()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(steps, " "); got != "check stop start stop forget" {
		t.Error(got)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("there is something in %s: %v", dir, err)
	}
}

func TestPlace(t *testing.T) {
	folder := t.TempDir()
	dir := filepath.Join(folder, "VPS Control")
	program, addresses := filepath.Join(folder, "download.exe"), tunnel.AddressesFile(filepath.Join(dir, installedKey))
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(step, self, key, wantProgram string, wantAddresses bool) {
		t.Helper()
		installed, err := place(dir, self, []byte(key))
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		got, _ := os.ReadFile(installed)
		saved, _ := os.ReadFile(filepath.Join(dir, installedKey))
		if string(got) != wantProgram || string(saved) != key {
			t.Errorf("%s: program %q, key %q", step, got, saved)
		}
		if _, err := os.Stat(addresses); (err == nil) != wantAddresses {
			t.Errorf("%s: addresses: %v", step, err)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*.new")); len(left) > 0 {
			t.Errorf("%s: left behind: %v", step, left)
		}
	}
	write(program, "one")
	check("first", program, "key one", "one", false)

	write(addresses, "192.0.2.1:51820")
	write(program, "two")
	check("update", program, "key one", "two", true)
	check("update from the installed copy", filepath.Join(dir, "vps-connect.exe"), "key one", "two", true)

	// Those were the addresses of another VPS.
	check("new key", program, "key two", "two", false)

	if runtime.GOOS == "windows" { // where the same file has many names
		check("in capitals", filepath.Join(strings.ToUpper(dir), "VPS-CONNECT.EXE"), "key two", "two", false)
	}
}

func TestReplaceKeepsTheOldOneWhenWritingFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := errors.Join(os.WriteFile(path, []byte("old"), 0o600), os.Mkdir(path+".new", 0o700)); err != nil {
		t.Fatal(err)
	}
	if err := replace(path, []byte("new"), 0o600); err == nil {
		t.Error("no error")
	}
	if raw, err := os.ReadFile(path); string(raw) != "old" {
		t.Errorf("%q, %v", raw, err)
	}
}

func TestAnswersWaitsForTheDashboard(t *testing.T) {
	inTemp(t)
	asked := 0
	starting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if asked++; asked < 3 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer starting.Close()
	nobody := localHost
	localHost = starting.Listener.Addr().String()
	if !answers(t.Context(), 10*time.Second) || asked != 3 {
		t.Errorf("gave up after %d answers", asked)
	}
	localHost = nobody
	if answers(t.Context(), 0) {
		t.Error("nobody is there")
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if answers(stopped, time.Hour) {
		t.Error("nobody is there")
	}
}
