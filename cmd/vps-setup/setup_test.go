//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
		playProgram(os.Args[1:])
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
	if state := os.Getenv(fakeState); state != "" {
		fmt.Printf("%s", answerFrom(state, r))
		return
	}
	fmt.Print(`{"result":null}`)
}

// onPC is a computer on which PowerShell gives these answers, by action, and somebody types.
func onPC(t *testing.T, typed string, answers map[string]string) (in installer, requests func() []request) {
	t.Helper()
	list := map[string]json.RawMessage{}
	for action, answer := range answers {
		list[action] = json.RawMessage(answer)
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	spareDrive(t, t.TempDir())
	dir := t.TempDir()
	log := filepath.Join(dir, "requests")
	t.Setenv(fakeAnswers, string(raw))
	t.Setenv(fakeRequests, log)
	t.Setenv("PATH", t.TempDir()) // so that shutdown.exe cannot be found, whatever happens
	in = installerIn(t, dir)
	in.screen = screen(t, typed)
	if err := os.MkdirAll(in.dir, 0o700); err != nil {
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

func actions(list []request) string {
	var names []string
	for _, r := range list {
		names = append(names, r.Action)
	}
	return strings.Join(names, " ")
}

const (
	goodPC   = `{"result":{"edition":"Professional","memory":34212929536,"threads":20,"virtualization":true,"hyperV":true,"cables":1}}`
	noHyperV = `{"result":{"edition":"Professional","memory":34212929536,"threads":20,"virtualization":true,"hyperV":false,"cables":1}}`
	broken   = `{"error":"broken"}`
)

func TestCheck(t *testing.T) {
	for _, tc := range []struct{ change, want string }{
		{`"edition":"CoreSingleLanguage"`, "Windows Home"},
		{`"otherUser":true`, "not an administrator"},
		{`"virtualization":false`, "BIOS"},
		{`"memory":4294967296`, "at least 8 GB"},
		{`"arm":true`, "ARM processor"},
	} {
		// In JSON, the last one counts.
		in, _ := onPC(t, "", map[string]string{"facts": strings.TrimSuffix(goodPC, "}}") + "," + tc.change + "}}"})
		_, err := in.check(t.Context())
		wantError(t, err, tc.want)
	}
	// Windows keeps a part of the 8 GB for itself.
	in, _ := onPC(t, "", map[string]string{"facts": strings.Replace(goodPC, "34212929536", "8450572288", 1)})
	if f, err := in.check(t.Context()); err != nil || f.memoryGB() != 8 {
		t.Errorf("%+v, %v", f, err)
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
		name   string
		drives []drive
		want   string // the letters, the best one first
		err    string
	}{
		{name: "all kinds", drives: []drive{system, hdd, ssd, other, small}, want: "ECFD"},
		{name: "only one fits", drives: []drive{tightSystem, small, hdd}, want: "D"},
		{name: "nothing fits", drives: []drive{tightSystem, small}, err: "60 GB"},
		{name: "no drives", err: "60 GB"},
		{name: "no room for the downloads", drives: []drive{hdd, fullSystem}, err: "for the downloads"},
	} {
		got, err := fitting(tc.drives, plan{Name: usualName})
		letters := ""
		for _, d := range got {
			letters += d.Letter
		}
		if tc.err != "" {
			wantError(t, err, tc.err)
		} else if err != nil || letters != tc.want {
			t.Errorf("%s: %s, %v; want %s", tc.name, letters, err, tc.want)
		}
	}
	// A drive that was chosen before the restart is not asked for again, unless it is full or gone.
	for before, asks := range map[string]bool{"D": false, "G": true, "X": true} {
		answers := map[string]string{"facts": strings.Replace(goodPC, "\"hyperV\":true", "\"hyperV\":false", 1), "enable": broken}
		raw, _ := json.Marshal(map[string]any{"result": []drive{system, hdd, small}})
		answers["drives"] = string(raw)
		in, _ := onPC(t, "", answers)
		write(t, in.pc.self, "this program")
		store, err := in.keys(mainVPS)
		public, err2 := store.Make()
		if err := errors.Join(err, err2, in.savePlan(plan{Name: usualName, Drive: before, Server: setup.Server{Name: "home", RootHash: "x", HostKey: public}})); err != nil {
			t.Fatal(err)
		}
		err = in.run(t.Context(), usualName, true, func(func()) {})
		if isAsked := errors.Is(err, terminal.ErrNoWindow); isAsked != asks || !asks && !strings.Contains(err.Error(), "broken") {
			t.Errorf("%s: %v", before, err)
		}
	}
}

func TestMachine(t *testing.T) {
	in := installer{dir: `C:\ProgramData\VPS Control`}
	for _, tc := range []struct {
		memoryGB, threads, freeGB          int64
		cpu, startupGB, minGB, maxGB, disk int
		autoStart                          string
	}{
		{32, 20, 500, 16, 4, 2, 24, 400, "Nothing"},
		{128, 32, 1000, 28, 4, 2, 96, 800, "Nothing"},
		{8, 4, 60, 2, 4, 2, 4, 48, "Nothing"}, // the least that setup accepts
		{8, 1, 60, 2, 4, 2, 4, 48, "Nothing"},
	} {
		p := plan{Name: usualName}
		r := in.machine(p, facts{Memory: tc.memoryGB * gigabyte, Threads: int(tc.threads)}, drive{Free: tc.freeGB * gigabyte}, "ubuntu.vhd")
		want := request{Action: "create", Name: usualName, Folder: filepath.Join(in.dir, usualName), Image: "ubuntu.vhd", CD: filepath.Join(in.dir, usualName, "setup.iso"),
			Pipe: `\\.\pipe\vps-setup-vps`, MAC: usualMAC, CPU: tc.cpu, StartupGB: tc.startupGB, MinGB: tc.minGB, MaxGB: tc.maxGB, DiskGB: tc.disk, AutoStart: tc.autoStart}
		if !reflect.DeepEqual(r, want) {
			t.Errorf("\n%+v, want\n%+v", r, want)
		}
	}
}

func TestThePlanOutlivesTheRestart(t *testing.T) {
	const password = "long enough"
	drives := fmt.Sprintf(`{"result":[{"letter":"C","kind":"SSD","free":%d,"size":%[1]d,"isSystem":true},{"letter":"D","kind":"HDD","free":%[1]d,"size":%[1]d}]}`, 100*gigabyte)
	answers := map[string]string{"facts": noHyperV, "drives": drives, "resume": broken}
	in, requests := onPC(t, "2\nBad Name\nhome\n"+password+"\n"+password+"\n2\n\n", answers)
	if err := os.Remove(in.dir); err != nil { // the first time, there is none
		t.Fatal(err)
	}
	write(t, in.pc.self, "this program")
	wantError(t, in.run(t.Context(), usualName, false, func(func()) {}), "broken")
	if got := actions(requests()); got != "facts drives machines enable resume" {
		t.Errorf("did %s", got)
	}
	program := filepath.Join(in.programDir(), "vps-setup.exe")
	if last := requests()[4]; last.Program != program || !isThere(program) {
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
	in, requests = onPC(t, "", answers)
	write(t, in.pc.self, "this program")
	in.dir = dir
	wantError(t, in.run(t.Context(), usualName, true, func(func()) {}), "broken")
	if got := actions(requests()); got != "facts drives enable resume" {
		t.Errorf("did %s", got)
	}

	// The VPS is there: somebody opened setup twice.
	in, requests = onPC(t, "", map[string]string{"facts": goodPC, "exists": `{"result":true}`})
	in.dir = dir
	wantError(t, in.run(t.Context(), usualName, true, func(func()) {}), "has a VPS already")
	if got := actions(requests()); got != "facts ready forget exists" {
		t.Errorf("did %s", got)
	}
	if isThere(filepath.Join(dir, "plan.json")) {
		t.Error("the plan, which has the passwords, is still there")
	}
}

func TestNothingBeginsOnTheWrongPC(t *testing.T) {
	in, requests := onPC(t, "", map[string]string{"facts": strings.Replace(goodPC, `"cables":1`, `"cables":0`, 1), "drives": `{"result":[]}`, "exists": `{"result":false}`})
	wantError(t, in.run(t.Context(), usualName, false, func(func()) {}), "network cable")
	if got := actions(requests()); strings.Contains(got, "create") || strings.Contains(got, "enable") {
		t.Errorf("did %s", got)
	}
	// Such a PC does not count as one with an installation. The folder is only there when one has begun.
	in, _ = onPC(t, "", map[string]string{"facts": strings.Replace(goodPC, "Professional", "Core", 1)})
	t.Setenv("AppData", t.TempDir()) // or VPS Connect of whoever runs this test counts
	if err := os.Remove(in.dir); err != nil {
		t.Fatal(err)
	}
	for name, begin := range map[string]func() error{"add": func() error { return in.add(t.Context(), options{}, func(func()) {}) }, "update": func() error { return in.update(t.Context()) }} {
		wantError(t, begin(), "Windows Home")
		if isThere(in.dir) || in.isHere() {
			t.Errorf("%s was refused, and left its folder", name)
		}
	}
	// The task at sign-in goes even when Hyper-V does not work, or it would come back every time.
	in, requests = onPC(t, "", map[string]string{"facts": goodPC, "ready": broken})
	wantError(t, in.run(t.Context(), usualName, false, func(func()) {}), "broken")
	if got := actions(requests()); got != "facts ready forget" {
		t.Errorf("did %s", got)
	}
}

func TestDriveOfTheVPS(t *testing.T) {
	in := installerIn(t, t.TempDir())
	if err := os.MkdirAll(in.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := plan{Name: usualName}
	for content, want := range map[string]string{"": in.dir, "D": filepath.Join(in.pc.root("D"), product), "d": in.dir, "D:": in.dir, `..\x`: in.dir} {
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
	if err := patiently(func() error { return os.RemoveAll(folder) }); err != nil || isThere(folder) {
		t.Error(err)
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
	p := plan{Name: fmt.Sprintf("test-%d", os.Getpid())} // others may use the usual name at the same time
	vps := map[string]string{"facts": goodPC, "exists": `{"result":true}`}
	in, requests := onPC(t, "1\n", vps)
	write(t, in.key(p, windowsKey), "damaged, so that this test never connects")
	write(t, in.cd(p), "the private key of the VPS")

	serial(t, p, "Ubuntu\r\n@@vps step Downloading\r\n@@vps log no network\r\n@@vps failed\r\n")
	_, err := in.goOn(t.Context(), p)
	wantError(t, err, "no network")
	wantError(t, err, "delete this VPS")
	wantError(t, err, `" delete`)
	if !isThere(in.key(p, windowsKey)) || !isThere(in.cd(p)) || isThere(in.key(p, addressFile)) {
		t.Error("the next try would not work")
	}
	if got := actions(requests()); got != "start" {
		t.Errorf("did %s", got)
	}

	write(t, in.key(p, addressFile), "") // a power cut
	serial(t, p, "@@vps step Starting\r\n@@vps ready \r\n@@vps ready 192.0.2.7\r\n")
	in.screen = screen(t, "1\n")
	_, err = in.goOn(t.Context(), p)
	wantError(t, err, "not a valid key file")
	if got := actions(requests()); !strings.HasSuffix(got, "start start eject") {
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

func TestUpdate(t *testing.T) {
	for _, tc := range []struct {
		name         string
		answers      map[string]string
		isUnfinished bool
		want         string
	}{
		{"no VPS", map[string]string{"facts": goodPC, "exists": `{"result":false}`, "drives": `{"result":[]}`}, false, "The command add makes one"},
		{"before the restart", map[string]string{"facts": noHyperV, "drives": `{"result":[]}`}, false, "The command add makes one"},
		{"unfinished", map[string]string{"facts": goodPC, "exists": `{"result":true}`}, true, "The command add goes on"},
		{"not made by setup", map[string]string{"facts": goodPC, "exists": `{"result":true}`}, false, "has no key for it"},
	} {
		in, requests := onPC(t, "", tc.answers)
		if tc.isUnfinished {
			write(t, in.key(plan{Name: usualName}, windowsKey), "key")
		}
		wantError(t, in.update(t.Context()), tc.want)
		if got := actions(requests()); !strings.HasPrefix(got, "facts") || strings.Contains(got, "start") {
			t.Errorf("%s: did %s", tc.name, got)
		}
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
