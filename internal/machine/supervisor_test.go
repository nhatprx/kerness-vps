//go:build linux || darwin

package machine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"vps-control/internal/agent"
	"vps-control/internal/host"
	"vps-control/internal/usernet"
)

var _ agent.VM = Client{}

// The tests start themselves in place of QEMU.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-machine":
			pretend()
			return
		case "-supervise":
			supervise()
		case "-crash":
			if l, err := OpenLog(os.Args[2]); err == nil && l.CatchCrashes() == nil {
				panic("this is a test")
			}
			return
		}
	}
	os.Exit(m.Run())
}

// pretend is a small QEMU with a small Ubuntu in it. Files in the folder of the disk change how it behaves.
func pretend() {
	options := map[string]string{}
	for i := 1; i+1 < len(os.Args); i++ {
		if strings.HasPrefix(os.Args[i], "-") {
			options[os.Args[i]] = os.Args[i+1]
		}
	}
	part := func(option, name string) string {
		_, rest, _ := strings.Cut(options[option], name+"=")
		return strings.SplitN(rest, ",", 2)[0]
	}
	fail := func(words string) {
		fmt.Fprintln(os.Stderr, "qemu-system-test:", words)
		os.Exit(1)
	}
	disk := ""
	for i, a := range os.Args {
		if a == "-drive" && strings.Contains(os.Args[i+1], "id=disk") {
			_, rest, _ := strings.Cut(os.Args[i+1], "file=")
			disk, _, _ = strings.Cut(rest, ",")
		}
	}
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(filepath.Dir(disk), name))
		return err == nil
	}
	file, err := os.OpenFile(disk, os.O_RDWR, 0)
	if err != nil {
		fail(err.Error())
	}
	if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		fail(`Failed to get "write" lock` + "\nIs another process using the image [" + disk + "]?")
	}
	memory := options["-m"]
	switch memory {
	case "13G":
		fail("cannot set up guest memory 'pc.ram': Cannot allocate memory")
	case "7G":
		time.AfterFunc(400*time.Millisecond, func() { fail("it was too much after all") })
	}
	if has("broken") {
		fail("it is broken")
	}

	qmp, err := net.Listen("unix", runOf(options["-qmp"]))
	if err != nil {
		fail(err.Error())
	}
	presses := 0
	go func() {
		for {
			conn, err := qmp.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(conn, `{"QMP": {"version": {}, "capabilities": []}}`)
			for in := json.NewDecoder(conn); ; {
				var ask struct{ Execute string }
				if in.Decode(&ask) != nil {
					break
				}
				if ask.Execute == "system_powerdown" {
					presses++
					fmt.Fprintln(conn, `{"timestamp": {}, "event": "POWERDOWN"}`)
				}
				fmt.Fprintln(conn, `{"return": {}}`)
				if ask.Execute == "system_powerdown" && !has("deaf") && (presses > 1 || !has("sleepy")) {
					os.WriteFile(filepath.Join(filepath.Dir(disk), "clean"), nil, 0o600)
					os.Exit(0)
				}
			}
			conn.Close()
		}
	}()

	card := os.NewFile(3, "card")
	go func() { // the network: everything comes back in capitals
		b := make([]byte, 4096)
		for {
			n, err := card.Read(b)
			if err != nil {
				return
			}
			card.Write(bytes.ToUpper(b[:n]))
		}
	}()

	tty, err := net.Listen("unix", part("-chardev", "path"))
	if err != nil {
		fail(err.Error())
	}
	conn, err := tty.Accept()
	if err != nil {
		fail(err.Error())
	}
	fmt.Fprintf(conn, "started with %s\r\nlogin: @@vps ready 10.213.76.2\r\n", memory)
	for lines := bufio.NewScanner(conn); lines.Scan(); {
		switch lines.Text() {
		case "crash":
			fail("crashed")
		case "off":
			os.Exit(0)
		case "unplug":
			syscall.Shutdown(3, syscall.SHUT_RDWR)
		case "flood":
			for range 400 {
				conn.Write(bytes.Repeat([]byte("0123456789abcde\n"), 1024))
			}
			fmt.Fprint(conn, "flood over\r\n")
		default:
			fmt.Fprintf(conn, "you said %s\r\n", lines.Text())
		}
	}
	select {}
}

func runOf(qmp string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(qmp, "unix:"), ",")
	return name
}

// cable is a small usernet: what comes from outside goes to the VPS, and back to the last one who asked.
func cable(ctx context.Context, card *net.UnixConn, hasDatagrams bool, outside *net.UDPConn) error {
	defer card.Close()
	defer outside.Close()
	if hasDatagrams {
		return errors.New("QEMU has a stream")
	}
	end := make(chan error, 2)
	var mu sync.Mutex
	var last net.Addr
	go func() {
		b := make([]byte, 4096)
		for {
			n, from, err := outside.ReadFrom(b)
			if err != nil {
				end <- err
				return
			}
			mu.Lock()
			last = from
			mu.Unlock()
			card.Write(b[:n])
		}
	}()
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := card.Read(b)
			if err != nil {
				end <- err
				return
			}
			mu.Lock()
			outside.WriteTo(b[:n], last)
			mu.Unlock()
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-end:
		return err
	}
}

type rig struct {
	*testing.T
	*supervisor
	Client
	end  func()     // like systemd: SIGTERM
	done chan error // what Run returned
}

func quick() times {
	return times{
		settle: 200 * time.Millisecond, unlock: 5 * time.Second, proof: 600 * time.Millisecond, press: 300 * time.Millisecond,
		stop: 2 * time.Second, leave: 700 * time.Millisecond, first: 100 * time.Millisecond, most: 400 * time.Millisecond, calm: time.Minute, viewer: viewerWithin,
	}
}

func settings(t *testing.T) Settings {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	probe, err := net.ListenUDP("udp", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	s := Settings{
		Name: "vps", Port: uint16(probe.LocalAddr().(*net.UDPAddr).Port), Folder: t.TempDir(), Hypervisor: self,
		LimitCPU: 6, LimitMemoryGB: 16,
	}
	if err := errors.Join(os.WriteFile(s.path("disk.raw"), nil, 0o600), write(s.path("share.json"), Share{2, 4})); err != nil {
		t.Fatal(err)
	}
	return s
}

func begin(t *testing.T, s Settings, change func(*times)) *rig {
	t.Helper()
	run, err := os.MkdirTemp("", "run") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	wait := quick()
	if change != nil {
		change(&wait)
	}
	run = filepath.Join(run, "vps")
	ctx, cancel := context.WithCancel(context.Background())
	r := &rig{T: t, supervisor: newSupervisor(s, qemu{}, cable, run, wait), Client: Client{Socket: filepath.Join(run, controlSocket)}, end: cancel, done: make(chan error, 1)}
	go func() {
		r.done <- r.serve(ctx)
		close(r.done)
	}()
	t.Cleanup(func() {
		cancel()
		<-r.done
		os.RemoveAll(filepath.Dir(run))
		if left, _ := r.old(); len(left) > 0 {
			t.Error("a virtual machine is left:", left)
		}
	})
	return r
}

func (r *rig) until(what string, isTrue func(Status) bool) Status {
	r.Helper()
	var now Status
	var err error
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if now, err = r.Now(context.Background()); err == nil && isTrue(now) {
			return now
		}
	}
	r.Fatalf("not %s: %+v, %v", what, now, err)
	return now
}

func (r *rig) untilRunning() Status {
	r.Helper()
	return r.until("running", func(s Status) bool { return s.State == Running })
}

// ping goes through the port of this computer to the VPS and back.
func (r *rig) ping() error {
	conn, err := net.Dial("udp", fmt.Sprintf("127.0.0.1:%d", r.Port))
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprint(conn, "hello")
	b := make([]byte, 99)
	n, err := conn.Read(b)
	if err == nil && string(b[:n]) != "HELLO" {
		return fmt.Errorf("%q", b[:n])
	}
	return err
}

func (r *rig) mustPing() {
	r.Helper()
	if err := r.ping(); err != nil {
		r.Error("the VPS does not answer:", err)
	}
}

type viewer struct {
	*testing.T
	net.Conn
	seen []byte
}

func (r *rig) look(all bool) *viewer {
	r.Helper()
	conn, err := r.Console(context.Background(), all)
	if err != nil {
		r.Fatal(err)
	}
	r.Cleanup(func() { conn.Close() })
	return &viewer{T: r.T, Conn: conn}
}

func (v *viewer) until(text string) {
	v.Helper()
	b := make([]byte, 4096)
	for !bytes.Contains(v.seen, []byte(text)) {
		v.SetReadDeadline(time.Now().Add(10 * time.Second))
		n, err := v.Read(b)
		v.seen = append(v.seen, b[:n]...)
		if err != nil {
			v.Fatalf("no %q in %.500q: %v", text, v.seen, err)
		}
	}
	v.seen = v.seen[bytes.Index(v.seen, []byte(text))+len(text):]
}

func onDisk(t *testing.T, s Settings) Share {
	t.Helper()
	share, err := s.share()
	if err != nil {
		t.Error(err)
	}
	return share
}

func exists(s Settings, name string) bool {
	_, err := os.Stat(s.path(name))
	return err == nil
}

func touch(t *testing.T, s Settings, name string) {
	t.Helper()
	if err := os.WriteFile(s.path(name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunsAndShutsDownCleanly(t *testing.T) {
	r := begin(t, settings(t), nil)
	now := r.untilRunning()
	if now.CPU != 2 || now.MemoryGB != 4 || now.LimitCPU != 6 || now.LimitMemoryGB != 16 || now.Port != r.Port || now.MemoryUsed == 0 || now.Error != "" {
		t.Errorf("%+v", now)
	}
	r.mustPing()
	control := os.FileMode(0o600)
	if _, err := user.LookupGroup(agentGroup); err == nil { // a computer that runs a VPS
		control = 0o660
	}
	for name, want := range map[string]os.FileMode{controlSocket: control, consoleSocket: 0o600, "qmp.sock": 0o600, "tty.sock": 0o600} {
		if info, err := os.Stat(filepath.Join(r.run, name)); err != nil || info.Mode().Perm()&^0o100 != want {
			t.Error(name, info, err)
		}
	}
	r.end()
	if err := <-r.done; err != nil {
		t.Error(err)
	}
	if !exists(r.Settings, "clean") {
		t.Error("Ubuntu was not shut down")
	}
}

func TestStartsAgainAfterACrash(t *testing.T) {
	r := begin(t, settings(t), nil)
	r.untilRunning()
	c := r.look(false)
	for _, how := range []string{"crash", "off", "unplug"} { // unplug: the cable of the network
		c.until("started with 4G")
		r.until("running", func(s Status) bool { return s.State == Running })
		fmt.Fprintln(c, how)
		want := map[string]string{"crash": "crashed", "off": "The VPS was shut down", "unplug": "The network of the VPS ended"}[how]
		r.until("told why", func(s Status) bool { return s.State == Starting && strings.Contains(s.Error, want) })
	}
	c.until("started with 4G")
	if now := r.untilRunning(); now.Error != "" {
		t.Error("an old error stays:", now.Error)
	}
	r.mustPing()
}

func TestWaitsLongerEachTime(t *testing.T) {
	s := settings(t)
	touch(t, s, "broken")
	r := begin(t, s, func(w *times) { w.first, w.most = 20*time.Millisecond, 80*time.Millisecond })
	r.until("failing", func(s Status) bool { return strings.Contains(s.Error, "it is broken") })
	time.Sleep(500 * time.Millisecond)
	os.Remove(s.path("broken"))
	r.untilRunning()
	r.end()
	<-r.done
	if r.wait != r.most {
		t.Error("the last wait was", r.wait)
	}
}

func TestStopAndStart(t *testing.T) {
	r := begin(t, settings(t), nil)
	r.untilRunning()
	ctx := context.Background()
	for range 2 { // the second time it is off already
		if err := r.Stop(ctx); err != nil {
			t.Fatal(err)
		}
		if now, _ := r.Now(ctx); now.State != Stopped || now.MemoryUsed != 0 {
			t.Errorf("%+v", now)
		}
	}
	if !exists(r.Settings, "clean") {
		t.Error("Ubuntu was not shut down")
	}
	time.Sleep(3 * r.most)
	if status, isRunning, err := r.Client.Status(ctx); isRunning || err != nil || status.CPU != 2 || !status.FixedMemory || status.MinGB != status.MaxGB {
		t.Error("it started by itself", status, err)
	}
	// A change while it is off does not start it.
	if err := r.Configure(ctx, host.Config{CPU: 3, MinGB: 5, MaxGB: 5}, false); err != nil {
		t.Error(err)
	}
	if now, _ := r.Now(ctx); now.State != Stopped || now.CPU != 3 || now.MemoryGB != 5 {
		t.Errorf("%+v", now)
	}
	for range 2 {
		if err := r.Client.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if now, _ := r.Now(ctx); now.State != Running || now.CPU != 3 {
			t.Errorf("%+v", now)
		}
	}
	r.mustPing()
}

func TestStopAlsoEndsTheWaiting(t *testing.T) {
	s := settings(t)
	touch(t, s, "broken")
	r := begin(t, s, nil)
	r.until("failing", func(s Status) bool { return s.Error != "" })
	if err := r.Client.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "it is broken") {
		t.Error("start:", err)
	}
	if err := r.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	os.Remove(s.path("broken"))
	time.Sleep(3 * r.most)
	if now, _ := r.Now(context.Background()); now.State != Stopped {
		t.Errorf("%+v", now)
	}
}

func TestUbuntuMissesTheFirstPress(t *testing.T) {
	s := settings(t)
	touch(t, s, "sleepy")
	r := begin(t, s, nil)
	r.untilRunning()
	began := time.Now()
	if err := r.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !exists(s, "clean") || time.Since(began) > r.stop {
		t.Error("its power was cut after", time.Since(began))
	}
}

func TestCutsThePower(t *testing.T) {
	s := settings(t)
	touch(t, s, "deaf")
	r := begin(t, s, nil)
	r.untilRunning()
	began := time.Now()
	if err := r.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < r.stop || took > r.stop+2*time.Second {
		t.Error("/stop took", took)
	}
	if err := r.Client.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	// launchd gives less time than the owner.
	began = time.Now()
	r.end()
	<-r.done
	if took := time.Since(began); took < r.leave || took > r.stop {
		t.Error("the end took", took)
	}
}

func TestTheEndComesInTheMiddleOfAStop(t *testing.T) {
	s := settings(t)
	touch(t, s, "deaf")
	r := begin(t, s, func(w *times) { w.stop = time.Minute })
	r.untilRunning()
	changed := make(chan error, 1)
	go func() { changed <- r.Configure(context.Background(), host.Config{CPU: 3, MinGB: 5, MaxGB: 5}, true) }()
	r.until("stopping", func(s Status) bool { return s.State == Stopping })
	r.end()
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		t.Fatal("it does not end")
	}
	if err := <-changed; err == nil {
		t.Error("a change that did not happen was reported as done")
	}
	if got := onDisk(t, s); got != (Share{2, 4}) {
		t.Error(got)
	}
}

func TestChange(t *testing.T) {
	r := begin(t, settings(t), nil)
	r.untilRunning()
	c := r.look(false)
	c.until("started with 4G")
	if err := r.Configure(context.Background(), host.Config{CPU: 3, MinGB: 8, MaxGB: 8}, true); err != nil {
		t.Fatal(err)
	}
	c.until("started with 8G")
	now, _ := r.Now(context.Background())
	if now.State != Running || now.CPU != 3 || now.MemoryGB != 8 {
		t.Errorf("%+v", now)
	}
	if got := onDisk(t, r.Settings); got != (Share{3, 8}) {
		t.Error("after a restart it would have", got)
	}
	if !exists(r.Settings, "clean") {
		t.Error("Ubuntu was not shut down")
	}
	r.mustPing()
}

func TestABadShareGoesBack(t *testing.T) {
	r := begin(t, settings(t), nil)
	r.untilRunning()
	for gb, why := range map[int]string{13: "Cannot allocate memory", 7: "too much after all"} { // at once, and only later
		c := r.look(false)
		err := r.Configure(context.Background(), host.Config{CPU: 5, MinGB: gb, MaxGB: gb}, true)
		if err == nil || !strings.Contains(err.Error(), why) || !strings.Contains(err.Error(), "2 vCPU and 4 GB") {
			t.Error(gb, err)
		}
		now, _ := r.Now(context.Background())
		if now.State != Running || now.CPU != 2 || now.MemoryGB != 4 {
			t.Errorf("%+v", now)
		}
		if got := onDisk(t, r.Settings); got != (Share{2, 4}) {
			t.Error("after a restart it would have", got)
		}
		if exists(r.Settings, "share.json.new") {
			t.Error("share.json.new is left")
		}
		r.mustPing()
		c.Close()
	}
}

func TestRequestsThatAreRefused(t *testing.T) {
	r := begin(t, settings(t), nil)
	r.untilRunning()
	client := http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("unix", r.Socket)
	}}}
	for body, code := range map[string]int{
		`{"cpu":7,"memoryGB":4}`:                        409,
		`{"cpu":2,"memoryGB":17}`:                       409,
		`{"cpu":0,"memoryGB":4}`:                        409,
		`{"cpu":2,"memoryGB":-1}`:                       409,
		`{"cpu":2}`:                                     409,
		`{"cpu":3,"memoryGB":4,"hypervisor":"/bin/sh"}`: 400,
		`{"cpu":3,"memoryGB":4}{}`:                      400,
		`{"cpu":3.5,"memoryGB":4}`:                      400,
		`{"cpu":99999999999999999999,"memoryGB":4}`:     400,
		``: 400,
		strings.Repeat(" ", longestRequest) + `{"cpu":3,"memoryGB":4}`:       400,
		`{"cpu":3,"memoryGB":4}` + strings.Repeat(" ", longestRequest) + `x`: 400,
	} {
		ask, _ := http.NewRequest(http.MethodPut, "http://vps/share", strings.NewReader(body))
		answer, err := client.Do(ask)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(answer.Body)
		answer.Body.Close()
		if answer.StatusCode != code || !strings.Contains(string(text), `{"error":"`) {
			t.Errorf("%.60q: %d %s", body, answer.StatusCode, text)
		}
	}
	for _, ask := range []string{"GET /start", "GET /stop", "POST /share", "GET /", "PUT /status"} {
		method, path, _ := strings.Cut(ask, " ")
		request, _ := http.NewRequest(method, "http://vps"+path, nil)
		answer, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		answer.Body.Close()
		if answer.StatusCode < 400 {
			t.Error(ask, answer.StatusCode)
		}
	}
	if now, _ := r.Now(context.Background()); now.State != Running || now.CPU != 2 || now.MemoryGB != 4 {
		t.Errorf("%+v", now)
	}
	if exists(r.Settings, "clean") {
		t.Error("the VPS was restarted")
	}
}

func TestOneChangeAtATime(t *testing.T) {
	s := settings(t)
	touch(t, s, "deaf")
	r := begin(t, s, nil)
	r.untilRunning()
	// Whoever asked may leave: the agent does, because its way goes through the VPS.
	ctx, leave := context.WithCancel(context.Background())
	go func() { _ = r.Configure(ctx, host.Config{CPU: 3, MinGB: 5, MaxGB: 5}, true) }()
	r.until("stopping", func(s Status) bool { return s.State == Stopping })
	leave()
	if err := r.Client.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "Another change") {
		t.Error(err)
	}
	r.until("changed", func(s Status) bool { return s.State == Running && s.CPU == 3 })
	for end := time.Now().Add(10 * time.Second); onDisk(t, s) != (Share{3, 5}); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the change was not kept")
		}
	}
}

func TestPortInUse(t *testing.T) {
	s := settings(t)
	other, err := net.ListenUDP("udp", &net.UDPAddr{Port: int(s.Port)})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	r := begin(t, s, nil)
	select {
	case err := <-r.done:
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("Another program uses UDP port %d", s.Port)) {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it goes on")
	}
	if _, err := os.Stat(r.run); err == nil {
		t.Error("it began although the port is in use")
	}
}

// orphan is a virtual machine whose supervisor has crashed.
func orphan(t *testing.T, s Settings) *exec.Cmd {
	t.Helper()
	run, err := os.MkdirTemp("", "old")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	cmd := exec.Command(s.Hypervisor, qemu{}.args(s, Share{1, 1}, run)...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(run, "tty.sock")); err == nil {
			return cmd
		} else if time.Now().After(end) {
			t.Fatal("it did not start")
		}
	}
}

func TestEndsAnOldVirtualMachineFirst(t *testing.T) {
	s := settings(t)
	old := orphan(t, s)
	other := settings(t) // another VPS on this computer, whose folder begins with the same letters
	other.Folder = s.Folder + "2"
	if err := os.Mkdir(other.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	touch(t, other, "disk.raw")
	neighbour := orphan(t, other)
	ended := make(chan error, 1)
	go func() { ended <- old.Wait() }()
	r := begin(t, s, nil)
	r.untilRunning()
	select {
	case <-ended:
	default:
		t.Error("the old one still runs")
	}
	if now, _ := r.Now(context.Background()); now.Error != "" {
		t.Error("it had to try twice:", now.Error)
	}
	if err := neighbour.Process.Signal(syscall.Signal(0)); err != nil {
		t.Error("the VPS beside it was ended too:", err)
	}
	neighbour.Process.Kill()
	neighbour.Wait()
}

// named is a process that only has the words of the virtual machine in its command, as any user of this computer can have it.
func named(t *testing.T, s Settings, user *syscall.Credential) (*exec.Cmd, io.Writer) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "echo; read x", "-drive", qemu{}.disk(s), "end")
	cmd.Dir, cmd.SysProcAttr = "/", &syscall.SysProcAttr{Credential: user}
	in, err := cmd.StdinPipe() // it lives until a line comes here
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); cmd.Process.Kill(); cmd.Wait() })
	if _, err := out.Read(make([]byte, 1)); err != nil { // now it is not a copy of this program any more
		t.Fatal(err)
	}
	return cmd, in
}

func TestAnotherUserHasTheWordsOfTheDisk(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can start something as another user")
	}
	s := settings(t)
	other, in := named(t, s, &syscall.Credential{Uid: 65534, Gid: 65534})
	r := begin(t, s, nil)
	if now := r.untilRunning(); now.Error != "" {
		t.Error("it kept the VPS off:", now.Error)
	}
	io.WriteString(in, "\n")
	if err := other.Wait(); err != nil {
		t.Error("the process of another user was ended:", err)
	}
}

func TestOldOnesOfOurUser(t *testing.T) {
	s := settings(t)
	script, _ := named(t, s, nil)
	r := &supervisor{Settings: s, h: qemu{}}
	old, err := r.old()
	// On Linux a script can stand for QEMU. On macOS root has many programs, and only the file of the hypervisor counts.
	if found := slices.Contains(old, script.Process.Pid); err != nil || found != (runtime.GOOS == "linux") {
		t.Error(old, err)
	}
	vm := orphan(t, s)
	if old, err := r.old(); err != nil || !slices.Contains(old, vm.Process.Pid) {
		t.Error("the virtual machine was not found:", old, err)
	}
	vm.Process.Kill()
	vm.Wait()
}

// A VPS that was taken over can ask for one change after the other.
func TestTheOwnerCanStopDuringAChange(t *testing.T) {
	r := begin(t, settings(t), nil)
	r.untilRunning()
	go func() { _ = r.Configure(context.Background(), host.Config{CPU: 3, MinGB: 5, MaxGB: 5}, true) }()
	r.until("changing", func(s Status) bool { return s.State != Running })
	if err := r.Client.Stop(context.Background()); err != nil {
		t.Error(err)
	}
	r.until("off", func(s Status) bool { return s.State == Stopped })
}

// Both ways of the cable lead to the network that a VPS really gets: its gateway answers at the other end.
func TestTheNetworkOfAVPS(t *testing.T) {
	question := slices.Concat( // who has the address of the gateway?
		bytes.Repeat([]byte{0xff}, 6), []byte{2, 0, 0, 0, 0, 9}, []byte{8, 6},
		[]byte{0, 1, 8, 0, 6, 4, 0, 1}, []byte{2, 0, 0, 0, 0, 9}, usernet.VPS.AsSlice(), make([]byte, 6), usernet.Gateway.AsSlice())
	for _, hasDatagrams := range []bool{false, true} {
		ours, theirs, err := card(hasDatagrams)
		if err != nil {
			t.Fatal(err)
		}
		vps, err := net.FileConn(theirs)
		theirs.Close()
		if err != nil {
			t.Fatal(err)
		}
		defer vps.Close()
		outside, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() { ended <- userNetwork(ctx, ours, hasDatagrams, outside) }()

		link := usernet.Stream(vps)
		if hasDatagrams {
			link = usernet.Datagrams(vps.(*net.UnixConn))
		}
		if err := errors.Join(vps.SetDeadline(time.Now().Add(10*time.Second)), link.Write(question)); err != nil {
			t.Fatal(err)
		}
		answer := make([]byte, 4096)
		for {
			n, err := link.Read(answer)
			if err != nil {
				t.Fatalf("datagrams %v: no answer: %v", hasDatagrams, err)
			}
			if n >= 42 && answer[12] == 8 && answer[13] == 6 && answer[21] == 2 && bytes.Equal(answer[28:32], usernet.Gateway.AsSlice()) {
				break
			}
		}
		stop()
		<-ended
		if _, err := outside.WriteTo([]byte{0}, outside.LocalAddr()); err == nil {
			t.Error("the port of the computer stays taken")
		}
	}
}

// Only card can do this for the end of vfkit.
func TestRoomInTheCardOfVfkit(t *testing.T) {
	size := func(hasDatagrams bool, option int) int {
		ours, theirs, err := card(hasDatagrams)
		if err != nil {
			t.Fatal(err)
		}
		defer ours.Close()
		defer theirs.Close()
		n, err := syscall.GetsockoptInt(int(theirs.Fd()), syscall.SOL_SOCKET, option)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for option, want := range map[int]int{syscall.SO_SNDBUF: 1 << 20, syscall.SO_RCVBUF: 4 << 20} {
		if runtime.GOOS == "linux" { // it has a limit of its own, but this is still more than usual
			want = size(false, option) + 1
		}
		if got := size(true, option); got < want {
			t.Errorf("option %d is %d, not %d", option, got, want)
		}
	}
}

// The disk can stay locked for a moment after its virtual machine has gone. Nobody should wait longer for that, or hear of it.
func TestWaitsForTheDisk(t *testing.T) {
	s := settings(t)
	disk, err := os.Open(s.path("disk.raw"))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(disk.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	r := begin(t, s, func(w *times) { w.first, w.most = time.Hour, time.Hour })
	r.until("starting", func(s Status) bool { return s.State == Starting })
	time.Sleep(4 * r.settle)
	disk.Close()
	r.untilRunning()
}

func TestADiskThatStaysLocked(t *testing.T) {
	s := settings(t)
	disk, err := os.Open(s.path("disk.raw"))
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if err := syscall.Flock(int(disk.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	r := begin(t, s, func(w *times) { w.unlock = 500 * time.Millisecond })
	r.until("told why", func(s Status) bool { return strings.Contains(s.Error, "Is another process using the image") })
}

func TestConsole(t *testing.T) {
	r := begin(t, settings(t), nil)
	r.untilRunning()
	all := r.look(true)
	all.until("login: @@vps ready 10.213.76.2\r\n") // from before it came
	second := r.look(true)
	second.until("Another window shows this console")
	if _, err := second.Read(make([]byte, 1)); err == nil {
		t.Error("two windows at a time")
	}
	fmt.Fprintln(all, "root")
	all.until("you said root")
	all.Close()

	quiet := r.look(false)
	quiet.until("you said root")
	fmt.Fprintln(quiet, "still here")
	quiet.until("you said still here")
	text, _, _ := r.console.quiet.since(0)
	if !strings.Contains(string(text), "login: you said") || strings.Contains(string(text), "@@vps") {
		t.Errorf("%q", text)
	}

	// Whoever does not say what it wants gets nothing.
	quiet.Close()
	for _, line := range []string{"loud\n", strings.Repeat("a", 99), "\n"} {
		conn, err := net.Dial("unix", filepath.Join(r.run, consoleSocket))
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(conn, line)
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := conn.Read(make([]byte, 99)); n > 0 || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%.9q: %d %v", line, n, err)
		}
		conn.Close()
	}
}

func TestAViewerThatDoesNotRead(t *testing.T) {
	r := begin(t, settings(t), func(wait *times) { wait.viewer = 500 * time.Millisecond })
	r.untilRunning()
	slow := r.look(true)
	slow.until("login: ")                                                              // keys are lost before the console is there
	fmt.Fprintln(slow, "flood")                                                        // 6 MB
	for end := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) { // with -race it can take half a minute
		if text, _, _ := r.console.all.since(0); strings.HasSuffix(string(text), "flood over\r\n") {
			break
		} else if time.Now().After(end) {
			t.Fatal("the VPS waits for the viewer")
		}
	}
	r.mustPing()
	time.Sleep(time.Second)
	next := r.look(true) // it lost its place
	next.until("flood over")
	fmt.Fprintln(next, "hello")
	next.until("you said hello")
}

func TestNoAnswer(t *testing.T) {
	c := Client{Socket: filepath.Join(t.TempDir(), "none")}
	if _, _, err := c.Status(context.Background()); err == nil || !strings.Contains(err.Error(), "does not answer") {
		t.Error(err)
	}
}

func TestShutdownOfVfkit(t *testing.T) {
	run, err := os.MkdirTemp("", "run")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	l, err := net.Listen("unix", filepath.Join(run, "vfkit.sock"))
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan string, 2)
	code := http.StatusOK
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked <- r.Method + " " + r.URL.Path + " " + string(body)
		w.WriteHeader(code)
	})}
	go server.Serve(l)
	defer server.Close()
	if err := (vfkit{}).shutdown(context.Background(), run); err != nil {
		t.Error(err)
	}
	if got := <-asked; got != `POST /vm/state {"state":"Stop"}` {
		t.Error(got)
	}
	code = http.StatusInternalServerError
	if err := (vfkit{}).shutdown(context.Background(), run); err == nil {
		t.Error("an error was taken for a yes")
	}
}

func TestConsoleOfVfkit(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "[ -t 0 ] && echo it is a terminal; read x; echo got $x")
	open, err := vfkit{}.console(cmd, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := newConsole(viewerWithin)
	done := make(chan struct{})
	go func() { defer close(done); c.follow(ctx, open) }()
	shows := func(text string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if got, _, _ := c.quiet.since(0); strings.Contains(string(got), text) {
				return
			} else if time.Now().After(end) {
				t.Fatalf("%q", got)
			}
		}
	}
	shows("it is a terminal")
	c.press([]byte("keys\n"))
	shows("got keys")
	cmd.Wait()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("it still reads the console of a program that has ended")
	}
}

func init() { log.SetFlags(log.Lmicroseconds) }
