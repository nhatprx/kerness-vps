package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"vps-control/internal/elevate"
	"vps-control/internal/hostupdate"
	"vps-control/internal/release"
	"vps-control/internal/terminal"
)

// The programs in these tests are copies of this test, and they really replace and start each other. What comes after the
// end of a program does no harm, so there each of them has its version.
const versionMark = "\n@@version "

const v1, v2, v3 = "1.9.0", "1.10.0", "1.11.0"

func programOf(t *testing.T, version string) []byte {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, versionMark+version...)
}

func versionOf(program string) string {
	raw, _ := os.ReadFile(program)
	_, version, _ := strings.Cut(string(raw[max(0, len(raw)-len(versionMark)-20):]), versionMark)
	return version
}

// updateWorld is what these programs have to know. Windows gives a service no variables of ours, so it is in a file.
type updateWorld struct {
	IsReal   bool   // with the services, folders and registry of this computer
	Folder   string // for what a test looks at, and otherwise also in place of the drive C:
	Registry string
	Role     string // what goes wrong with the new version
	// Of the server with the release.
	Keys, Address string
}

const worldVariable = "VPS_TEST_UPDATE_WORLD"

func worldFile() string {
	if path := os.Getenv(worldVariable); path != "" {
		return path
	}
	return filepath.Join(os.Getenv("ProgramData"), "vps-control-test.json")
}

func (u updateWorld) file(name string) string { return filepath.Join(u.Folder, name) }

func (u updateWorld) installer() (installer, error) {
	self, err := os.Executable()
	if err != nil {
		return installer{}, err
	}
	in := installer{}
	if u.IsReal {
		if in, err = newInstaller(nil); err != nil {
			return in, err
		}
	} else {
		in = installer{dir: u.file(`ProgramData\VPS Control`), powerShell: self, pc: pc{
			self: self, temp: u.file("temp"), root: func(letter string) string { return u.file("drive " + letter) }, isPresent: func(string) bool { return false }, programFiles: u.file("Program Files"), machine: hive{registry.CURRENT_USER, u.Registry + `\machine\`},
			isElevated:  func() bool { return true },
			privateDir:  func(path, _ string) error { return os.MkdirAll(path, 0o700) },
			ownDir:      func(path string) error { return errors.New("an update needs nothing in the folder of setup") },
			letGo:       func() {},
			openConnect: openConnect,
			isOurs:      statIsOurs,
			service:     func(string) (string, error) { raw, err := os.ReadFile(u.file("state")); return string(raw), err },
			restartAgent: func(context.Context) error {
				if versionOf(filepath.Join(in.agentDir(), "vps-agent.exe")) == "" {
					return errors.New("the agent does not start")
				}
				return os.WriteFile(u.file("state"), []byte("running"), 0o600)
			},
			registerUpdater: func(program string) error {
				switch u.Role {
				case "the updater fails":
					return errors.New("no more services")
				case "hangs at the end":
					return u.hang()
				}
				return os.WriteFile(u.file("updater"), []byte(program), 0o600)
			},
			reader: readerParts{restart: func(context.Context) error {
				return errors.New("the service for the temperature is broken") // and that never stops an update
			}},
			tellPrograms: func() {
				if u.Role == "hangs in the last steps" {
					_ = u.hang()
				}
			},
		}}
	}
	in.pc.ownFile = func(name string) ([]byte, error) {
		if u.Role == "no command" {
			return nil, errors.New("the virus scanner has it")
		}
		return []byte(name + " of " + release.Version), nil
	}
	in.pc.agentProgram = func(folder string) (string, error) {
		if filepath.Base(filepath.Dir(folder)) != "Program Files" { // others could have rights to any other one
			return "", errors.New("unpacked the agent to " + folder)
		}
		raw, err := os.ReadFile(self)
		program := filepath.Join(folder, "vps-agent.exe")
		return program, errors.Join(err, os.WriteFile(program, raw, 0o700))
	}
	return in, nil
}

// stay starts a program that would run for a long time, and that nobody waits for.
func (u updateWorld) stay() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "stay")
	cmd.Stderr = os.Stderr // so that whoever reads our output waits for it too
	if err := cmd.Start(); err != nil {
		return err
	}
	return os.WriteFile(u.file("stays"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
}

func (u updateWorld) hang() error {
	if err := u.stay(); err != nil {
		return err
	}
	time.Sleep(time.Hour)
	return nil
}

// playProgram is for a copy of this test that one of our programs has started. It does not return then.
func playProgram(args []string) {
	if !slices.Contains([]string{"programs", "service", "update", "-no-wait", "agent", "stay", "version"}, args[0]) {
		return
	}
	if args[0] == "version" {
		self, _ := os.Executable()
		fmt.Println(versionOf(self))
		os.Exit(0)
	}
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if args[0] == "stay" {
		time.Sleep(time.Hour)
		os.Exit(0)
	}
	if args[0] == "agent" {
		if err := svc.Run(agentService, agentForTest{}); err != nil {
			fail(err)
		}
		os.Exit(0)
	}
	var u updateWorld
	raw, err := os.ReadFile(worldFile())
	if err := errors.Join(err, json.Unmarshal(raw, &u)); err != nil {
		fail(err)
	}
	self, _ := os.Executable()
	release.Version = versionOf(self)
	release.UseForTest(u.Keys, u.Address)
	in, err := u.installer()
	if err != nil {
		fail(err)
	}
	if args[0] == "update" { // see TestTheCommandReplacesItsOwnProgram
		in.pc.ownDir = func(path string) error { return os.MkdirAll(path, 0o700) }
		in.pc.startUpdater = func() error {
			cmd := exec.Command(filepath.Join(in.programDir(), setupFile), "service", lookNow)
			cmd.Stderr = os.Stderr
			in.pc.startUpdater = nil // only once
			return cmd.Start()
		}
	}
	switch {
	case args[0] == "-no-wait":
		if err := u.agentInstaller(in, args[1:]); err != nil {
			fail(err)
		}
	case args[0] == "service" && !u.IsReal:
		if err := in.runUpdate(context.Background(), slices.Contains(args, lookNow)); err != nil {
			fail(err)
		}
	default: // as in main
		in.screen = terminal.Open(product)
		code, err := appOn(in, in.screen).run(context.Background(), args)
		if err != nil {
			in.screen.Fail("Stopped", err)
		}
		os.Exit(code)
	}
	os.Exit(0)
}

// agentInstaller does what the installer of vps-agent does, or fails like it.
func (u updateWorld) agentInstaller(in installer, args []string) error {
	ctx := context.Background()
	switch got := strings.Join(args, " "); {
	case u.Role == "by hand":
		return os.WriteFile(u.file("options"), []byte(got), 0o600)
	case got != "-vm vps -update":
		return fmt.Errorf("vps-agent got %q", got)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if u.IsReal {
		_, err = withService(agentService, func(s *mgr.Service) error { return stopService(ctx, s, agentStopsWithin) })
	} else {
		err = os.WriteFile(u.file("state"), []byte("stopped"), 0o600)
	}
	err = errors.Join(err, hostupdate.Replace(self, filepath.Join(in.agentDir(), "vps-agent.exe")),
		os.WriteFile(filepath.Join(in.agentDir(), "hyperv.ps1"), []byte("script of "+release.Version), 0o600))
	if err != nil {
		return err
	}
	switch u.Role {
	case "the agent fails":
		fmt.Fprintln(os.Stderr, strings.Repeat("a warning ", 300)) // the dashboard gets no text that is too long
		return errors.New("the VPS does not answer")
	case "the agent does not run":
		return nil
	case "hangs":
		return u.hang()
	case "something stays":
		if err := u.stay(); err != nil {
			return err
		}
	}
	return in.pc.restartAgent(ctx)
}

// --- What a test sees of it

type updateTest struct {
	installer
	updateWorld
	t       *testing.T
	publish func(version string)
}

func newUpdateTest(t *testing.T, role string) *updateTest {
	t.Helper()
	u := &updateTest{t: t, updateWorld: updateWorld{Folder: t.TempDir(), Role: role, Registry: fmt.Sprintf(`Software\vps-control-test-%d-%d`, os.Getpid(), time.Now().UnixNano())}}
	t.Cleanup(func() { deleteKey(u.Registry) })
	t.Setenv(worldVariable, u.file("world.json"))
	u.serve()
	u.save()
	u.install()
	write(t, u.file("state"), "running")
	setValue(t, u.pc.machine, appsKey, "DisplayVersion", v1)
	setPath(t, u.pc.machine, usualPath, registry.EXPAND_SZ)
	t.Setenv(fakeAnswers, "{}")
	t.Setenv(fakeState, u.file("windows"))
	u.machine(startsWithWindows)
	return u
}

// machine is the one of the VPS, and what Hyper-V does with it at the start of Windows.
func (u *updateTest) machine(auto string) {
	u.t.Helper()
	raw, err := json.Marshal(windowsState{Machines: []fakeMachine{{ID: "1", Name: "renamed", State: "Running", Path: filepath.Join(u.dir, usualName, usualName), Auto: auto}}})
	if err != nil {
		u.t.Fatal(err)
	}
	write(u.t, u.file("windows"), string(raw))
}

func (u *updateTest) save() {
	u.t.Helper()
	raw, err := json.Marshal(u.updateWorld)
	if err != nil {
		u.t.Fatal(err)
	}
	write(u.t, worldFile(), string(raw))
}

// install puts version 1.9.0 where an installation has it.
func (u *updateTest) install() {
	u.t.Helper()
	in, err := u.updateWorld.installer()
	if err != nil {
		u.t.Fatal(err)
	}
	u.installer = in
	before := release.Version
	release.Version = v1
	u.t.Cleanup(func() { release.Version = before })
	old := string(programOf(u.t, v1))
	for path, content := range map[string]string{
		filepath.Join(u.agentDir(), "vps-agent.exe"): old, filepath.Join(u.programDir(), setupFile): old,
		filepath.Join(u.agentDir(), "hyperv.ps1"): "script of " + v1, filepath.Join(u.agentDir(), "agent.json"): "{}", filepath.Join(u.agentDir(), agentKey): "a key",
	} {
		write(u.t, path, content)
	}
}

// serve is GitHub, with one signed release at a time.
func (u *updateTest) serve() {
	u.t.Helper()
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		u.t.Fatal(err)
	}
	name := release.Program("vps-setup", "windows", "amd64")
	var program, list []byte
	u.publish = func(version string) {
		u.t.Helper()
		program = programOf(u.t, version)
		sum := sha256.Sum256(program)
		list, err = release.Seal(release.Release{Version: version, Notes: "Better", Files: map[string]release.File{name: {Size: int64(len(program)), SHA256: hex.EncodeToString(sum[:])}}}, key)
		if err != nil {
			u.t.Fatal(err)
		}
	}
	u.publish(v2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch path.Base(r.URL.Path) {
		case release.ManifestFile:
			w.Write(list)
		case name:
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(program))
		default:
			http.NotFound(w, r)
		}
	}))
	u.t.Cleanup(server.Close)
	u.Keys, u.Address = base64.StdEncoding.EncodeToString(public)+"\n", server.URL
	u.t.Cleanup(release.UseForTest(u.Keys, u.Address))
}

// has checks which version of everything is there, and how the last update went.
func (u *updateTest) has(version string, stage hostupdate.Stage, why string) {
	u.t.Helper()
	agent, installed := versionOf(filepath.Join(u.agentDir(), "vps-agent.exe")), versionOf(filepath.Join(u.programDir(), setupFile))
	script, _ := os.ReadFile(filepath.Join(u.agentDir(), "hyperv.ps1"))
	shown, _ := u.pc.machine.value(appsKey, "DisplayVersion")
	if agent != version || installed != version || string(script) != "script of "+version || shown != version {
		u.t.Errorf("agent %s, setup %s, %s, in Apps %s; want %s", agent, installed, script, shown, version)
	}
	s, err := hostupdate.ReadStatus(u.programDir())
	if err != nil || s == nil || s.Stage != stage || !strings.Contains(s.Error, why) || len(s.Error) > 2*longestReason {
		u.t.Errorf("status %+v, %v; want %s %s", s, err, stage, why)
	}
	if state, err := u.pc.service(agentService); state != "running" || err != nil {
		u.t.Errorf("the agent: %s, %v", state, err)
	}
	if exists(filepath.Join(u.updateDir(), "previous")) {
		u.t.Error("the way back is still there")
	}
}

// waitFor waits until one of the programs has come this far.
func (u *updateTest) waitFor(what string, is func() bool) {
	u.t.Helper()
	for deadline := time.Now().Add(3 * time.Minute); !is(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			u.t.Fatalf("waited for %s in vain", what)
		}
	}
}

func (u *updateTest) hangs() bool {
	return exists(u.file("stays")) && exists(filepath.Join(u.updateDir(), "previous"))
}

// nothingRuns is about the program that the new version has started, and that must not go on without it.
func (u *updateTest) nothingRuns() {
	u.t.Helper()
	raw, err := os.ReadFile(u.file("stays"))
	if err != nil {
		u.t.Fatal(err)
	}
	id, _ := strconv.Atoi(string(raw))
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(id))
	if err != nil {
		return // has ended
	}
	defer windows.CloseHandle(process)
	if event, _ := windows.WaitForSingleObject(process, 0); event != windows.WAIT_OBJECT_0 {
		u.t.Error("a program of the new version still runs")
	}
}

func TestUpdateOfThePrograms(t *testing.T) {
	for _, tc := range []struct {
		role         string
		stage        hostupdate.Stage
		why          string
		isRegistered bool // which is the last thing that the new version does
	}{
		{"works", hostupdate.Done, "", true},
		{"something stays", hostupdate.Done, "", true},
		{"the agent fails", hostupdate.Undone, "the VPS does not answer", false},
		{"the agent does not run", hostupdate.Undone, "VPS Agent does not run", true},
		{"the updater fails", hostupdate.Undone, "no more services", false},
	} {
		t.Run(tc.role, func(t *testing.T) {
			u := newUpdateTest(t, tc.role)
			if err := u.runUpdate(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			want := v1
			if tc.stage == hostupdate.Done {
				want = v2
			}
			u.has(want, tc.stage, tc.why)
			program, _ := os.ReadFile(u.file("updater"))
			if isRegistered := string(program) == filepath.Join(u.programDir(), setupFile); isRegistered != tc.isRegistered {
				t.Errorf("registered %q", program)
			}
			if left, _ := filepath.Glob(filepath.Join(u.pc.programFiles, temporary+"*")); len(left) > 0 {
				t.Errorf("left %s", left)
			}
			if tc.role == "something stays" {
				u.nothingRuns()
			}
			if key, _ := os.ReadFile(filepath.Join(u.agentDir(), agentKey)); string(key) != "a key" {
				t.Errorf("the key is now %q", key)
			}
			release.Version = want                                 // of the program that is installed now
			if err := u.runUpdate(t.Context(), true); err != nil { // the VPS asks again at once
				t.Fatal(err)
			}
			u.has(want, hostupdate.Refused, "only a moment ago")
		})
	}
}

// Windows shuts down, or somebody stops the service.
func TestUpdateIsStopped(t *testing.T) {
	u := newUpdateTest(t, "hangs")
	requests, answers, ended := make(chan svc.ChangeRequest), make(chan svc.Status, 5), make(chan uint32)
	go func() {
		_, code := updates{u.runUpdate}.Execute([]string{updaterService, lookNow}, requests, answers)
		ended <- code
	}()
	if s := <-answers; s.State != svc.Running || s.Accepts != svc.AcceptStop|svc.AcceptShutdown {
		t.Errorf("%+v", s)
	}
	u.waitFor("the installation", u.hangs)
	requests <- svc.ChangeRequest{Cmd: svc.Stop}
	if s := <-answers; s.State != svc.StopPending || s.WaitHint == 0 {
		t.Errorf("%+v", s)
	}
	if code := <-ended; code != 0 {
		t.Errorf("%d", code)
	}
	u.nothingRuns()
	u.has(v1, hostupdate.Undone, "The update was stopped")
}

// The start of Windows must not look for a new version. Only the agent asks for that.
func TestStartOfWindowsOnlyRepairs(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{{[]string{updaterService}, false}, {nil, false}, {[]string{updaterService, lookNow}, true}, {[]string{updaterService, "something"}, false}} {
		got := !tc.want
		isOwn, code := updates{func(_ context.Context, now bool) error { got = now; return errors.New("no") }}.Execute(tc.args, nil, make(chan svc.Status, 1))
		if got != tc.want || !isOwn || code != 1 {
			t.Errorf("%q: %v, %v %d", tc.args, got, isOwn, code)
		}
	}
	u := newUpdateTest(t, "works")
	setValue(t, u.pc.machine, appsKey, "DisplayVersion", "wrong since a power cut")
	if err := u.runUpdate(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if s, err := hostupdate.ReadStatus(u.programDir()); s != nil || err != nil {
		t.Errorf("%+v, %v", s, err)
	}
	if shown, _ := u.pc.machine.value(appsKey, "DisplayVersion"); shown != v1 {
		t.Errorf("in Apps %s", shown)
	}
}

// A power cut ends everything at once. The program that starts next is the installed one, which can be the new one by then.
func TestPowerCutInAnUpdate(t *testing.T) {
	for role, installed := range map[string]string{"hangs": v1, "hangs at the end": v2} {
		t.Run(role, func(t *testing.T) {
			u := newUpdateTest(t, role)
			program := filepath.Join(u.programDir(), setupFile)
			cmd := exec.Command(program, "service", lookNow)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			u.waitFor("the installation", u.hangs)
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			u.waitFor("the end of all programs", func() bool {
				return versionOf(program) == installed && exists(filepath.Join(u.updateDir(), "previous"))
			})
			time.Sleep(200 * time.Millisecond) // Windows ends the others a moment later
			u.nothingRuns()
			if got := versionOf(filepath.Join(u.agentDir(), "vps-agent.exe")); got != v2 {
				t.Fatalf("the test does not work: agent %s", got)
			}
			if out, err := exec.Command(program, "service").CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			if left, _ := filepath.Glob(filepath.Join(u.pc.programFiles, temporary+"*")); len(left) > 0 { // each cut would add one more
				t.Errorf("left %s", left)
			}
			// The new one has put another one in its own place, and says so in the list of apps.
			u.has(v1, hostupdate.Undone, "The update was interrupted")
		})
	}
}

// Whoever opens the installer has the last word. Meanwhile no update starts.
func TestTakeOver(t *testing.T) {
	w := newWorld(t)
	done, err := w.takeOver()
	if err != nil || exists(w.dir) {
		t.Fatalf("on a computer without an updater: %v, made its folder: %v", err, exists(w.dir))
	}
	done()

	u := newUpdateTest(t, "works")
	write(t, filepath.Join(u.updateDir(), "previous", "files.json"), `{"version":"1.10.0","from":"1.9.0","files":[]}`)
	write(t, filepath.Join(u.programDir(), hostupdate.StatusFile), `{"stage":"undone","error":"an old story"}`)
	if done, err = u.takeOver(); err != nil {
		t.Fatal(err)
	}
	if _, err := u.takeOver(); !errors.Is(err, hostupdate.ErrBusy) {
		t.Errorf("two installers: %v", err)
	}
	if err := u.runUpdate(t.Context(), true); !errors.Is(err, hostupdate.ErrBusy) {
		t.Errorf("an update meanwhile: %v", err)
	}
	if s, err := hostupdate.ReadStatus(u.programDir()); s != nil || err != nil || exists(filepath.Join(u.updateDir(), "previous")) {
		t.Errorf("the update before is still there: %+v, %v", s, err)
	}
	done()
	if err := u.runUpdate(t.Context(), true); err != nil {
		t.Error(err)
	}
	u.has(v2, hostupdate.Done, "")
}

// cutOffUpdate is what an update leaves in a power cut. isTakenOver is true while an installation by hand is at work, and then
// nothing of that update is left.
func (w *world) cutOffUpdate() (isTakenOver func() bool) {
	previous, status := filepath.Join(w.updateDir(), "previous"), filepath.Join(w.programDir(), hostupdate.StatusFile)
	write(w.t, filepath.Join(previous, "files.json"), `{"version":"1.10.0","from":"1.9.0","files":[]}`)
	write(w.t, status, `{"stage":"installing"}`)
	return func() bool {
		done, err := hostupdate.TakeOver(w.updateDir())
		if err == nil {
			done()
		}
		return errors.Is(err, hostupdate.ErrBusy) && !exists(previous) && !exists(status)
	}
}

// Otherwise the updater would put the old programs back over the new ones at the next start of Windows.
func TestAnInstallationTakesOver(t *testing.T) {
	w, _ := newWorldToInstall(t)
	isTakenOver, asked := w.cutOffUpdate(), false
	w.pc.restart = func() error {
		if asked = true; !isTakenOver() {
			t.Error("add leaves the update as it is")
		}
		return errRestart
	}
	if code, err, shown := w.run("add", append(newAnswers, exchange{"Press Enter to restart now", "\n"})...); !asked {
		t.Fatalf("%d, %v\n%s", code, err, shown)
	}

	w, _ = newWorldToInstall(t)
	w.own(w.dir, w.drive("V"))
	w.state.Feature, w.state.Fails = "Enabled", "start" // which is the next thing after it
	w.machine("V", usualName)
	w.save()
	for _, file := range []string{windowsKey, addressFile} {
		w.put(w.key(plan{Name: usualName}, file))
	}
	w.cutOffUpdate()
	code, err, shown := w.run("resume")
	if code != exitFailed || err == nil || exists(filepath.Join(w.updateDir(), "previous")) || exists(filepath.Join(w.programDir(), hostupdate.StatusFile)) {
		t.Errorf("resume leaves the update as it is: %d, %v\n%s", code, err, shown)
	}
}

// When a program is frozen, Windows waits for half a minute and then gives up.
func TestAFrozenServiceIsEnded(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers []error // the last one stays
		isEnded bool
		fails   bool
	}{
		{"stops", []error{nil, windows.ERROR_SERVICE_NOT_ACTIVE}, false, false},
		{"is still starting", []error{windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL, windows.ERROR_SERVICE_NOT_ACTIVE}, false, false},
		{"frozen", []error{windows.ERROR_SERVICE_REQUEST_TIMEOUT}, true, false},
		{"does not end", []error{windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL}, true, false},
		{"not allowed", []error{windows.ERROR_ACCESS_DENIED}, false, true},
	} {
		isEnded := false
		err := stopOrEnd(t.Context(), func(svc.Cmd) (svc.Status, error) {
			err := tc.answers[0]
			if len(tc.answers) > 1 {
				tc.answers = tc.answers[1:]
			}
			return svc.Status{State: svc.StopPending}, err
		}, func() error { isEnded = true; return nil }, time.Second)
		if isEnded != tc.isEnded || (err != nil) != tc.fails {
			t.Errorf("%s: ended %v, %v", tc.name, isEnded, err)
		}
	}
}

// The command update is for people, and also brings the updater to installations that had none.
func TestUpdateByHand(t *testing.T) {
	w, _ := newWorldToInstall(t)
	w.state.Feature = "Enabled"
	w.machine("V", usualName)
	w.save()
	write(t, filepath.Join(w.agentDir(), agentKey), keyOf("this"))
	u := updateTest{t: t, updateWorld: updateWorld{Folder: t.TempDir(), Role: "by hand"}}
	t.Setenv(worldVariable, u.file("world.json"))
	u.save()
	other, err := u.updateWorld.installer()
	if err != nil {
		t.Fatal(err)
	}
	registered := ""
	isTakenOver := w.cutOffUpdate()
	w.pc.agentProgram, w.pc.registerUpdater = other.pc.agentProgram, func(program string) error {
		if registered = program; !isTakenOver() {
			t.Error("an update could start meanwhile, or put the old programs back later")
		}
		return nil
	}
	program := filepath.Join(w.programDir(), setupFile)
	write(t, program, string(programOf(t, v1)))
	runs := exec.Command(program, "stay") // as the updater can do there
	if err := runs.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runs.Process.Kill(); _ = runs.Wait() }()
	_, err, shown := w.run("update")
	wantError(t, err, "without vps-connect.exe in it") // this test has no more
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("something else failed too: %v\n%s", err, shown)
	}
	if options, _ := os.ReadFile(u.file("options")); string(options) != "-vm vps" { // so the agent looks at the limits and the network
		t.Errorf("vps-agent got %q", options)
	}
	if raw, _ := os.ReadFile(program); string(raw) != "x" || registered != program || !exists(w.updateDir()) {
		t.Errorf("%q in place, registered %q", raw, registered)
	}
}

func TestLogOfTheUpdaterStaysShort(t *testing.T) {
	path := filepath.Join(t.TempDir(), updateLog)
	for size, want := range map[int]int64{100: 100, 2 << 20: 0} {
		write(t, path, strings.Repeat("x", size))
		file, err := openLog(path)
		if err != nil {
			t.Fatal(err)
		}
		if info, err := file.Stat(); err != nil || info.Size() != want {
			t.Errorf("%d bytes, %v; want %d", info.Size(), err, want)
		}
		file.Close()
	}
}

// checkRights looks at every entry, because one more would be too much.
func checkRights(t *testing.T, rights *windows.SECURITY_DESCRIPTOR) {
	t.Helper()
	list, _, err := rights.DACL()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]windows.ACCESS_MASK{}
	for i := range uint32(list.AceCount) {
		var one *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(list, i, &one); err != nil {
			t.Fatal(err)
		}
		if one.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Errorf("an entry of the type %d", one.Header.AceType)
		}
		got[(*windows.SID)(unsafe.Pointer(&one.SidStart)).String()] |= one.Mask
	}
	const system, administrators = "S-1-5-18", "S-1-5-32-544"
	want := map[string]windows.ACCESS_MASK{system: windows.SERVICE_ALL_ACCESS, administrators: windows.SERVICE_ALL_ACCESS,
		elevate.ServiceSID(agentService): windows.SERVICE_START | windows.SERVICE_QUERY_STATUS}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("rights %#x\nwant   %#x", got, want)
	}
}

func TestRightsOfTheUpdater(t *testing.T) {
	rights, err := windows.SecurityDescriptorFromString(updaterRights())
	if err != nil {
		t.Fatal(err)
	}
	checkRights(t, rights)
}

// --- Once with real services

// realService is set only where this test may change the computer: on one of GitHub, which is thrown away afterwards. There
// it needs administrator rights.
const realService = "VPS_TEST_REAL_SERVICE"

func TestRealService(t *testing.T) {
	if os.Getenv(realService) != "1" {
		t.Skip("this registers services and installs programs. It runs only with " + realService + "=1, on a computer that is thrown away")
	}
	if elevate.IsNeeded() {
		t.Fatal("this needs administrator rights")
	}
	u := &updateTest{t: t, updateWorld: updateWorld{IsReal: true, Folder: t.TempDir(), Role: "works"}}
	in, err := u.updateWorld.installer()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{agentService, updaterService} {
		if state, err := serviceState(name); state != "" || err != nil {
			t.Fatalf("there is a service %s already: %s, %v", name, state, err)
		}
	}
	if exists(in.dir) || exists(in.programDir()) || exists(in.agentDir()) {
		t.Fatal("VPS Control is installed here, and this test would remove it")
	}
	t.Setenv(worldVariable, "")
	t.Cleanup(func() { _ = os.Remove(worldFile()) })
	t.Cleanup(func() { _ = errors.Join(removeUpdater(), removeAgentForTest(in)) }) // also when it fails halfway
	pathBefore := pathNow(t, in.pc.machine)
	u.serve()
	u.save()
	u.install()
	u.pc.self = filepath.Join(u.Folder, "download.exe")
	write(t, u.pc.self, string(programOf(t, v1)))
	_ = u.pc.own.Close() // it is this test, and not the version above
	u.pc.own = nil
	own := folders{machine: u.pc.machine, held: map[string]windows.Handle{}}
	u.pc.ownDir, u.pc.isOurs = own.own, own.isOurs

	u.deletesAProfile()
	addAgentForTest(t, filepath.Join(u.agentDir(), "vps-agent.exe"))
	for range 2 { // each update registers it again
		if err := errors.Join(u.prepare(), u.register(), u.addUpdater()); err != nil {
			t.Fatal(err)
		}
	}
	for path, handle := range own.held { // as at the end of setup, or nobody could delete the folder below
		windows.CloseHandle(handle)
		delete(own.held, path)
	}
	updater := openForTest(t, updaterService)
	config, err := updater.Config()
	if want := `"` + filepath.Join(u.programDir(), setupFile) + `" service`; err != nil || config.BinaryPathName != want || config.ServiceStartName != "LocalSystem" ||
		config.StartType != mgr.StartAutomatic || !config.DelayedAutoStart {
		t.Errorf("%+v, %v", config, err)
	}
	rights, err := windows.GetSecurityInfo(updater.Handle, windows.SE_SERVICE, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	checkRights(t, rights)

	ends := func() bool { s, err := updater.Query(); return err == nil && s.State == svc.Stopped }
	again := func(version, role string) {
		t.Helper()
		u.publish(version)
		u.Role = role
		u.save()
		_ = os.Remove(u.file("stays"))
		if err := os.Remove(filepath.Join(u.updateDir(), "tried")); err != nil { // it would refuse the next 10 minutes
			t.Fatal(err)
		}
	}
	log := func() string { raw, _ := os.ReadFile(filepath.Join(u.updateDir(), updateLog)); return string(raw) }

	// The agent asks for it, with the few rights that it has.
	if err := restartWith(agentService, askForUpdate); err != nil {
		t.Fatal(err)
	}
	u.waitFor("the update", func() bool {
		s, _ := hostupdate.ReadStatus(u.programDir())
		var problem uint32 // nothing may keep this service open, or Windows would not delete it below
		_, _ = withService(agentService, func(s *mgr.Service) error {
			status, err := s.Query()
			problem = status.ServiceSpecificExitCode
			return err
		})
		if problem != 0 {
			t.Fatalf("the agent: %s", agentProblems[problem])
		}
		return s != nil && s.Stage != hostupdate.Downloading && s.Stage != hostupdate.Installing && ends()
	})
	u.has(v2, hostupdate.Done, "")
	path := string(utf16.Decode(withEntry(utf16.Encode([]rune(pathBefore)), u.commandDir())))
	u.hasCommand("vps.exe of "+v2, path)
	onlyAdministratorsWrite(t, u.commandDir())
	onlyAdministratorsWrite(t, u.commandPath())

	again(v3, "the agent fails")
	if err := updater.Start(lookNow); err != nil {
		t.Fatal(err)
	}
	u.waitFor("the end of the service", ends)
	u.has(v2, hostupdate.Undone, "the VPS does not answer")

	turnOn(t, "SeDebugPrivilege") // the updater is a part of the system, and this test is not. It also ends programs of other accounts
	again(v3, "hangs")
	if err := updater.Start(lookNow); err != nil {
		t.Fatal(err)
	}
	u.waitFor("the installation", u.hangs)
	if err := endService(updater); err != nil { // as a power cut does it
		t.Fatal(err)
	}
	u.waitFor("the end of the service", ends)
	time.Sleep(time.Second)
	u.nothingRuns()
	if err := updater.Start(); err != nil { // as Windows does it
		t.Fatal(err)
	}
	u.waitFor("the end of the service", ends)
	u.has(v2, hostupdate.Undone, "The update was interrupted")
	u.hasCommand("vps.exe of "+v2, path)
	if t.Failed() {
		t.Log(log())
	}

	restartsAFrozenService(t)
	updater.Close()
	u.removesWithAHeldProfile()
	u.hasCommand("", pathBefore)
}

// onlyAdministratorsWrite is about what everybody runs as vps, also somebody with more rights than others.
func onlyAdministratorsWrite(t *testing.T, path string) {
	t.Helper()
	rights, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := rights.DACL()
	if err != nil {
		t.Fatal(err)
	}
	mayRun := false
	for i := range uint32(list.AceCount) {
		var one *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(list, i, &one); err != nil {
			t.Fatal(err)
		}
		switch sid := (*windows.SID)(unsafe.Pointer(&one.SidStart)); {
		case sid.IsWellKnown(windows.WinLocalSystemSid), sid.IsWellKnown(windows.WinBuiltinAdministratorsSid):
		case sid.IsWellKnown(windows.WinBuiltinUsersSid) && one.Mask&^(windows.FILE_GENERIC_READ|windows.FILE_GENERIC_EXECUTE|windows.GENERIC_READ|windows.GENERIC_EXECUTE) == 0:
			mayRun = true
		default:
			t.Errorf("%s: %s", path, rights)
		}
	}
	if !mayRun {
		t.Errorf("nobody else can run %s: %s", path, rights)
	}
}

// restartsAFrozenService is what the updater has to do when the new agent hangs.
func restartsAFrozenService(t *testing.T) {
	t.Helper()
	agent := openForTest(t, agentService)
	defer agent.Close()
	before, err := agent.Query()
	if err == nil {
		err = freeze(before.ProcessId)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := restartAgent(t.Context()); err != nil {
		t.Fatalf("a frozen service: %v", err)
	}
	if after, err := agent.Query(); err != nil || after.State != svc.Running || after.ProcessId == before.ProcessId {
		t.Errorf("the frozen service: %+v, %v", after, err)
	}
}

// removesWithAHeldProfile uses the real vps-agent.
func (u *updateTest) removesWithAHeldProfile() {
	t := u.t
	t.Helper()
	built := filepath.Join(t.TempDir(), agentProgram)
	if out, err := exec.Command("go", "build", "-o", built, "vps-control/cmd/vps-agent").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	u.pc.hasOwn = func(name string) bool { return name == agentProgram }
	u.pc.runOwn = func(name string, args ...string) error {
		dir, err := u.pc.newFolder() // others must not be able to change it
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		program := filepath.Join(dir, name)
		if err := hostupdate.Replace(built, program); err != nil {
			return err
		}
		out, err := exec.Command(program, args...).CombinedOutput()
		if t.Logf("%s %q: %s", name, args, out); err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	sid := elevate.ServiceSID(agentService)
	hasProfile := func() bool {
		t.Helper()
		has, err := u.pc.machine.has(profileList + `\` + sid)
		if err != nil {
			t.Fatal(err)
		}
		return has
	}
	removes := func(isLater bool) {
		t.Helper()
		for _, args := range []string{"uninstall --yes", "uninstall --check"} {
			s, shown := talk(t)
			u.screen = s
			code, err := appOn(u.installer, s).run(t.Context(), strings.Fields(args))
			want := exitGone
			if strings.HasSuffix(args, "--check") {
				want = exitDone
			}
			if code != want || err != nil || strings.Contains(shown(), goesAtRestart) != isLater {
				t.Errorf("%s, the profile goes later %v: %d, %v\n%s", args, isLater, code, err, shown())
			}
		}
		if goes, err := elevate.GoesAtRestart(agentService); goes != isLater || err != nil || hasProfile() != isLater {
			t.Errorf("left to the next start: %v, %v, profile %v", goes, err, hasProfile())
		}
	}
	// As long as somebody has a key in it open, Windows does not close this part of the registry.
	held, err := registry.OpenKey(registry.USERS, sid, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("the service has no profile: %v", err)
	}
	defer held.Close()
	removes(true)

	// Installed again before the restart. The task comes, sees the service and goes.
	program := filepath.Join(u.agentDir(), agentProgram)
	write(t, program, string(programOf(t, v1)))
	addAgentForTest(t, program)
	runTheTask(u, agentService)
	if state, err := serviceState(agentService); state != "running" || err != nil || !hasProfile() || !exists(filepath.Join(u.pc.profiles, agentService)) {
		t.Errorf("the new service is %s, %v, profile %v", state, err, hasProfile())
	}
	removes(true)

	// Windows may keep it all the same. Then the task stays, as on a real PC, and the next start has to do it.
	held.Close()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		if isLoaded, _ := u.pc.users.has(sid); !isLoaded {
			t.Log("Windows has let go of the profile without a restart")
			runTheTask(u, agentService)
			if hasProfile() || exists(filepath.Join(u.pc.profiles, agentService)) {
				t.Error("the task has left something")
			}
			return
		}
	}
	t.Log("Windows keeps the profile of a service open after its end")
}

// runTheTask does now what the next start of Windows does, and waits until the task has deleted itself.
func runTheTask(u *updateTest, service string) {
	u.t.Helper()
	if out, err := exec.Command("schtasks.exe", "/Run", "/TN", service+" profile").CombinedOutput(); err != nil {
		u.t.Fatalf("%v %s", err, out)
	}
	u.waitFor("the task for the profile", func() bool { goes, err := elevate.GoesAtRestart(service); return !goes && err == nil })
}

// deletesAProfile is about one that Windows does not have open, as after a restart, and that has a link in it.
func (u *updateTest) deletesAProfile() {
	t := u.t
	t.Helper()
	const service = "vps-control-test"
	sid := elevate.ServiceSID(service)
	sid16, _ := windows.UTF16PtrFromString(sid)
	name, _ := windows.UTF16PtrFromString(service)
	path := make([]uint16, windows.MAX_PATH)
	userenv := windows.NewLazySystemDLL("userenv.dll")
	if code, _, _ := userenv.NewProc("CreateProfile").Call(uintptr(unsafe.Pointer(sid16)), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&path[0])), uintptr(len(path))); code != 0 {
		t.Fatalf("Could not make a profile: %#x", code)
	}
	folder, other := windows.UTF16ToString(path), t.TempDir()
	write(t, filepath.Join(other, "file"), "x")
	link(t, filepath.Join(folder, "AppData", "link"), other)
	if err := elevate.DeleteProfileAtRestart(service, folder); err != nil {
		t.Fatal(err)
	}
	if goes, err := elevate.GoesAtRestart(service); !goes || err != nil {
		t.Fatalf("there is no task: %v", err)
	}
	// A look without administrator rights has to see it too. 4 is DACL_SECURITY_INFORMATION.
	rights, err := exec.Command(u.powerShell, "-NoProfile", "-NonInteractive", "-Command",
		"$s = New-Object -ComObject Schedule.Service; $s.Connect(); $s.GetFolder('\\').GetTask('"+service+" profile').GetSecurityDescriptor(4)").CombinedOutput()
	if err != nil || !strings.Contains(string(rights), ";;;AU)") {
		t.Errorf("not everybody can see the task: %v %s", err, rights)
	}
	runTheTask(u, service)
	if has, err := u.pc.machine.has(profileList + `\` + sid); has || err != nil || exists(folder) {
		t.Errorf("the profile is still there: %v, %v, %s: %v", has, err, folder, exists(folder))
	}
	if !exists(filepath.Join(other, "file")) {
		t.Error("the task followed a link")
	}
}

func turnOn(t *testing.T, privilege string) {
	t.Helper()
	name, _ := windows.UTF16PtrFromString(privilege)
	var token windows.Token
	var state windows.Tokenprivileges
	state.PrivilegeCount = 1
	state.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token)
	if err == nil {
		defer token.Close()
		err = windows.LookupPrivilegeValue(nil, name, &state.Privileges[0].Luid)
	}
	if err == nil {
		err = windows.AdjustTokenPrivileges(token, false, &state, 0, nil, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func freeze(process uint32) error {
	list, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(list)
	suspend := windows.NewLazySystemDLL("kernel32.dll").NewProc("SuspendThread")
	entry, count := windows.ThreadEntry32{}, 0
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Thread32First(list, &entry); err == nil; err = windows.Thread32Next(list, &entry) {
		if entry.OwnerProcessID != process {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		result, _, err := suspend.Call(uintptr(thread))
		windows.CloseHandle(thread)
		if uint32(result) == 0xffffffff {
			return err
		}
		count++
	}
	if count == 0 {
		return errors.New("it has no threads")
	}
	return nil
}

func openForTest(t *testing.T, name string) *mgr.Service {
	t.Helper()
	manager, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { service.Close() })
	return service
}

func restartWith(name string, args ...string) error {
	_, err := withService(name, func(s *mgr.Service) error {
		return errors.Join(stopService(context.Background(), s, agentStopsWithin), s.Start(args...))
	})
	return err
}

// addAgentForTest registers the service of the agent under its real account, which is what the rights of the updater are for.
func addAgentForTest(t *testing.T, program string) {
	t.Helper()
	manager, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Disconnect()
	service, err := manager.CreateService(agentService, program, mgr.Config{StartType: mgr.StartManual, ServiceStartName: `NT SERVICE\` + agentService}, "agent")
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
}

// removeAgentForTest is for when the test stops before the real vps-agent has done it.
func removeAgentForTest(in installer) error {
	_, err := withService(agentService, func(s *mgr.Service) error {
		return errors.Join(stopService(context.Background(), s, agentStopsWithin), s.Delete())
	})
	if err != nil {
		return err
	}
	sid, err := windows.UTF16PtrFromString(elevate.ServiceSID(agentService))
	if err != nil {
		return err
	}
	deleteProfile := windows.NewLazySystemDLL("userenv.dll").NewProc("DeleteProfileW")
	err = patiently(func() error { return os.RemoveAll(in.agentDir()) })
	folder := filepath.Join(in.pc.profiles, agentService)
	if e := patiently(func() error {
		if ok, _, err := deleteProfile.Call(uintptr(unsafe.Pointer(sid)), 0, 0); ok == 0 && !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return err
		}
		return os.RemoveAll(folder)
	}); e != nil { // Windows still holds it. deploy/test-windows.ps1 comes next, and a profile without this task is a trace
		return errors.Join(err, e, elevate.DeleteProfileAtRestart(agentService, folder))
	}
	return errors.Join(err, elevate.KeepProfile(agentService))
}

const askForUpdate = "ask"

// agentProblems are what the agent has found, by exit code.
var agentProblems = map[uint32]string{1: "it cannot open the service manager", 2: "it could change the updater", 3: "it could stop the updater",
	4: "it could change its rights", 5: "it cannot open the updater", 6: "it cannot see how the updater is", 7: "it cannot start the updater"}

// agentForTest is the service vps-agent. It tries what it must not be able to do, and then asks for an update.
type agentForTest struct{}

func (agentForTest) Execute(args []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop}
	if slices.Contains(args, askForUpdate) {
		if problem := askTheUpdater(); problem != 0 {
			return true, problem
		}
	}
	for r := range requests {
		if r.Cmd == svc.Stop {
			break
		}
		status <- r.CurrentStatus
	}
	return false, 0
}

func askTheUpdater() (problem uint32) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 1
	}
	defer windows.CloseServiceHandle(manager)
	name, _ := windows.UTF16PtrFromString(updaterService)
	for i, rights := range []uint32{windows.SERVICE_CHANGE_CONFIG, windows.SERVICE_STOP, windows.WRITE_DAC} {
		if _, err := windows.OpenService(manager, name, rights); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return uint32(2 + i)
		}
	}
	service, err := windows.OpenService(manager, name, windows.SERVICE_START|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return 5
	}
	defer windows.CloseServiceHandle(service)
	var status windows.SERVICE_STATUS
	if windows.QueryServiceStatus(service, &status) != nil {
		return 6
	}
	now, _ := windows.UTF16PtrFromString(lookNow)
	if windows.StartService(service, 1, &now) != nil {
		return 7
	}
	return 0
}

// Somebody has looked into the folder of setup with Explorer, which gives him rights there. The updater uses nothing in it.
func TestAnUpdateDoesNotNeedTheFolderOfSetup(t *testing.T) {
	w := newWorld(t)
	w.useRealFolders()
	w.own(w.dir)
	keys := w.key(plan{Name: usualName}, "")
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	deny(t, keys, forUsers)
	wantError(t, w.prepare(), keys)
	w.pc.letGo()
	if err := errors.Join(w.prepareUpdates(), w.replacePrograms(func(*terminal.Step) error { return nil })); err != nil {
		t.Error(err)
	}
}

// When the updater cannot even write its log, the dashboard says why.
func TestAnUpdateThatCannotBegin(t *testing.T) {
	for _, path := range []string{"", updateLog} { // the folder, or the log in it
		w := newWorld(t)
		thisIs(t, v1)
		if path == "" {
			w.put(w.updateDir())
		} else if err := os.MkdirAll(filepath.Join(w.updateDir(), path, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		err := w.runLogged(t.Context(), true)
		s, e := hostupdate.ReadStatus(w.programDir())
		if err == nil || e != nil || s == nil || s.Stage != hostupdate.Refused || s.From != v1 || !strings.Contains(s.Error, w.updateDir()) || s.At == 0 {
			t.Errorf("%q: %v, status %+v, %v", path, err, s, e)
		}
	}
}
