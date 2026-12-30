//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/crypto/bcrypt"

	"vps-control/internal/agent"
	orders "vps-control/internal/host"
	"vps-control/internal/hostupdate"
	vm "vps-control/internal/machine"
	"vps-control/internal/setup"
	"vps-control/internal/tunnel"
)

// pretendMac is a Mac in a folder, with launchd, its firewall and vfkit. Everything on it belongs to the user of the test.
type pretendMac struct {
	*testing.T
	host
	m          mac
	root, home string

	did     []string
	calls   int
	cutAt   int             // the call at which the power goes, or 0. Nothing works after it
	dies    bool            // the cut also ends setup itself, and is not only an error
	loaded  map[string]bool // services, with their domain
	isSlow  bool            // a service only ends when somebody kills it
	vms     map[int]string  // the processes of vfkit
	answers map[string]string
	status  vm.Status
	servers map[string]running // the VPSs that run
	console string
}

const (
	goodVfkit  = "vfkit"
	macConnect = `#!/bin/sh
[ "$1" = disconnect ] || exit 1
rm -rf "$HOME/Library/Application Support/VPS Control" "$HOME/Library/LaunchAgents/vps-control.connect.plist"
exit 10
`
)

func newPretendMac(t *testing.T, exchanges ...exchange) (p *pretendMac, shown func() string) {
	t.Helper()
	setup.RootCost = bcrypt.MinCost
	root, err := os.MkdirTemp("/tmp", "") // the path of a socket cannot be long, and that of t.TempDir can
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if len(exchanges) == 0 { // a virtual machine, and nothing more
		exchanges = []exchange{{"", "1\n"}}
	}
	before := isMac
	isMac = true
	t.Cleanup(func() { isMac = before })
	t.Setenv("SUDO_UID", "")
	s, shown := talk(t, exchanges...)
	spareDrive(t, t.TempDir())
	home := filepath.Join(root, "Users/me")
	p = &pretendMac{T: t, root: root, home: home, loaded: map[string]bool{}, vms: map[int]string{}, servers: map[string]running{},
		console: "@@vps step Downloading Docker\n@@vps ready 10.213.76.2\n", status: vm.Status{State: vm.Running, CPU: 1, MemoryGB: 4},
		answers: map[string]string{
			"sw_vers -productVersion": "15.3.1\n", "sysctl -n kern.hv_support": "1\n", "sysctl -n hw.memsize": fmt.Sprintln(16 * gigabyte),
			"fdesetup status": "FileVault is On.\n", "socketfilterfw --getglobalstate": "Firewall is enabled. (State = 1)\n",
			"dscacheutil -q user": fmt.Sprintf("name: me\npassword: ********\nuid: %d\ngid: %d\ndir: %s\nshell: /bin/zsh\ngecos: Me\n\n", os.Getuid(), os.Getgid(), home),
		}}
	for _, folder := range []string{daemons, "/Library/Application Support", "/var/run", "/var/db", "/usr/local", filepath.Dir(firewall), "/Users/me/Library/LaunchAgents", "/Users/me/Library/Application Support", "/Users/me/Library/Caches"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(root, firewall), "")
	p.m = mac{
		root: root, run: p.run, commands: func(string) (map[int]string, error) { return p.vms, nil },
		kill:    func(pid int) error { delete(p.vms, pid); return nil },
		isVfkit: func(path string) bool { raw, _ := os.ReadFile(path); return string(raw) == goodVfkit },
		download: func(_ context.Context, path string, _ func(done, total int64)) error {
			if err := p.cut(); err != nil {
				return err
			}
			p.did = append(p.did, "download vfkit")
			return os.WriteFile(path, []byte(goodVfkit), 0o755)
		},
	}
	p.host = host{
		guest:  guest{config: connectFolder(home), cache: p.m.cacheOf(home), unit: p.m.connectUnit(home), self: filepath.Join(root, "download")},
		places: p.m.places(), system: p.m, screen: s, isRoot: true, isSmall: true,
		payload: fstest.MapFS{
			"payload/vps-control": {Data: []byte("control")}, "payload/vps-sites": {Data: []byte("sites")}, "payload/agent-pool.tar": {Data: []byte("tar")}, "payload/install.sh": {Data: []byte("sh")},
			"payload/vps-agent": {Data: []byte("agent")}, "payload/vps-connect": {Data: []byte(macConnect)},
		},
		supervisor: func(name string) vm.Client {
			return vm.Client{Socket: filepath.Join(root, macSockets, name, "control.sock")}
		},
		download: func(_ context.Context, path string, _ func(done, total int64)) error {
			return errors.Join(p.cut(), os.WriteFile(path, image(), 0o600))
		},
	}
	write(t, p.self, "setup")
	t.Cleanup(p.turnOff)
	for _, wait := range []struct {
		what *time.Duration
		test time.Duration
	}{{&connectWithin, 50 * time.Millisecond}, {&beginsWithin, 50 * time.Millisecond}, {&lookEvery, 5 * time.Millisecond}, {&unloadWithin, 100 * time.Millisecond}} {
		before := *wait.what
		*wait.what = wait.test
		t.Cleanup(func() { *wait.what = before })
	}
	return p, shown
}

func (p *pretendMac) cut() error {
	if p.calls++; p.cutAt > 0 && p.calls >= p.cutAt {
		return errPower
	}
	return nil
}

var errPower = errors.New("the power is gone")

func (p *pretendMac) run(_ context.Context, program string, args ...string) (string, error) {
	if !filepath.IsAbs(program) {
		p.Errorf("%s has no whole path, so others could put a program there that root starts", program)
	}
	words := strings.Join(append([]string{filepath.Base(program)}, args...), " ")
	last := args[len(args)-1]
	if program == launchctl && args[0] == "print" {
		if last == "system" {
			said := "com.apple.xpc.launchd.domain.system = {\n\tservices = {\n"
			for service := range p.loaded {
				if label, isSystem := strings.CutPrefix(service, systemDomain); isSystem {
					said += "\t\t     123      - \t" + label + "\n"
				}
			}
			return said + "\t}\n\tdisabled services = {\n\t\t\"vps-control.machine.off\" => enabled\n\t}\n}\n", nil
		}
		if !p.loaded[last] {
			return "", errors.New("launchctl: exit status 113 Could not find service")
		}
		return "state = running\n", nil
	}
	if answer, ok := p.answers[words]; ok {
		return answer, nil
	}
	if program == firewall && last == "--listapps" {
		raw, _ := os.ReadFile(p.path("firewall"))
		return "Total number of apps = 1 \n\n" + string(raw), nil
	}
	if strings.HasPrefix(words, "sysctl") {
		return "", errors.New("sysctl: unknown oid")
	}
	if err := p.cut(); err != nil {
		if p.dies {
			panic(err)
		}
		return "", err
	}
	p.did = append(p.did, words)
	switch {
	case program == launchctl && args[0] == "bootstrap":
		service := args[1] + "/" + strings.TrimSuffix(filepath.Base(last), ".plist")
		if !exists(last) || p.loaded[service] {
			return "", errors.New("Bootstrap failed: 5: Input/output error")
		}
		return "", p.launch(service)
	case program == launchctl && args[0] == "bootout" && p.isSlow:
		return "", errors.New("Boot-out failed: 36: Operation now in progress")
	case program == launchctl && (args[0] == "bootout" || args[0] == "kill" && p.isSlow):
		delete(p.loaded, last)
		if name, isMachine := machineIn(last); isMachine {
			p.turnOffOne(name)
		}
	case program == firewall && args[0] == "--add":
		raw, _ := os.ReadFile(p.path("firewall")) // the real one adds the same program again, too
		if len(raw) > 0 {
			p.Errorf("a second rule for %s", last)
		}
		write(p.T, p.path("firewall"), string(raw)+"1 : "+last+" \n \t ( Allow incoming connections ) \n")
	case program == firewall && args[0] == "--remove":
		_ = os.Remove(p.path("firewall"))
	}
	return "", nil
}

func (p *pretendMac) path(path string) string { return filepath.Join(p.root, path) }

// launch is what launchd starts. The VPS is ready at once.
func (p *pretendMac) launch(service string) error {
	p.loaded[service] = true
	if name, isMachine := machineIn(service); isMachine {
		return p.turnOn(name)
	}
	if service == systemDomain+agentLabel && exists(p.program("vps-agent")) {
		p.log("agent", "VPS Agent starts\n")
		for _, name := range p.withAgent() {
			p.log("agent", agent.ConnectedTo(name)+"\n")
		}
	}
	return nil
}

func (p *pretendMac) log(name, text string) {
	file, err := os.OpenFile(p.m.log(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = file.WriteString(text)
		file.Close()
	}
	if err != nil {
		p.Error(err)
	}
}

func (p *pretendMac) turnOn(name string) error {
	vps, err := turnOnIn(p.path(filepath.Join(macSockets, name)), func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(p.status) }, &p.console)
	if err == nil {
		p.servers[name] = vps
	}
	return err
}

func (p *pretendMac) turnOff() {
	for name := range p.servers {
		p.turnOffOne(name)
	}
}

// turnOffOne leaves the folder of the sockets, as the supervisor does.
func (p *pretendMac) turnOffOne(name string) {
	if vps, isOn := p.servers[name]; isOn {
		vps.turnOff()
		delete(p.servers, name)
	}
}

// machineIn is the VPS of a service.
func machineIn(service string) (name string, isMachine bool) {
	return strings.CutPrefix(service, systemDomain+machineLabel+".")
}

// powerCut ends everything that runs. What launchd has files of comes back with the computer.
func (p *pretendMac) powerCut() {
	p.turnOff()
	clear(p.loaded)
	clear(p.vms)
	_ = os.RemoveAll(p.path(macSockets))
	p.cutAt = 0
	files, _ := filepath.Glob(p.path(plistOf("*")))
	for _, file := range files {
		if err := p.launch(systemDomain + strings.TrimSuffix(filepath.Base(file), ".plist")); err != nil {
			p.Error(err)
		}
	}
}

func (p *pretendMac) tree() string {
	var all strings.Builder
	err := filepath.WalkDir(p.root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(&all, "%s %s", strings.TrimPrefix(path, p.root), info.Mode())
		if info.Mode().IsRegular() && info.Size() < 1<<20 { // a disk has gigabytes of nothing
			raw, _ := os.ReadFile(path)
			fmt.Fprintf(&all, " %q", raw)
		}
		all.WriteString("\n")
		return nil
	})
	if err != nil {
		p.Fatal(err)
	}
	return all.String()
}

func (p *pretendMac) do(want int, args ...string) error {
	p.Helper()
	code, err := appOn(p.host, p.host.screen).run(p.Context(), args)
	if code != want {
		p.Errorf("%q: %d, %v, want %d. It did:\n%s", args, code, err, want, strings.Join(p.did, "\n"))
	}
	return err
}

// macAnswers are for the virtual machine, the name, the password twice, the place of the spare key, and the last question.
const macAnswers = "1\nserver\nlong password\nlong password\n2\n\n"

func (p *pretendMac) isClean(before string) {
	p.Helper()
	if after := p.tree(); after != before {
		p.Error(differences(before, after))
	}
	if len(p.loaded)+len(p.vms) > 0 {
		p.Errorf("still there: %v, %v", p.loaded, p.vms)
	}
}

func TestMacInstallAndRemove(t *testing.T) {
	p, shown := newPretendMac(t, exchange{"", macAnswers + ownPassword + "\n" + ownPassword + "\n"})
	before := p.tree()
	if err := p.do(exitDone, "uninstall", "--check"); err != nil || p.tree() != before {
		t.Fatal("a look changed something", err)
	}
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	t.Log(strings.Join(p.did, "\n"))
	for _, text := range []string{"Preview", "lid closed", "FileVault", "vfkit"} {
		if !strings.Contains(shown(), text) {
			t.Errorf("nobody hears about %s before the installation", text)
		}
	}
	s, err := vm.Load(p.settingsOf(usualName))
	if err != nil || s.Port != tunnel.Port || s.Hypervisor != p.program(vfkitFile) || s.Folder != p.folder(usualName) {
		t.Errorf("%+v, %v", s, err)
	}
	const ours = "/Library/Application Support/VPS Control/"
	for path, mode := range map[string]fs.FileMode{
		ours + "agent.conf": 0o400, ours + "vps.json": 0o640, ours + "computer.json": 0o644, ours + "agent/update": 0o600, ours + "off/vps-control.machine.vps.plist": 0o644,
		ours + "bin/vps-setup": 0o755, ours + "bin/vps-agent": 0o755, ours + "bin/vfkit": 0o755,
		ours + "machines/vps": 0o700 | fs.ModeDir, ours + "machines/vps/disk.raw": 0o600, ours + "updates/work": 0o700 | fs.ModeDir, ours + "logs": 0o700 | fs.ModeDir,
		plistOf(agentLabel): 0o644, plistOf(updateLabel): 0o644, plistOf(recoverLabel): 0o644,
		"/Users/me/vps-key.conf": 0o600,
	} {
		if info, err := os.Stat(p.path(path)); err != nil || info.Mode() != mode {
			t.Errorf("%s: %v, %v", path, info, err)
		}
	}
	for _, path := range []string{"machines/keys-vps", "machines/vps/seed.iso", "machines/ubuntu.img"} {
		if exists(p.path(ours + path)) {
			t.Errorf("%s is still there", path)
		}
	}
	if !p.loaded["system/vps-control.agent"] || !p.loaded["system/vps-control.update"] || !p.loaded["system/vps-control.machine.vps"] {
		t.Errorf("%v", p.loaded)
	}
	if p.loaded["system/vps-control.recover"] { // it would run beside this
		t.Error("the repair of an update has started")
	}
	_ = p.do(exitFailed, "add") // there is one already
	store, _ := p.keys(mainVPS)
	key, err := store.Find(nil)
	if err != nil {
		t.Fatal(err)
	}
	tells(t, store, orders.Owner{PasswordHash: rightHash(), HostKey: key.Public, Challenge: "first"})
	for _, turn := range []string{"on", "off"} { // macOS starts what is in its own folder with the computer
		_ = p.do(exitDone, "autostart", turn)
		if p.m.startsAtBoot(usualName) != (turn == "on") || exists(p.m.offFile(usualName)) != (turn == "off") || p.servers[usualName].control == nil {
			t.Errorf("autostart %s", turn)
		}
	}
	_ = p.do(exitDone, "stop")
	_ = p.do(exitDone, "start")
	_ = p.do(exitSomethingThere, "uninstall", "--check")
	p.vms[7] = "vfkit --device virtio-blk,path=" + p.folder(usualName) + "/disk.raw --device x"
	write(t, tunnel.AddressesFile(p.agentFile(usualName)), "192.0.2.1:51820") // the agent notes where the VPS answered
	_ = p.do(exitGone, "uninstall", "--yes")
	p.isClean(before)
	_ = p.do(exitDone, "uninstall", "--check")
}

// Whatever call is the last one before the power goes, the installation can go on, and can be removed.
func TestMacCutOff(t *testing.T) {
	for _, isResumed := range []bool{false, true} {
		for at := 1; ; at++ {
			p, shown := newPretendMac(t, exchange{"", macAnswers + macAnswers})
			before := p.tree()
			p.cutAt = at
			_, err := appOn(p.host, p.host.screen).run(t.Context(), []string{"add"})
			if err == nil {
				t.Logf("%d calls", p.calls)
				if at != p.calls+1 || at < 8 {
					t.Errorf("cut at %d, and it says that it is done", at)
				}
				break
			}
			if !strings.Contains(err.Error(), errPower.Error()) {
				t.Fatalf("%d: %v", at, err)
			}
			p.powerCut()
			if isResumed {
				if err := p.do(exitDone, "resume"); err != nil {
					t.Fatalf("%d: %v\n%s", at, err, shown())
				}
				if p.unfinished() != "" {
					t.Errorf("%d: it is still not done", at)
				}
			}
			_ = p.do(exitGone, "uninstall", "--yes")
			p.isClean(before)
			if t.Failed() {
				t.Fatalf("cut at %d, resumed %t", at, isResumed)
			}
		}
	}
}

// A removal that was cut off anywhere can also go on, after the Mac has started again.
func TestMacRemovalCutOff(t *testing.T) {
	for at := 1; ; at++ {
		p, shown := newPretendMac(t, exchange{"", macAnswers})
		before := p.tree()
		if err := p.do(exitDone, "add"); err != nil {
			t.Fatalf("%v\n%s", err, shown())
		}
		p.calls, p.cutAt, p.dies = 0, at, true
		isDone := func() (isDone bool) {
			defer func() {
				if why := recover(); why != nil && why != errPower {
					panic(why)
				}
			}()
			_ = p.do(exitGone, "uninstall", "--yes")
			return true
		}()
		if isDone {
			if t.Logf("%d calls", p.calls); at < 4 {
				t.Error("it did not do much")
			}
			return
		}
		p.powerCut()
		_ = p.do(exitGone, "uninstall", "--yes")
		if p.isClean(before); t.Failed() {
			t.Fatalf("cut at %d", at)
		}
	}
}

// Each trace can be there alone.
func TestMacTraces(t *testing.T) {
	for name, plant := range map[string]func(*pretendMac){
		"programs":        func(p *pretendMac) { write(t, p.program("vps-setup"), "x") },
		"half of vfkit":   func(p *pretendMac) { write(t, p.program(vfkitFile)+newFile, "x") },
		"settings":        func(p *pretendMac) { write(t, p.settingsOf(usualName), "{}") },
		"half a setting":  func(p *pretendMac) { write(t, p.settingsOf(usualName)+newFile, "{") },
		"computer":        func(p *pretendMac) { write(t, p.computerFile(), `{"packages":[],"firewall":[]}`) },
		"an empty folder": func(p *pretendMac) { _ = os.MkdirAll(p.settings, 0o755) },
		"disk":            func(p *pretendMac) { write(t, filepath.Join(p.folder(usualName), diskFile), "x") },
		"other VPS":       func(p *pretendMac) { write(t, filepath.Join(p.folder("web"), diskFile), "x") },
		"keys":            func(p *pretendMac) { write(t, p.key(usualName, agentKey), "x") },
		"decision":        func(p *pretendMac) { write(t, p.decidedFile(), "") },
		"image":           func(p *pretendMac) { write(t, filepath.Join(p.data, imageFile), "x") },
		"service":         func(p *pretendMac) { write(t, p.path(plistOf(updateLabel)), "x") },
		"service of a VPS": func(p *pretendMac) {
			write(t, p.path(plistOf(labelOf("web"))), "x")
		},
		"updates":          func(p *pretendMac) { write(t, filepath.Join(p.workFolder(), "lock"), "") },
		"trigger":          func(p *pretendMac) { write(t, p.trigger, "") },
		"log":              func(p *pretendMac) { write(t, p.m.log(usualName), "") },
		"sockets":          func(p *pretendMac) { write(t, p.path(macSockets+"/vps/vfkit.sock"), "") },
		"firewall":         func(p *pretendMac) { _ = p.m.allow(t.Context()) },
		"VPS that runs":    func(p *pretendMac) { p.loaded["system/vps-control.machine.web"] = true },
		"agent that runs":  func(p *pretendMac) { p.loaded["system/vps-control.agent"] = true },
		"VPS without us":   func(p *pretendMac) { p.vms[7] = "vfkit --device virtio-blk,path=" + p.folder("web") + "/disk.raw" },
		"connect":          func(p *pretendMac) { write(t, filepath.Join(p.guest.config, "vps-connect"), "x") },
		"unit of a person": func(p *pretendMac) { write(t, p.guest.unit, "x") },
		"downloads":        func(p *pretendMac) { write(t, filepath.Join(p.cache, "1.0.0", "vps-setup"), "x") },
		"all that is empty": func(p *pretendMac) {
			_ = errors.Join(p.makeFolders(), os.MkdirAll(p.data, 0o755), os.Remove(filepath.Dir(p.command)))
		},
	} {
		p, shown := newPretendMac(t)
		before := p.tree()
		plant(p)
		_ = p.do(exitSomethingThere, "uninstall", "--check")
		if err := p.do(exitGone, "uninstall", "--yes"); err != nil {
			t.Errorf("%s: %v\n%s", name, err, shown())
		}
		_ = p.do(exitDone, "uninstall", "--check")
		p.isClean(before)
		if t.Failed() {
			t.Fatal(name)
		}
	}
}

// Everything of ours is in one folder. What somebody else has put there stays, and so does the folder.
func TestMacStays(t *testing.T) {
	for _, path := range []string{"notes.txt", "machines/Notes of the owner", "folder/x"} {
		p, shown := newPretendMac(t)
		write(t, p.settingsOf("agent"), "{}")
		write(t, p.program("vps-setup"), "x")
		theirs := filepath.Join(p.settings, path)
		write(t, theirs, "x")
		if err := p.do(exitGone, "uninstall", "--yes"); err != nil {
			t.Fatalf("%s: %v\n%s", path, err, shown())
		}
		if !exists(theirs) || exists(p.programs) || exists(p.settingsOf("agent")) {
			t.Errorf("%s: %s", path, p.tree())
		}
		if !strings.Contains(strings.Join(strings.Fields(shown()), " "), "did not make") {
			t.Errorf("nobody hears about %s:\n%s", path, shown())
		}
		_ = p.do(exitDone, "uninstall", "--check")
	}
	// A virtual machine of somebody else, and one that only has a similar path.
	p, _ := newPretendMac(t)
	p.vms[1], p.vms[2] = "vfkit --device virtio-blk,path=/Users/me/disk.raw", "vfkit --device virtio-blk,path="+p.data+" 2/web/disk.raw"
	_ = p.do(exitDone, "uninstall", "--check")
	if len(p.vms) != 2 {
		t.Error(p.vms)
	}
	// A link in the place of the programs leads to something that is not ours.
	write(t, p.path("mine/x"), "x")
	if err := errors.Join(os.MkdirAll(p.settings, 0o755), os.Symlink(p.path("mine"), p.programs)); err != nil {
		t.Fatal(err)
	}
	wantError(t, p.do(exitFailed, "uninstall", "--yes"), "is not a folder")
	if !exists(p.path("mine/x")) {
		t.Error("the removal followed a link")
	}
}

func TestMacChecks(t *testing.T) {
	others := func(path string) func(*pretendMac) {
		return func(p *pretendMac) {
			_ = os.MkdirAll(p.path(path), 0o755)
			if err := os.Chmod(p.path(path), 0o775); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, tc := range map[string]struct {
		how  func(*pretendMac)
		want string
	}{
		"old macOS":         {func(p *pretendMac) { p.answers["sw_vers -productVersion"] = "13.7\n" }, "macOS 14 or newer"},
		"no virtualization": {func(p *pretendMac) { p.answers["sysctl -n kern.hv_support"] = "0\n" }, "cannot run virtual machines"},
		"others may write":  {others("/Library/Application Support"), "chmod go-w"},
		"a planted folder":  {others("/Library/Application Support/VPS Control/bin"), "chmod go-w"},
		"a link": {func(p *pretendMac) {
			_ = errors.Join(os.Mkdir(p.path("x"), 0o755), os.Symlink(p.path("x"), p.settings))
		}, "does not belong to root"},
	} {
		p, _ := newPretendMac(t)
		tc.how(p)
		before := p.tree()
		wantError(t, p.do(exitFailed, "add"), tc.want)
		if p.tree() != before || len(p.did) > 0 {
			t.Errorf("%s: it changed something", name)
		}
	}
	p, _ := newPretendMac(t)
	p.answers["sysctl -n hw.optional.arm64"] = "1\n"
	if err := p.m.check(t.Context()); runtime.GOARCH == "amd64" {
		wantError(t, err, "Apple silicon")
	} else if err != nil {
		t.Error(err)
	}
}

func TestMacUpdate(t *testing.T) {
	p, _ := newPretendMac(t, exchange{"", macAnswers})
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatal(err)
	}
	// launchd starts it once by itself sometimes, right after the installation.
	if info, err := os.Stat(p.trigger); err != nil || !info.ModTime().Equal(neverAsked) {
		t.Error("the trigger looks as if somebody had asked for an update", err)
	}
	if err := p.host.runService(t.Context(), true); err != nil {
		t.Error(err)
	}
	if status, err := hostupdate.ReadStatus(p.updates); status != nil || err != nil {
		t.Errorf("nobody has asked for an update: %+v, %v", status, err)
	}
	kept := p.keep()
	for _, file := range []string{p.program("vps-setup"), p.program("vps-agent"), p.program(vfkitFile), p.path(plistOf(agentLabel)), p.m.offFile(usualName)} {
		if !slices.Contains(kept, file) {
			t.Errorf("an update that fails does not put back %s", file)
		}
	}
	p.payload.(fstest.MapFS)["payload/vps-agent"].Data = []byte("newer agent")
	for _, command := range []string{"update", "programs"} {
		p.did = nil
		write(t, p.self, "newer setup")
		write(t, p.program(vfkitFile), "vfkit of an older version")
		write(t, p.m.offFile(usualName), "old")
		if err := p.do(exitDone, command); err != nil {
			t.Fatal(err)
		}
		for file, want := range map[string]string{p.program("vps-agent"): "newer agent", p.program("vps-setup"): "newer setup", p.program(vfkitFile): goodVfkit} {
			if raw, _ := os.ReadFile(file); string(raw) != want {
				t.Errorf("%s is %q", file, raw)
			}
		}
		if raw, _ := os.ReadFile(p.m.offFile(usualName)); !strings.Contains(string(raw), "<string>vps</string>") {
			t.Errorf("the service of the VPS: %s", raw)
		}
		did := strings.Join(p.did, "\n")
		if !strings.Contains(did, "bootout system/"+agentLabel) || strings.Contains(did, "bootout system/"+machineLabel) || strings.Contains(did, "bootout system/"+updateLabel) {
			t.Errorf("only the agent has to restart:\n%s", did)
		}
		if !strings.Contains(did, "--add") {
			t.Error("the firewall only knows the agent from before")
		}
	}
	// What the agent has said before its restart does not count.
	run := p.m.run
	p.m.run = func(ctx context.Context, program string, args ...string) (string, error) {
		said, err := run(ctx, program, args...)
		if program == launchctl && args[0] == "bootstrap" {
			write(t, p.m.log("agent"), "Connected before\n"+agent.ConnectedTo(usualName)+"\n"+startMark+"It crashed\n")
		}
		return said, err
	}
	p.host.system = p.m
	write(t, p.self, "broken setup")
	wantError(t, p.do(exitFailed, "programs"), "It crashed")
	if raw, _ := os.ReadFile(p.program("vps-setup")); string(raw) != "newer setup" {
		t.Error("vps-setup was replaced too early")
	}
}

// A supervisor that does not end is killed, and a virtual machine that it leaves too.
func TestMacKillsWhatDoesNotEnd(t *testing.T) {
	p, _ := newPretendMac(t)
	p.isSlow = true
	p.loaded[systemDomain+labelOf("web")] = true
	p.vms[7] = "vfkit --device virtio-blk,path=" + p.folder("web") + "/disk.raw --device virtio-rng"
	p.vms[8] = "vfkit --device virtio-blk,path=" + p.folder(usualName) + "/disk.raw --device virtio-rng"
	if names, err := p.m.awakeVPSs(t.Context()); err != nil || !slices.Equal(names, []string{usualName, "web"}) {
		t.Error(names, err)
	}
	if err := p.m.killVPS(t.Context(), "web"); err != nil {
		t.Fatal(err)
	}
	if len(p.loaded) > 0 || p.vms[7] != "" || p.vms[8] == "" {
		t.Errorf("%v, %v", p.loaded, p.vms)
	}
	p.m.kill = func(int) error { return nil }
	wantError(t, p.m.killVPS(t.Context(), usualName), "does not end")
	p.loaded[systemDomain+agentLabel] = true
	wantError(t, p.m.unload(t.Context(), systemDomain+agentLabel, func() {}), "does not end")
}

func TestMacPeople(t *testing.T) {
	const said = "name: root\npassword: *\nuid: 0\ngid: 0\ndir: /var/root\nshell: /bin/sh\ngecos: System Administrator\n\n" +
		"name: me\npassword: ********\nuid: 501\ngid: 20\ndir: /Users/my home\nshell: /bin/zsh\ngecos: Me\nuid: 0\ndir: /elsewhere\n\n" +
		"name: _x\nuid: 83\ngid: 83\n\nname: bad\nuid: -2x\ngid: 1\ndir: /\n\n" +
		"name: large\nuid: 4294967296\ngid: 20\ndir: /Users/large\n\nname: group\nuid: 502\ngid: 4294967296\ndir: /Users/group\n\nname: nobody\nuid: -2\ngid: -2\ndir: /var/empty\n"
	want := []person{{name: "root", home: "/var/root"}, {name: "me", home: "/Users/my home", uid: 501, gid: 20}}
	if got := parseMacPeople(said); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	p, _ := newPretendMac(t)
	if people, err := p.people(t.Context()); err != nil || len(people) != 1 || people[0].home != p.home {
		t.Errorf("%+v, %v", people, err)
	}
	other := person{name: "other", home: "/Users/other", uid: os.Getuid() + 1, gid: 20}
	if cmd, hasDesktop := p.m.as(t.Context(), other, "/x/vps-connect", "connect", "/x/a b"); hasDesktop || cmd.SysProcAttr.Credential == nil || int(cmd.SysProcAttr.Credential.Uid) != other.uid || !cmd.SysProcAttr.Setsid {
		t.Errorf("%v, %+v", cmd.Args, cmd.SysProcAttr)
	}
	p.loaded[fmt.Sprintf("gui/%d", other.uid)] = true
	cmd, hasDesktop := p.m.as(t.Context(), other, "/x/vps-connect", "connect", "/x/a b")
	uid := fmt.Sprint(other.uid)
	words := []string{launchctl, "asuser", uid, "/usr/bin/sudo", "-n", "-u", "#" + uid, "--", "/usr/bin/env", "-i", "HOME=/Users/other", "USER=other", "LOGNAME=other",
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "/x/vps-connect", "connect", "/x/a b"}
	if !hasDesktop || !slices.Equal(cmd.Args, words) || !cmd.SysProcAttr.Setsid {
		t.Errorf("%q", cmd.Args)
	}
	if os.Geteuid() == 0 {
		t.Setenv("SUDO_UID", "501")
		p.answers["dscacheutil -q user -a uid 501"] = said[strings.Index(said, "name: me"):strings.Index(said, "name: _x")]
		if owner, err := p.owner(t.Context()); err != nil || owner == nil || *owner != want[1] {
			t.Errorf("%+v, %v", owner, err)
		}
		p.answers["dscacheutil -q user -a uid 501"] = ""
		if _, err := p.owner(t.Context()); err == nil {
			t.Error("nobody has this number")
		}
	}
}

// VPS Connect of a person stops while setup uses the same key, and goes on after that.
func TestMacPausesConnect(t *testing.T) {
	p, _ := newPretendMac(t)
	me := person{name: "me", home: p.home, uid: 501}
	if err := p.pauseConnect(t.Context(), me, func(func()) { t.Error("it does not run") }); err != nil {
		t.Error(err)
	}
	const service = "gui/501/vps-control.connect"
	write(t, p.m.connectUnit(p.home), "x")
	p.loaded[service] = true
	var goOn func()
	if err := p.pauseConnect(t.Context(), me, func(f func()) { goOn = f }); err != nil || p.loaded[service] || goOn == nil {
		t.Fatal(err, p.loaded)
	}
	if goOn(); !p.loaded[service] {
		t.Error("it does not go on")
	}
}

// The files of the services have to fit to the places of this program, and to the words that our programs know.
func TestPlists(t *testing.T) {
	entries, err := plists.ReadDir("units")
	if err != nil || len(entries) != 4 {
		t.Fatal(entries, err)
	}
	at := macPlaces("/")
	for name, words := range map[string][]string{
		agentLabel: {at.program("vps-agent"), "run"}, machineLabel: {at.program("vps-agent"), "machine", "@NAME@"},
		updateLabel: {at.program("vps-setup"), "service", "now"}, recoverLabel: {at.program("vps-setup"), "service"},
	} {
		raw, err := plists.ReadFile("units/" + name + ".plist")
		if err != nil {
			t.Fatal(err)
		}
		values := plistValues(t, raw)
		label := name
		if name == machineLabel {
			label = labelOf("@NAME@")
		}
		if values["Label"] != label || values["ProgramArguments"] != strings.Join(words, "|") {
			t.Errorf("%s: %q", name, values)
		}
		if log := (mac{}).log("update"); words[0] == at.program("vps-setup") && (values["StandardErrorPath"] != log || values["StandardOutPath"] != log) {
			t.Errorf("%s: its words go to %q", name, values["StandardErrorPath"])
		}
		if isKept := values["KeepAlive"] == "true"; isKept != (words[0] == at.program("vps-agent")) {
			t.Errorf("%s: KeepAlive is %t", name, isKept)
		}
		if startsWithMac := values["RunAtLoad"] == "true"; startsWithMac == (name == updateLabel) { // that would look for a new version each time
			t.Errorf("%s: RunAtLoad is %t", name, startsWithMac)
		}
		if name == updateLabel && values["WatchPaths"] != at.trigger {
			t.Errorf("it watches %s", values["WatchPaths"])
		}
	}
}

// plistValues are the keys of the outermost dict, with the values below each in one text.
func plistValues(t *testing.T, raw []byte) map[string]string {
	t.Helper()
	values, key, depth := map[string]string{}, "", 0
	for in := xml.NewDecoder(strings.NewReader(string(raw))); ; {
		token, err := in.Token()
		if err == io.EOF {
			return values
		}
		if err != nil {
			t.Fatal(err)
		}
		switch e := token.(type) {
		case xml.StartElement:
			depth++
			var text string
			switch e.Name.Local {
			case "true", "false":
				text = e.Name.Local
			case "key", "string", "integer":
				if err := in.DecodeElement(&text, &e); err != nil {
					t.Fatal(err)
				}
				depth--
				if e.Name.Local == "key" && depth == 2 {
					key = text
					continue
				}
			default:
				continue
			}
			if values[key] != "" {
				text = values[key] + "|" + text
			}
			values[key] = text
		case xml.EndElement:
			depth--
		}
	}
}

// A key of another VPS is not deleted together with this one.
func TestMacDelete(t *testing.T) {
	p, shown := newPretendMac(t, exchange{"", macAnswers}, exchange{agree, "delete\n"}, exchange{"did not take back", "2\n"}, exchange{"remove the programs and settings", "\n"})
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(p.guest.config, "device.conf")
	c := tunnel.Client{Address: netip.MustParseAddr("10.0.0.2"), Endpoints: []string{"192.0.2.1:51820"}}
	write(t, other, c.String())
	if err := p.do(exitDone, "delete"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	if !exists(other) || exists(p.folder(usualName)) || exists(p.settingsOf(usualName)) || exists(p.m.offFile(usualName)) || len(p.loaded) > 0 || !exists(p.program(vfkitFile)) {
		t.Errorf("%v\n%s", p.loaded, p.tree())
	}
}
