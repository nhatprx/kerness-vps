package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"vps-control/internal/hostkey"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// ubuntu answers in place of the internet, with a small image and its right checksum.
func ubuntu(t *testing.T) {
	before, disk := http.DefaultClient, image()
	t.Cleanup(func() { http.DefaultClient = before })
	http.DefaultClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if !strings.HasPrefix(r.URL.Host, "cloud-images.") {
			return nil, errors.New("nobody answers")
		}
		content := disk
		if strings.HasSuffix(r.URL.Path, "SHA256SUMS") {
			content = fmt.Appendf(nil, "%x *ubuntu-26.04-server-cloudimg-amd64.img\n", sha256.Sum256(disk))
		}
		return &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(content)), Body: io.NopCloser(bytes.NewReader(content)), Request: r}, nil
	})}
}

// newWorldWithVPS has the main VPS on the drive of Windows, with all that belongs to it. The only drive with room for another
// one is V. mainStays looks whether anything of the main one is different, apart from the key that VPS Connect uses.
func newWorldWithVPS(t *testing.T) (w *world, mainStays func(when string)) {
	t.Helper()
	quick(t)
	ubuntu(t)
	w, _ = newWorldToInstall(t)
	w.own(w.dir)
	w.state.Feature, w.state.HasSwitch, w.service, w.updater = "Enabled", true, "running", "stopped"
	folder := filepath.Join(w.dir, usualName)
	w.put(filepath.Join(folder, "disk.vhdx"), w.computerFile())
	w.state.Machines = []fakeMachine{{ID: "main", Name: usualName, State: "Running", Path: filepath.Join(folder, usualName)}}
	w.save()
	me := w.person(mySID)
	t.Setenv("AppData", filepath.Dir(me.roaming))
	agentFile, device := filepath.Join(w.agentDir(), agentKey), filepath.Join(me.roaming, firstKey)
	write(t, agentFile, keyOf("main"))
	write(t, device, ownKeyOf("me", "main"))
	w.put(filepath.Join(me.roaming, "vps-connect.exe"))
	// The main VPS has the keys of version 1.0.2, where one VPS was all that there was.
	if _, err := (hostkey.Store{Folder: w.dir, Agent: w.agentDir()}).Make(); err != nil {
		t.Fatal(err)
	}
	ssh, err := os.ReadFile(w.store(usualName).KeyFile())
	if err := errors.Join(err, w.register()); err != nil {
		t.Fatal(err)
	}
	// This plays the own installer of VPS Agent.
	w.pc.agentProgram = func(folder string) (string, error) {
		program := filepath.Join(folder, "play.cmd")
		return program, os.WriteFile(program, fmt.Appendf(nil, "@echo off\r\nset to=%s\r\nif \"%%~4\"==\"-another\" set to=%[1]s\\others\\%%~3\r\n"+
			">>\"%s\" echo %%*\r\nif not exist \"%%~dp0agent.conf\" exit /b 0\r\nif not exist \"%%to%%\" mkdir \"%%to%%\"\r\ncopy /y \"%%~dp0agent.conf\" \"%%to%%\" >nul\r\n",
			w.agentDir(), w.agentLog()), 0o600)
	}
	w.pc.restartAgent = func(context.Context) error { return nil }
	w.pc.registerUpdater = func(string) error { return nil }
	w.pc.follow = func(string, time.Duration, *terminal.Step) (netip.Addr, error) {
		return netip.MustParseAddr("192.0.2.8"), nil
	}
	w.pc.openConnect = func(_ context.Context, key, name string, _ *terminal.Step) error { // as cmd/vps-connect does it
		for _, k := range me.keysOf(append(w.clientsOf(vps{Folder: "web"}), w.clientsOf(vps{Folder: usualName, IsMain: true})...)) {
			if string(k.key) == key {
				name = k.name
			}
		}
		write(t, filepath.Join(me.roaming, name), key)
		write(t, filepath.Join(me.roaming, currentKey), name+"\n")
		return nil
	}
	return w, func(when string) {
		t.Helper()
		s := w.saved()
		if !slices.ContainsFunc(s.Machines, func(m fakeMachine) bool { return m.ID == "main" }) || !s.HasSwitch || w.service != "running" || w.updater != "stopped" || !exists(filepath.Join(folder, "disk.vhdx")) {
			t.Errorf("%s: a part of the main VPS is gone: %+v, agent %q, updater %q", when, s, w.service, w.updater)
		}
		for file, want := range map[string]string{agentFile: keyOf("main"), device: ownKeyOf("me", "main"), w.computerFile(): "x", filepath.Join(w.dir, "host-key"): string(ssh)} {
			if got, _ := os.ReadFile(file); string(got) != want {
				t.Errorf("%s: %s is %q", when, file, got)
			}
		}
		if _, isThere := w.recordedKey(usualName); !isThere {
			t.Errorf("%s: nobody knows the key of the main VPS", when)
		}
	}
}

var webAnswers = []exchange{{"New password", "long enough\nlong enough\n"}, {"spare key be saved", "2\n"}, {"Press Enter to install", "\n"}}

// agentLog is what the installer of VPS Agent was asked for, see newWorldWithVPS.
func (w *world) agentLog() string { return w.stateFile + ".agent" }

// nothingOfWeb looks for what a deletion of web has to take.
func (w *world) nothingOfWeb(when string) {
	w.t.Helper()
	names, _ := os.ReadDir(w.dir)
	for _, entry := range names {
		if strings.Contains(entry.Name(), "web") || strings.HasPrefix(entry.Name(), "seed-") || entry.Name() == "plan.json" {
			w.t.Errorf("%s: %s is still there", when, entry.Name())
		}
	}
	if _, isThere := w.recordedKey("web"); isThere || exists(w.sshDir("web")) || exists(filepath.Dir(w.agentFolder("web"))) || exists(w.drive("V")) || exists(filepath.Join(w.person(mySID).roaming, "web.conf")) || w.unfinished() != "" || len(w.saved().Machines) != 1 {
		w.t.Errorf("%s: something of web is left: %q, %+v", when, w.unfinished(), w.saved().Machines)
	}
}

// The whole way of a second VPS, on another drive than the first one.
func TestSecondVPS(t *testing.T) {
	w, mainStays := newWorldWithVPS(t)
	code, err, shown := w.run("add web", webAnswers...)
	if code != exitDone || err != nil || !strings.Contains(shown, "web runs") || strings.Contains(shown, "Name your server") {
		t.Fatalf("%d, %v\n%s", code, err, shown)
	}
	mainStays("after add")
	asked, _ := os.ReadFile(os.Getenv(fakeRequests))
	if !strings.Contains(string(asked), `"action":"create","name":"web"`) || strings.Contains(string(asked), usualMAC) || strings.Contains(string(asked), `"awake"`) {
		t.Errorf("Windows was asked for\n%s", asked)
	}
	// It has a part of the agent, an SSH key and a spare one of its own.
	place := findPlaces()[0].folder
	if raw, _ := os.ReadFile(w.agentLog()); !strings.HasPrefix(string(raw), "-no-wait -vm web -another -max-cpu 2 -max-memory 4") || !w.hasAgent("web") {
		t.Errorf("the agent was asked for %s", raw)
	}
	mainSSH, err1 := w.store(usualName).Find(nil)
	webSSH, err2 := w.store("web").Find(nil)
	if err := errors.Join(err1, err2); err != nil || mainSSH.Public == webSSH.Public || !w.store("web").IsSpare(filepath.Join(place, "vps-spare-key-web.txt")) || exists(filepath.Join(place, hostkey.SpareName)) {
		t.Errorf("the SSH keys: %v", err)
	}
	list, err := w.list(t.Context())
	if err != nil || len(list) != 2 || list[1].Name != "web" || list[1].IsMain || list[1].Folder != w.drive("V", "web") || !isPrivateNow(t, w.drive("V")) {
		t.Errorf("%+v, %v", list, err)
	}
	if w.unfinished() != "" || exists(w.key(plan{Name: "web"}, "")) || exists(w.planFile()) {
		t.Error("its keys are still there, or its plan")
	}
	me := w.person(mySID)
	device, web := filepath.Join(me.roaming, firstKey), filepath.Join(me.roaming, "web.conf")
	uses := func(name, want string) {
		t.Helper()
		file, isInUse, err := w.keyOf(t.Context(), name)
		if raw, _ := os.ReadFile(filepath.Join(me.roaming, currentKey)); err != nil || file != want || !isInUse || string(raw) != filepath.Base(want)+"\n" {
			t.Errorf("%s: %s, %v, %v, in use %q", name, file, isInUse, err, raw)
		}
	}
	uses("web", web)
	for name, file := range map[string]string{usualName: device, "web": web} { // there and back
		if code, err, shown := w.run("open " + name); code != exitDone || err != nil {
			t.Errorf("open %s: %d, %v\n%s", name, code, err, shown)
		}
		uses(name, file)
		mainStays("after open " + name)
	}
	if _, err, _ := w.run("open shop"); err == nil || !strings.Contains(err.Error(), "There is no VPS called shop") {
		t.Error(err)
	}
	if _, err, _ := w.run("add web"); err == nil || !strings.Contains(err.Error(), "There is a VPS called web already") {
		t.Error(err)
	}
	if code, err, shown := w.run("open web"); code != exitDone || err != nil {
		t.Fatalf("%d, %v\n%s", code, err, shown)
	}
	code, err, shown = w.delete("web")
	if code != exitDone || err != nil || strings.Contains(shown, "another computer") || strings.Contains(shown, "last VPS") {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	w.letGo()
	mainStays("after delete")
	w.nothingOfWeb("after delete")
	uses(usualName, device)
	if !exists(filepath.Join(me.roaming, "vps-connect.exe")) {
		t.Error("VPS Connect is gone")
	}
}

// Whatever stops a second VPS, it can go on or go, and the main one does not notice.
func TestSecondVPSCutOff(t *testing.T) {
	stop := errors.New("the power is gone")
	for _, tc := range []struct {
		name  string
		until func(w *world) (goesOn func())
	}{
		{"right at the beginning", func(w *world) func() {
			if err := w.markUnfinished("web"); err != nil {
				w.t.Fatal(err)
			}
			return func() {}
		}},
		{"in the download", func(w *world) func() {
			works := http.DefaultClient
			noUbuntu(w.t)
			return func() { http.DefaultClient = works }
		}},
		{"while the machine was made", func(w *world) func() {
			w.pc.programsForVPS = func() (map[string][]byte, error) { return nil, stop }
			return func() {
				w.pc.programsForVPS = func() (map[string][]byte, error) { return nil, nil }
				w.put(filepath.Join(w.dir, "seed-1", "tunnel.json"))
			}
		}},
		{"inside the VPS", func(w *world) func() {
			works := w.pc.follow
			w.pc.follow = func(string, time.Duration, *terminal.Step) (netip.Addr, error) { return netip.Addr{}, stop }
			return func() { w.pc.follow = works }
		}},
		{"at VPS Connect", func(w *world) func() {
			works := w.pc.openConnect
			w.pc.openConnect = func(context.Context, string, string, *terminal.Step) error { return stop }
			return func() { w.pc.openConnect = works }
		}},
	} {
		for _, then := range []string{"goes on", "is removed", "everything goes"} {
			t.Run(tc.name+", "+then, func(t *testing.T) {
				w, mainStays := newWorldWithVPS(t)
				goesOn := tc.until(w)
				if w.unfinished() == "" {
					if code, _, shown := w.run("add web", webAnswers...); code != exitFailed {
						t.Fatalf("%d\n%s", code, shown)
					}
				}
				goesOn()
				if w.unfinished() != "web" || !strings.Contains(w.status()[0].Text, "the installation of web did not get to its end") {
					t.Fatalf("%q, %+v", w.unfinished(), w.status())
				}
				mainStays("cut off")
				// An update of the programs is for the main one, which is complete.
				if _, err, _ := w.run("programs"); err != nil {
					t.Errorf("no update meanwhile: %v", err)
				}
				switch then {
				case "goes on":
					answers := []exchange{{"The installation of web", "1\n"}}
					if tc.name == "right at the beginning" { // there is no plan yet
						_, err, shown := w.run("add", answers...)
						if wantError(t, err, "no installation to go on with"); w.unfinished() != "" {
							t.Errorf("it asks again and again\n%s", shown)
						}
						return
					}
					if code, err, shown := w.run("add", answers...); code != exitDone || err != nil || strings.Contains(shown, "Password") || w.unfinished() != "" {
						t.Fatalf("%d, %v\n%s", code, err, shown)
					}
					mainStays("after it went on")
					if file, isInUse, err := w.keyOf(t.Context(), "web"); filepath.Base(file) != "web.conf" || !isInUse || err != nil {
						t.Error(file, isInUse, err)
					}
				case "is removed":
					if code, err, shown := w.run("add", exchange{"The installation of web", "2\n"}, exchange{agree, "delete\n"}); code != exitDone || err != nil {
						t.Fatalf("%d, %v\n%s", code, err, shown)
					}
					w.nothingOfWeb("after the removal")
					mainStays("after the removal")
				default:
					code, err, shown := w.uninstall("--yes")
					w.letGo()
					if code != exitGone || err != nil || exists(w.dir) || exists(w.drive("V")) || len(w.saved().Machines) > 0 || w.service != "" {
						t.Errorf("%d, %v\n%s", code, err, shown)
					}
				}
			})
		}
	}
}

// uninstall takes all of them, and delete offers it with the last one.
func TestUninstallSeveral(t *testing.T) {
	for _, one := range []bool{false, true} {
		w, _ := newWorldWithVPS(t)
		if code, err, shown := w.run("add web", webAnswers...); code != exitDone || err != nil {
			t.Fatalf("%d, %v\n%s", code, err, shown)
		}
		var code int
		var err error
		var shown string
		if one {
			if code, err, shown = w.delete(usualName); code != exitDone || err != nil || strings.Contains(shown, "last VPS") {
				t.Fatalf("%d, %v\n%s", code, err, shown)
			}
			if file, isInUse, err := w.keyOf(t.Context(), "web"); !isInUse || err != nil || w.service != "running" || !w.hasAgent("web") || w.hasAgent(usualName) || exists(filepath.Join(w.dir, "host-key")) || exists(filepath.Join(w.person(mySID).roaming, firstKey)) {
				t.Errorf("web does not go on alone: %s, %v, agent %q", file, err, w.service)
			}
			if _, err, _ = w.run("programs"); err != nil {
				t.Error("no update for web alone", err)
			}
			_, err, _ = w.run("add shop")
			wantError(t, err, "Make it with add alone")
			code, err, shown = w.delete("web", exchange{"last VPS", "2\n"}, exchange{"Hyper-V", "1\n"})
		} else {
			code, err, shown = w.uninstall("--yes")
		}
		w.letGo()
		if has, _ := w.pc.machine.has(appsKey); has || code != exitGone || err != nil || exists(w.dir) || exists(w.drive("V")) || exists(w.person(mySID).roaming) || len(w.saved().Machines) > 0 {
			t.Errorf("one by one %v: %d, %v\n%s", one, code, err, shown)
		}
	}
}

// The folder at the top of a drive can be from somebody else, who would then see the disk and the keys.
func TestSecondVPSInAFolderOfSomebodyElse(t *testing.T) {
	w, mainStays := newWorldWithVPS(t)
	his := w.drive("V", "his.txt")
	w.put(his)
	_, err, _ := w.run("add web", webAnswers...)
	wantError(t, err, "did not make the folder")
	if exists(w.drive("V", "web")) || !exists(his) {
		t.Error("it used the folder")
	}
	mainStays("after that")
	if code, err, shown := w.delete("web"); code != exitDone || err != nil || !exists(his) || w.unfinished() != "" {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

// A machine that somebody else has made can have the name already.
func TestSecondVPSWithATakenName(t *testing.T) {
	w, mainStays := newWorldWithVPS(t)
	w.state = w.saved()
	w.state.Machines = append(w.state.Machines, fakeMachine{ID: "his", Name: "web", State: "Off", Path: `D:\Machines\web`})
	w.save()
	_, err, _ := w.run("add web")
	wantError(t, err, "Hyper-V has a virtual machine called web already")
	if len(w.saved().Machines) != 2 || w.unfinished() != "" {
		t.Errorf("%+v, %q", w.saved().Machines, w.unfinished())
	}
	mainStays("after that")
}

func TestMachineOfASecondVPS(t *testing.T) {
	in := installer{dir: `C:\ProgramData\VPS Control`}
	f := facts{Memory: 32 * gigabyte, Threads: 20}
	r := in.machine(plan{Name: "web"}, f, drive{Free: 500 * gigabyte}, "ubuntu.vhd")
	if r.MAC != "" || r.Pipe != `\\.\pipe\vps-setup-web` || r.Name != "web" || r.CPU != 2 || r.StartupGB != 4 || r.MaxGB != 4 || r.DiskGB != 40 {
		t.Errorf("%+v", r)
	}
	small := []drive{{Letter: "C", IsSystem: true, Free: 55 * gigabyte, Size: 99 * gigabyte}}
	if _, err := fitting(small, plan{Name: "web"}); err != nil {
		t.Error(err)
	}
	if _, err := fitting(small, plan{Name: usualName}); err == nil {
		t.Error("the main one needs more")
	}
}

func TestRecordOfTheKey(t *testing.T) {
	w, _ := newWorldWithVPS(t) // register wrote it down, because an older version did not
	want, _ := tunnel.ParseClient(keyOf("main"))
	if got, isThere := w.recordedKey(usualName); !isThere || got.ServerKey != want.ServerKey {
		t.Error("the main one")
	}
	// The agent can still be for the VPS before the one that is only half there.
	w.put(w.key(plan{Name: usualName}, windowsKey))
	if err := errors.Join(w.pc.machine.deleteValue(appsKey, keyValue+usualName), w.register()); err != nil {
		t.Fatal(err)
	}
	if _, isThere := w.recordedKey(usualName); isThere {
		t.Error("it is from the agent of another VPS")
	}
}

// Port 8787 answers all the time, also with the VPS from before.
func TestIsUsing(t *testing.T) {
	folder := t.TempDir()
	key := []byte(keyOf("web"))
	if isUsing(folder, key) || isUsing(filepath.Join(folder, "missing"), key) {
		t.Error("there is no key")
	}
	write(t, filepath.Join(folder, firstKey), keyOf("main"))
	write(t, filepath.Join(folder, "web.conf"), string(key))
	if isUsing(folder, key) || !isUsing(folder, []byte(keyOf("main"))) {
		t.Error("without the file current, it is device.conf")
	}
	write(t, filepath.Join(folder, currentKey), "web.conf\n")
	if !isUsing(folder, key) || isUsing(folder, []byte(keyOf("main"))) {
		t.Error("it is web.conf now")
	}
}

// Between the look at the keys and the use of one, somebody could put a link there.
func TestReadKeyFile(t *testing.T) {
	w := newWorld(t)
	folder := w.person(mySID).roaming
	write(t, filepath.Join(folder, "web.conf"), "mine")
	outside := filepath.Join(t.TempDir(), "web.conf")
	write(t, outside, "secret")
	for file, want := range map[string]string{filepath.Join(folder, "web.conf"): "mine", outside: "secret"} {
		if raw, err := w.readKeyFile(file); string(raw) != want || err != nil {
			t.Errorf("%s: %q, %v", file, raw, err)
		}
	}
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	link(t, folder, filepath.Dir(outside))
	raw, err := w.readKeyFile(filepath.Join(folder, "web.conf"))
	if wantError(t, err, "There is a link"); len(raw) > 0 {
		t.Errorf("read %q", raw)
	}
}

// There is one mark and one plan for all VPSs. While web waits for its last answer, shop is cut off, and stays what add goes on with.
func TestTwoAtOnce(t *testing.T) {
	w, mainStays := newWorldWithVPS(t)
	reader, keyboard, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer keyboard.Close()
	file := filepath.Join(t.TempDir(), "slow")
	out, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	slow := w.installer
	standard.Lock()
	stdin, stdout, stderr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = reader, out, out
	slow.screen = terminal.Open(product)
	os.Stdin, os.Stdout, os.Stderr = stdin, stdout, stderr
	standard.Unlock()
	ended := make(chan error, 1)
	go func() {
		_, err := appOn(slow, slow.screen).run(t.Context(), []string{"add", "shop"})
		ended <- err
	}()
	fmt.Fprint(keyboard, "long enough\nlong enough\n2\n")
	for end := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		if raw, _ := os.ReadFile(file); strings.Contains(string(raw), "Press Enter to install") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no last question")
		}
	}
	follow := w.pc.follow
	w.pc.follow = func(string, time.Duration, *terminal.Step) (netip.Addr, error) {
		return netip.Addr{}, errors.New("the power is gone")
	}
	if code, _, _ := w.run("add web", webAnswers...); code != exitFailed {
		t.Fatal(code)
	}
	fmt.Fprint(keyboard, "\n")
	wantError(t, <-ended, "The installation of web did not get to its end")
	if w.unfinished() != "web" || len(w.saved().Machines) != 2 {
		t.Errorf("%q, %+v", w.unfinished(), w.saved().Machines)
	}
	if err := w.markFinished("shop"); err != nil || w.unfinished() != "web" {
		t.Error("another VPS took the mark of web", err)
	}
	w.pc.follow = follow
	if code, err, shown := w.run("add", exchange{"The installation of web", "1\n"}); code != exitDone || err != nil || w.unfinished() != "" {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	mainStays("at the end")
}

// Only one program at a time makes or removes a VPS, and nothing of that stays.
func TestHold(t *testing.T) {
	w, mainStays := newWorldWithVPS(t)
	file := filepath.Join(w.pc.programFiles, lockFile)
	unlock, err := w.hold()
	if err != nil || !exists(file) {
		t.Fatal(err)
	}
	if raw, err := os.Open(file); err == nil { // whoever could, would be in the way after a power cut
		raw.Close()
		t.Error("somebody else can open it")
	}
	rights, err := windows.GetNamedSecurityInfo(file, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err == nil && rights.String() != "D:P(A;;FA;;;BA)(A;;FA;;;SY)" {
		t.Error(rights)
	}
	for _, args := range []string{"add web", "resume", "delete vps", "uninstall --yes"} {
		code, err, shown := w.run(args)
		if wantError(t, err, "Another window"); code != exitFailed {
			t.Errorf("%s: %d\n%s", args, code, shown)
		}
	}
	unlock()
	unlock()
	if exists(file) {
		t.Error("it is still there")
	}
	if unlock, err = w.hold(); err != nil {
		t.Fatal(err)
	}
	unlock()
	mainStays("at the end")
}
