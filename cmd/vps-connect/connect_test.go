package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// The tests start copies of this program, which then stand for the installed vps-connect.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(copiedVersion())
		return
	}
	if len(os.Args) > 2 && os.Getenv(copyFile) != "" {
		actAsVersion(os.Args[1], os.Args[2])
		return
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "background":
			standIn(os.Args[2])
			return
		case "remove-files":
			if _, err := removeFiles(os.Args[2]); err != nil {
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
	started := filepath.Join(filepath.Dir(key), "started") // renamed, because a test reads it as soon as it is there
	_ = os.WriteFile(started+".new", []byte(key), 0o600)
	_ = os.Rename(started+".new", started)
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
	system.next = func(string, string, string) error { t.Error("it ends for another version"); return nil }
	system.open = func() { t.Error("it opened a browser") }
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
	state   *tunnel.State
	port    int
	version func() string // what it answers at VersionPath, if anything
	asked   atomic.Int32  // how often watch has asked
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
	text, err := state.AddDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	key, err := tunnel.ParseClient(text)
	if err != nil {
		t.Fatal(err)
	}
	// The other addresses of this computer do not answer, and each would take 4 seconds at every connection.
	return &vps{state: state, port: port}, key.AtPort(netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port))).String()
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
		if r.URL.Path == tunnel.VersionPath && v.version != nil {
			io.WriteString(w, v.version())
			return
		}
		if r.URL.Path == tunnel.AddressesPath {
			v.asked.Add(1)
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
	keyFile := filepath.Join(t.TempDir(), firstKey)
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
	keyFile := filepath.Join(t.TempDir(), firstKey)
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
	within(t, 15*time.Second, "the second question of watch, which comes after the first answer", func() bool { return far.asked.Load() >= 2 })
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

// WireGuard does not answer a second call that comes right after the first one, and calls again only after 5 seconds.
func TestConnectRightAfterAnotherConnection(t *testing.T) {
	inTemp(t)
	v, text := newVPS(t)
	defer v.start(t, echo(t)).Close()
	keyFile := filepath.Join(t.TempDir(), "mac.conf")
	if err := os.WriteFile(keyFile, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 6 { // it depends on milliseconds whether the VPS ignores one
		key, err := tunnel.OpenKeyFile(keyFile)
		if err != nil {
			t.Fatal(err)
		}
		if conn, err := key.Connect(t.Context()); err == nil {
			conn.Close()
		}
		ctx, cancel := context.WithCancel(t.Context())
		isReady := false
		err = foreground(ctx, keyFile, func() { isReady = true; cancel() })
		if cancel(); err != nil || !isReady {
			t.Fatalf("%v, ready %t", err, isReady)
		}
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
		code int
		want string
	}{
		{"-x", exitWrongUse, "This is how to use it"},
		{"connect a.conf b.conf", exitWrongUse, "This is how to use it"},
		{"connect --windows a.conf", exitWrongUse, "This is how to use it"},
		{"install a.conf b.conf", exitWrongUse, "This is how to use it"},
		{"uninstall a.conf", exitWrongUse, "This is how to use it"},
		{"disconnect --window", exitWrongUse, "This is how to use it"},
		{"a.conf --window", exitWrongUse, "This is how to use it"},
		{"update a.conf", exitWrongUse, "This is how to use it"},
		{"try", exitWrongUse, "This is how to use it"},
		{"try a.conf b.conf", exitWrongUse, "This is how to use it"},
		{"missing.conf", exitFailed, "missing.conf"},
		{"connect missing.conf", exitFailed, "missing.conf"},
		{"connect missing.conf --window", exitFailed, "missing.conf"},
		{"connect --window missing.conf", exitFailed, "missing.conf"},
		// There is nothing to update on a computer without vps-connect.
		{"connect", exitFailed, "not installed"},
		{"install", exitFailed, "not installed"},
		{"connect --window", exitFailed, "not installed"},
		{"update", exitFailed, "not installed"},
	} {
		if code, err := run(t.Context(), screen(t), strings.Fields(tc.args)); code != tc.code || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %d, %v", tc.args, code, err)
		}
	}
	code, err := run(t.Context(), screen(t), nil)
	if want := map[bool]int{true: exitFailed, false: exitWrongUse}[runtime.GOOS == "windows"]; code != want || err == nil {
		t.Errorf("without arguments: %d, %v", code, err)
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
		_, err := install(key, filepath.Base(key), false)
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

// dashboardAnswers stands for a copy in the background that has a connection.
func dashboardAnswers(t *testing.T) {
	t.Helper()
	address := localHost
	system.start = func(program, key, logFile string) error {
		l, err := net.Listen("tcp", address)
		if err != nil {
			return err
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}
		go srv.Serve(l)
		t.Cleanup(func() { srv.Close() })
		system.stop = srv.Close
		return nil
	}
}

func TestConnectAndDisconnect(t *testing.T) {
	for _, words := range [][2]string{{"connect", "disconnect"}, {"install", "uninstall"}} {
		t.Run(words[0], func(t *testing.T) {
			dir := inTemp(t)
			var steps []string
			step := func(name string, then func() error) func() error {
				return func() error { steps = append(steps, name); return then() }
			}
			nothing := func() error { return nil }
			dashboardAnswers(t)
			listen := system.start
			system.check, system.stop, system.forget = step("check", nothing), step("stop", nothing), step("forget", nothing)
			system.open = func() { steps = append(steps, "open") }
			system.start = func(program, key, logFile string) error {
				steps = append(steps, "start "+filepath.Base(key))
				for _, path := range []string{program, key} {
					if _, err := os.Stat(path); err != nil || filepath.Dir(path) != dir {
						t.Errorf("starts with %s: %v", path, err)
					}
				}
				if filepath.Dir(logFile) != dir {
					t.Errorf("the log is %s", logFile)
				}
				err := listen(program, key, logFile)
				system.stop = step("stop", system.stop)
				return err
			}
			key := filepath.Join(t.TempDir(), "mac.conf")
			if err := os.WriteFile(key, []byte(deviceKey(t)), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{words[0], key}, {words[0]}} {
				if code, err := run(t.Context(), screen(t), args); code != exitDone || err != nil {
					t.Fatalf("%s: %d, %v", args, code, err)
				}
			}
			if _, err := os.Stat(key); err != nil {
				t.Errorf("the key file of the person: %v", err)
			}
			// Setup and scripts from before know only 0. The launcher needs 10 to delete its downloads.
			want := map[string]int{"disconnect": exitGone, "uninstall": exitDone}[words[1]]
			if code, err := run(t.Context(), screen(t), words[1:]); code != want || err != nil {
				t.Fatalf("%s: %d, %v", words[1], code, err)
			}
			if got := strings.Join(steps, ", "); got != "check, stop, start mac.conf, open, check, stop, start mac.conf, open, stop, forget" {
				t.Error(got)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("there is something in %s: %v", dir, err)
			}
		})
	}
}

func TestAFailedRemovalIsNotGone(t *testing.T) {
	inTemp(t)
	system.stop = func() error { return errors.New("it still runs") }
	if code, err := run(t.Context(), screen(t), []string{"disconnect"}); code != exitFailed || err == nil {
		t.Errorf("%d, %v", code, err)
	}
}

func TestInterrupted(t *testing.T) {
	inTemp(t)
	system.start = func(string, string, string) error { return nil } // but the VPS never answers
	key := filepath.Join(t.TempDir(), "mac.conf")
	if err := os.WriteFile(key, []byte(deviceKey(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	if code, err := run(ctx, screen(t), []string{"connect", key}); code != exitInterrupted || err == nil {
		t.Errorf("%d, %v", code, err)
	}
}

// Each key is the only copy, because people delete the downloaded file.
func TestAnotherVPSKeepsTheKeyOfTheFirst(t *testing.T) {
	dir, downloads := inTemp(t), t.TempDir()
	dashboardAnswers(t)
	system.open = func() {}
	connect := func(name, key, want string) {
		t.Helper()
		args := []string{"connect"}
		if name != "" {
			args = append(args, filepath.Join(downloads, name))
			if err := os.WriteFile(args[1], []byte(key), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if code, err := run(t.Context(), screen(t), args); code != exitDone {
			t.Fatalf("%s: %d, %v", name, code, err)
		}
		used, err := installedKey()
		if err != nil {
			t.Fatal(err)
		}
		if raw, _ := os.ReadFile(used); filepath.Base(used) != want || string(raw) != key {
			t.Errorf("%q: uses %s with %q", name, used, raw)
		}
	}
	first, web, other := deviceKey(t), deviceKey(t), deviceKey(t)
	old := filepath.Join(dir, firstKey) // as an older version left it
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(old, []byte(first), 0o600), os.WriteFile(tunnel.AddressesFile(old), []byte("192.0.2.1:51820"), 0o600)); err != nil {
		t.Fatal(err)
	}
	connect("", first, firstKey)
	connect("web.conf", web, "web.conf")
	connect("", web, "web.conf")
	connect(firstKey, other, "device-2.conf") // the same name, but not the same VPS
	connect("web.conf", other, "device-2.conf")
	connect("downloaded again.conf", first, firstKey)
	for name, want := range map[string]string{firstKey: first, "web.conf": web, "device-2.conf": other, firstKey + ".addresses": "192.0.2.1:51820"} {
		if raw, err := os.ReadFile(filepath.Join(dir, name)); string(raw) != want {
			t.Errorf("%s: %q, %v", name, raw, err)
		}
	}
}

func TestPlainName(t *testing.T) {
	for name, want := range map[string]string{
		"mac.conf": "mac", "my-pc-2.conf": "my-pc-2", "MAC.CONF": "MAC", "máy tính.conf": "máy-tính",
		"it's \"100%\" $HOME.conf": "it-s--100----HOME", "mac": "mac", ".conf": "device", "'.conf": "device",
		strings.Repeat("é", 40) + ".conf": strings.Repeat("é", 32),
	} {
		if got := plainName(name); got != want {
			t.Errorf("%q: %q", name, got)
		}
	}
}

func TestPlace(t *testing.T) {
	folder := t.TempDir()
	dir := filepath.Join(folder, "VPS Control")
	program := filepath.Join(folder, "vps-connect-linux-amd64-1.0.0") // the installed one does not get this ending
	addresses := tunnel.AddressesFile(filepath.Join(dir, "mac.conf"))
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	state, err := tunnel.LoadState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SetEndpoint("vps.example.com"); err != nil {
		t.Fatal(err)
	}
	one, err1 := state.AddDevice("mac")
	two, err2 := state.AddDevice("mac-2")
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	check := func(step, self, key, wantProgram string, wantAddresses bool) {
		t.Helper()
		installed, keyFile, err := place(dir, self, "mac.conf", []byte(key))
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		got, _ := os.ReadFile(installed)
		saved, _ := os.ReadFile(keyFile)
		if string(got) != wantProgram || string(saved) != key || installed != programIn(dir) || keyFile != filepath.Join(dir, "mac.conf") {
			t.Errorf("%s: program %q in %s, key %q in %s", step, got, installed, saved, keyFile)
		}
		if _, err := os.Stat(addresses); (err == nil) != wantAddresses {
			t.Errorf("%s: addresses: %v", step, err)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*.new")); len(left) > 0 {
			t.Errorf("%s: left behind: %v", step, left)
		}
	}
	write(program, "one")
	check("first", program, one, "one", false)

	write(addresses, "192.0.2.1:51820")
	write(program, "two")
	check("update", program, one, "two", true)
	check("update from the installed copy", programIn(dir), one, "two", true)

	// The same VPS has a new key for this device.
	check("new key", program, two, "two", false)

	if runtime.GOOS == "windows" { // where the same file has many names
		check("in capitals", filepath.Join(strings.ToUpper(dir), "VPS-CONNECT.EXE"), two, "two", false)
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
