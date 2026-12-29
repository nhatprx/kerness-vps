//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sys/windows"

	"vps-control/internal/config"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
)

// This program also stands for PowerShell and for the programs that setup runs, so that nothing here changes the computer.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-NoProfile":
			fakePowerShell()
			return
		case "talk":
			fmt.Print("  Working  \n\n" + os.Args[2] + "\n")
			fmt.Fprint(os.Stderr, os.Args[3])
			if os.Args[4] != "" {
				os.Exit(1)
			}
			return
		}
	}
	os.Exit(m.Run())
}

const fakeAnswers, fakeRequests = "FAKE_ANSWERS", "FAKE_REQUESTS"

func fakePowerShell() {
	raw := os.Getenv("VPS_AGENT_REQUEST")
	if file, err := os.OpenFile(os.Getenv(fakeRequests), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(file, raw)
		file.Close()
	}
	var r request
	var answers map[string]json.RawMessage
	if err := errors.Join(json.Unmarshal([]byte(raw), &r), json.Unmarshal([]byte(os.Getenv(fakeAnswers)), &answers)); err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
	if answer, ok := answers[r.Action]; ok {
		fmt.Printf("%s", answer)
		return
	}
	fmt.Print(`{"result":null}`)
}

// pc is a computer on which PowerShell gives these answers, by action, and somebody types.
func pc(t *testing.T, typed string, answers map[string]string) (in installer, requests func() []request) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	list := map[string]json.RawMessage{}
	for action, answer := range answers {
		list[action] = json.RawMessage(answer)
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "requests")
	t.Setenv(fakeAnswers, string(raw))
	t.Setenv(fakeRequests, log)
	t.Setenv("PATH", t.TempDir()) // so that shutdown.exe cannot be found, whatever happens
	in = installer{screen: screen(t, typed), dir: filepath.Join(dir, "private"), powerShell: self}
	if err := os.Mkdir(in.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return in, func() (all []request) {
		raw, _ := os.ReadFile(log)
		for line := range strings.Lines(string(raw)) {
			var r request
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				t.Fatal(err)
			}
			all = append(all, r)
		}
		return all
	}
}

func screen(t *testing.T, typed string) *terminal.Screen {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "in"), typed)
	in, err1 := os.Open(filepath.Join(dir, "in"))
	out, err2 := os.Create(filepath.Join(dir, "out"))
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	stdin, stdout, stderr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = in, out, out
	s := terminal.Open(product)
	os.Stdin, os.Stdout, os.Stderr = stdin, stdout, stderr
	t.Cleanup(func() { s.Close(); in.Close(); out.Close() })
	return s
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func isThere(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func actions(list []request) string {
	var names []string
	for _, r := range list {
		names = append(names, r.Action)
	}
	return strings.Join(names, " ")
}

func wantError(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Errorf("error %v, want %q", err, part)
	}
}

const (
	goodPC   = `{"result":{"edition":"Professional","memory":34212929536,"threads":20,"virtualization":true,"hyperV":true,"cables":1}}`
	noHyperV = `{"result":{"edition":"Professional","memory":34212929536,"threads":20,"virtualization":true,"hyperV":false,"cables":1}}`
	broken   = `{"error":"broken"}`
	trial    = "vps-test"
)

func TestOptions(t *testing.T) {
	for _, tc := range []struct {
		args string
		want options
	}{
		{"", options{name: usualName}},
		{"-resume", options{name: usualName, resume: true}},
		{"-remove", options{name: usualName, remove: true}},
		{"-remove -name vps-test", options{name: trial, remove: true}},
	} {
		if got, err := readOptions(strings.Fields(tc.args)); got != tc.want || err != nil {
			t.Errorf("%s: %+v, %v", tc.args, got, err)
		}
	}
	// This would remove the main VPS instead.
	for _, args := range []string{"-remove vps-test", "remove", "-purge"} {
		if _, err := readOptions(strings.Fields(args)); err == nil {
			t.Errorf("%s: no error", args)
		}
	}
	for name, isFine := range map[string]bool{"vps": true, "vps-test": true, "2": true, "": false, "VPS": false, "..": false, `a\b`: false, "-a": false,
		"keys-vps": false, "drive-vps": false, strings.Repeat("a", 32): false} {
		if err := checkName(name); (err == nil) != isFine {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct{ change, want string }{
		{`"edition":"CoreSingleLanguage"`, "Windows Home"},
		{`"otherUser":true`, "not an administrator"},
		{`"virtualization":false`, "BIOS"},
		{`"memory":4294967296`, "at least 8 GB"},
	} {
		// In JSON, the last one counts.
		in, _ := pc(t, "", map[string]string{"facts": strings.TrimSuffix(goodPC, "}}") + "," + tc.change + "}}"})
		_, err := in.check(t.Context())
		wantError(t, err, tc.want)
	}
	// Windows keeps a part of the 8 GB for itself.
	in, _ := pc(t, "", map[string]string{"facts": strings.Replace(goodPC, "34212929536", "8450572288", 1)})
	if f, err := in.check(t.Context()); err != nil || f.memoryGB() != 8 {
		t.Errorf("%+v, %v", f, err)
	}
	if err := (facts{}).fits(plan{Name: usualName}); err == nil {
		t.Error("no cable is fine")
	}
	if err := (facts{}).fits(plan{Name: trial}); err != nil {
		t.Error(err)
	}
}

func TestChooseDrive(t *testing.T) {
	system := drive{Letter: "C", Kind: "SSD", Free: 100 * gigabyte, Size: 500 * gigabyte, IsSystem: true}
	hdd := drive{Letter: "D", Kind: "HDD", Free: 900 * gigabyte, Size: 1000 * gigabyte}
	ssd := drive{Letter: "E", Kind: "SSD", Free: 200 * gigabyte, Size: 300 * gigabyte}
	other := drive{Letter: "F", Free: 999 * gigabyte, Size: 1000 * gigabyte}
	small := drive{Letter: "G", Kind: "SSD", Free: 59 * gigabyte, Size: 100 * gigabyte}
	fullSystem := system
	fullSystem.Free = 4 * gigabyte
	tightSystem := system
	tightSystem.Free = 6 * gigabyte
	for _, tc := range []struct {
		name, typed, before string
		drives              []drive
		want, err           string
	}{
		{name: "the best comes first", typed: "\n", drives: []drive{system, hdd, ssd, other, small}, want: "E"},
		{name: "the second best", typed: "2\n", drives: []drive{system, hdd, ssd, other}, want: "C"},
		{name: "an unknown kind before a hard disk", typed: "3\n", drives: []drive{system, hdd, ssd, other}, want: "F"},
		{name: "the hard disk", typed: "4\n", drives: []drive{system, hdd, ssd, other}, want: "D"},
		{name: "only one fits", drives: []drive{tightSystem, small, hdd}, want: "D"},
		{name: "chosen before the restart", before: "D", drives: []drive{system, hdd, ssd}, want: "D"},
		{name: "full since the restart", typed: "\n", before: "G", drives: []drive{system, small, ssd}, want: "E"},
		{name: "gone since the restart", typed: "\n", before: "X", drives: []drive{system, ssd}, want: "E"},
		{name: "nothing fits", drives: []drive{tightSystem, small}, err: "60 GB"},
		{name: "no drives", err: "60 GB"},
		{name: "no room for the downloads", drives: []drive{hdd, fullSystem}, err: "for the downloads"},
		{name: "no room, and chosen before", before: "D", drives: []drive{hdd, fullSystem}, err: "for the downloads"},
		{name: "nobody answers", drives: []drive{system, hdd}, err: "EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := installer{screen: screen(t, tc.typed)}
			got, err := in.chooseDrive(tc.drives, plan{Name: usualName, Drive: tc.before})
			if tc.err != "" {
				wantError(t, err, tc.err)
			} else if err != nil || got.Letter != tc.want {
				t.Errorf("%s, %v; want %s", got.Letter, err, tc.want)
			}
		})
	}
}

func TestMachine(t *testing.T) {
	in := installer{dir: `C:\ProgramData\VPS Control`}
	for _, tc := range []struct {
		name                               string
		memoryGB, threads, freeGB          int64
		cpu, startupGB, minGB, maxGB, disk int
		autoStart                          string
	}{
		{usualName, 32, 20, 500, 16, 4, 2, 24, 400, "Start"},
		{usualName, 128, 32, 1000, 28, 4, 2, 96, 800, "Start"},
		{usualName, 8, 4, 60, 2, 4, 2, 4, 48, "Start"}, // the least that setup accepts
		{usualName, 8, 1, 60, 2, 4, 2, 4, 48, "Start"},
		{trial, 128, 32, 1000, 2, 2, 2, 4, 40, "Nothing"},
	} {
		p := plan{Name: tc.name}
		r := in.machine(p, facts{Memory: tc.memoryGB * gigabyte, Threads: int(tc.threads)}, drive{Free: tc.freeGB * gigabyte}, "ubuntu.vhd")
		want := request{Action: "create", Name: tc.name, Folder: filepath.Join(in.dir, tc.name), Image: "ubuntu.vhd", CD: filepath.Join(in.dir, tc.name, "setup.iso"),
			Pipe: `\\.\pipe\vps-setup-` + tc.name, MAC: usualMAC, CPU: tc.cpu, StartupGB: tc.startupGB, MinGB: tc.minGB, MaxGB: tc.maxGB, DiskGB: tc.disk, AutoStart: tc.autoStart}
		if r != want {
			t.Errorf("\n%+v, want\n%+v", r, want)
		}
	}
}

func TestThePlanOutlivesTheRestart(t *testing.T) {
	const password = "long enough"
	drives := fmt.Sprintf(`{"result":[{"letter":"C","kind":"SSD","free":%d,"size":%[1]d,"isSystem":true},{"letter":"D","kind":"HDD","free":%[1]d,"size":%[1]d}]}`, 100*gigabyte)
	answers := map[string]string{"facts": noHyperV, "drives": drives, "resume": broken}
	in, requests := pc(t, "Bad Name\nhome\n2\n"+password+"\n"+password+"\n\n\n", answers)
	wantError(t, in.run(t.Context(), usualName, false), "broken")
	if got := actions(requests()); got != "facts drives enable resume" {
		t.Errorf("did %s", got)
	}
	program := filepath.Join(in.dir, "vps-setup.exe")
	if last := requests()[3]; last.Program != program || !isThere(program) {
		t.Errorf("Windows would start %q", last.Program)
	}
	raw, err := os.ReadFile(filepath.Join(in.dir, "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p plan
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Name != usualName || p.Server.Name != "home" || p.Drive != "D" || !config.VerifyPassword(password, p.PasswordHash) ||
		bcrypt.CompareHashAndPassword([]byte(p.RootHash), []byte(password)) != nil || strings.Contains(string(raw), password) {
		t.Errorf("the plan: %s", raw)
	}

	// Nobody types now, so a question would be another error.
	dir := in.dir
	in, requests = pc(t, "", answers)
	in.dir = dir
	wantError(t, in.run(t.Context(), usualName, true), "broken")
	if got := actions(requests()); got != "facts drives enable resume" {
		t.Errorf("did %s", got)
	}

	// The VPS is there: somebody opened setup twice.
	in, requests = pc(t, "3\n", map[string]string{"facts": goodPC, "exists": `{"result":true}`})
	in.dir = dir
	if err := in.run(t.Context(), usualName, true); err != nil {
		t.Error(err)
	}
	if got := actions(requests()); got != "facts ready forget exists" {
		t.Errorf("did %s", got)
	}
	if isThere(filepath.Join(dir, "plan.json")) {
		t.Error("the plan, which has the passwords, is still there")
	}
}

func TestNothingBeginsOnTheWrongPC(t *testing.T) {
	in, requests := pc(t, "", map[string]string{"facts": strings.Replace(goodPC, `"cables":1`, `"cables":0`, 1), "drives": `{"result":[]}`, "exists": `{"result":false}`})
	wantError(t, in.run(t.Context(), usualName, false), "network cable")
	in.screen = screen(t, "")
	wantError(t, in.run(t.Context(), trial, false), "EOF") // asks for the name
	if got := actions(requests()); strings.Contains(got, "create") || strings.Contains(got, "enable") {
		t.Errorf("did %s", got)
	}
	// The task at sign-in goes even when Hyper-V does not work, or it would come back every time.
	in, requests = pc(t, "", map[string]string{"facts": goodPC, "ready": broken})
	wantError(t, in.run(t.Context(), usualName, false), "broken")
	if got := actions(requests()); got != "facts ready forget" {
		t.Errorf("did %s", got)
	}
}

func TestDriveOfTheVPS(t *testing.T) {
	in := installer{dir: t.TempDir()}
	p := plan{Name: usualName}
	for content, want := range map[string]string{"": in.dir, "D": `D:\VPS Control`, "d": in.dir, "D:": in.dir, `..\x`: in.dir} {
		write(t, in.driveFile(p), content)
		if got := in.home(p); got != want {
			t.Errorf("%q: %s", content, got)
		}
	}
	if err := in.settle(p, drive{Letter: "?"}); err == nil {
		t.Error("took a strange letter")
	}
	write(t, in.driveFile(p), "D")
	for range 2 { // the second time there is no file any more
		if err := in.settle(p, drive{Letter: "C", IsSystem: true}); err != nil || in.home(p) != in.dir {
			t.Errorf("%s, %v", in.home(p), err)
		}
	}
	// The VPS for trying out has its own.
	write(t, in.driveFile(plan{Name: trial}), "D")
	if in.home(p) != in.dir {
		t.Error("the main VPS went to the drive of the other one")
	}
}

func TestRemoveTrial(t *testing.T) {
	p := plan{Name: trial}
	prepare := func(t *testing.T, typed string, answers map[string]string) (installer, func() []request) {
		in, requests := pc(t, typed, answers)
		for _, name := range []string{trial, usualName} {
			write(t, filepath.Join(in.dir, name, "disk.vhdx"), "data")
			write(t, filepath.Join(in.dir, "keys-"+name, windowsKey), "key")
		}
		return in, requests
	}
	mainStays := func(t *testing.T, in installer) {
		t.Helper()
		if !isThere(filepath.Join(in.dir, usualName, "disk.vhdx")) || !isThere(filepath.Join(in.dir, "keys-"+usualName, windowsKey)) {
			t.Error("a part of the main VPS is gone")
		}
	}
	t.Run("not agreed", func(t *testing.T) {
		in, requests := prepare(t, "yes\n", nil)
		wantError(t, in.remove(t.Context(), p), "Nothing was deleted")
		if len(requests()) > 0 || !isThere(in.folder(p)) {
			t.Errorf("did %s", actions(requests()))
		}
	})
	for name, exists := range map[string]string{"there": `{"result":true}`, "gone from Hyper-V already": `{"result":false}`} {
		t.Run(name, func(t *testing.T) {
			in, requests := prepare(t, "delete\n", map[string]string{"facts": goodPC, "exists": exists})
			if err := in.remove(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			want := []request{{Action: "facts"}, {Action: "exists", Name: trial}}
			if strings.Contains(exists, "true") {
				want = append(want, request{Action: "remove", Name: trial, Folder: in.folder(p)})
			}
			if got := requests(); !slices.Equal(got, want) { // and nothing with the network
				t.Errorf("did %+v", got)
			}
			if isThere(in.folder(p)) || isThere(in.key(p, "")) {
				t.Error("something is still there")
			}
			mainStays(t, in)
		})
	}
	t.Run("not made by setup", func(t *testing.T) {
		in, _ := prepare(t, "delete\n", map[string]string{"facts": goodPC, "exists": `{"result":true}`, "remove": broken})
		wantError(t, in.remove(t.Context(), p), "broken")
		if !isThere(filepath.Join(in.folder(p), "disk.vhdx")) || !isThere(in.key(p, windowsKey)) {
			t.Error("deleted something")
		}
	})
	t.Run("from the menu", func(t *testing.T) {
		in, _ := prepare(t, "2\ndelete\n", map[string]string{"facts": goodPC, "exists": `{"result":true}`})
		if err := in.run(t.Context(), trial, false); err != nil || isThere(in.folder(p)) {
			t.Error(err)
		}
		mainStays(t, in)
	})
}

// Another try after a failure still has to find the folder on its drive.
func TestRemoveRemembersTheDriveUntilTheEnd(t *testing.T) {
	present, err := windows.GetLogicalDrives()
	if err != nil {
		t.Fatal(err)
	}
	letter := ""
	for i := range 26 {
		if present&(1<<i) == 0 {
			letter = string(rune('A' + i)) // nothing can be deleted there
		}
	}
	if letter == "" {
		t.Skip("every letter has a drive")
	}
	in, p := installer{dir: t.TempDir()}, plan{Name: usualName}
	write(t, in.driveFile(p), letter)
	write(t, in.key(p, windowsKey), "key")
	name, err := windows.UTF16PtrFromString(in.key(p, windowsKey))
	if err != nil {
		t.Fatal(err)
	}
	inUse, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = in.removeFolder(p)
	windows.CloseHandle(inUse)
	if err == nil || in.home(p) != letter+`:\VPS Control` {
		t.Errorf("home is %s after: %v", in.home(p), err)
	}
	if err := in.removeFolder(p); err != nil || isThere(in.driveFile(p)) || isThere(in.key(p, "")) {
		t.Errorf("the second try: %v", err)
	}
}

func TestPatiently(t *testing.T) {
	defer func(before time.Duration) { tryAgainAfter = before }(tryAgainAfter)
	tryAgainAfter = 50 * time.Millisecond
	folder := filepath.Join(t.TempDir(), "vps")
	write(t, filepath.Join(folder, "disk.vhdx"), "data")
	name, err := windows.UTF16PtrFromString(filepath.Join(folder, "disk.vhdx"))
	if err != nil {
		t.Fatal(err)
	}
	disk, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(120 * time.Millisecond); windows.CloseHandle(disk) }()
	if err := patiently(folder); err != nil || isThere(folder) {
		t.Error(err)
	}
}

func TestRemoveOwnFiles(t *testing.T) {
	for _, hasTrial := range []bool{false, true} {
		base := t.TempDir()
		in, folder := installer{dir: filepath.Join(base, "data")}, filepath.Join(base, "programs", product)
		mine := []string{filepath.Join(folder, "vps-setup.exe")}
		for _, name := range []string{"ubuntu.img", "plan.json", "hyperv.ps1", "setup.ps1"} { // no vps-setup.exe: a part may be gone
			mine = append(mine, filepath.Join(in.dir, name))
		}
		for _, file := range mine {
			write(t, file, "x")
		}
		theirs := filepath.Join(in.dir, trial, "disk.vhdx")
		if hasTrial {
			write(t, theirs, "data")
		}
		if err := in.removeFilesIn(folder, filepath.Join(base, "download.exe")); err != nil {
			t.Error(err)
		}
		if slices.ContainsFunc(mine, isThere) || isThere(folder) || isThere(in.dir) != hasTrial || isThere(theirs) != hasTrial {
			t.Errorf("with a trial VPS %v: the wrong files are gone", hasTrial)
		}
	}
}

// serial is the port of a VPS that says this.
func serial(t *testing.T, p plan, text string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(pipeOf(p))
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT, 1, 4096, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer windows.CloseHandle(pipe)
		if err := windows.ConnectNamedPipe(pipe, nil); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			return
		}
		var n uint32
		_ = windows.WriteFile(pipe, []byte(text), &n, nil)
		_ = windows.FlushFileBuffers(pipe)
	}()
}

func TestContinueAfterAFailure(t *testing.T) {
	p := plan{Name: fmt.Sprintf("test-%d", os.Getpid())}
	vps := map[string]string{"facts": goodPC, "exists": `{"result":true}`}
	in, requests := pc(t, "1\n", vps)
	write(t, in.key(p, windowsKey), "damaged, so that this test never connects")
	write(t, in.cd(p), "the private key of the VPS")

	serial(t, p, "Ubuntu\r\n@@vps step Downloading\r\n@@vps log no network\r\n@@vps failed\r\n")
	err := in.run(t.Context(), p.Name, false)
	wantError(t, err, "no network")
	wantError(t, err, "-remove -name "+p.Name)
	if !isThere(in.key(p, windowsKey)) || !isThere(in.cd(p)) || isThere(in.key(p, addressFile)) {
		t.Error("the next try would not work")
	}
	if got := actions(requests()); got != "facts ready forget exists start" {
		t.Errorf("did %s", got)
	}

	write(t, in.key(p, addressFile), "") // a power cut
	serial(t, p, "@@vps step Starting\r\n@@vps ready \r\n@@vps ready 192.0.2.7\r\n")
	in.screen = screen(t, "1\n")
	wantError(t, in.run(t.Context(), p.Name, false), "not a valid key file")
	if got := actions(requests()); !strings.HasSuffix(got, "exists start eject") {
		t.Errorf("did %s", got)
	}
	if isThere(in.cd(p)) || !isThere(in.key(p, windowsKey)) {
		t.Error("the CD has to go, and the key to stay")
	}

	// From now on, nobody has to listen.
	in.screen = screen(t, "")
	steps := in.screen.Steps("One")
	defer steps.End()
	err = steps.Run("One", func(step *terminal.Step) error {
		ip, err := in.address(p, step)
		if ip != netip.MustParseAddr("192.0.2.7") {
			t.Errorf("the address %s", ip)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

func TestUpdateIsNotForTrials(t *testing.T) {
	in, requests := pc(t, "1\n", map[string]string{"facts": goodPC, "exists": `{"result":true}`})
	wantError(t, in.run(t.Context(), trial, false), "There is a VPS called "+trial+" already")
	if got := actions(requests()); got != "facts ready forget exists" {
		t.Errorf("did %s", got)
	}
}

func TestQuietly(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ problem, fails, want string }{
		{"", "", ""},
		{"careful", "", ""},
		{"it broke\n", "yes", "it broke"},
		{"", "yes", "Could not install VPS Agent"},
	} {
		steps := screen(t, "").Steps("One")
		err := steps.Run("One", func(step *terminal.Step) error {
			return quietly(exec.Command(self, "talk", "done", tc.problem, tc.fails), step)
		})
		steps.End()
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.HasPrefix(err.Error(), tc.want)) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestPrivateDirRefusesWhatOthersMade(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	write(t, file, "x")
	wantError(t, privateDir(file, ""), "did not make")
	if windows.GetCurrentProcessToken().IsElevated() {
		return // what an administrator makes is fine
	}
	folder := t.TempDir()
	wantError(t, privateDir(folder, ""), "did not make")
	if err := os.WriteFile(filepath.Join(folder, "x"), nil, 0o600); err != nil {
		t.Errorf("changed the rights anyway: %v", err)
	}
}

func TestSameFile(t *testing.T) {
	dir := t.TempDir()
	a, b, c := filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "c")
	write(t, a, "one")
	write(t, b, "one")
	write(t, c, "two")
	missing := filepath.Join(dir, "missing")
	if got := []bool{sameFile(a, b), sameFile(a, c), sameFile(a, missing), sameFile(missing, missing)}; !reflect.DeepEqual(got, []bool{true, false, false, false}) {
		t.Error(got)
	}
	if err := setup.CheckName(usualServer); err != nil {
		t.Error(err)
	}
}
