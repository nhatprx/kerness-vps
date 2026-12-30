//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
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
	"vps-control/internal/hostkey"
	vm "vps-control/internal/machine"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// pretend is a computer in a folder, with systemd, apt and ufw. Everything on it belongs to the user of the test.
type pretend struct {
	*testing.T
	host
	root, home string

	did     []string
	calls   int
	cutAt   int  // the call at which the power goes, or 0. Nothing works after it
	dies    bool // the cut also ends setup itself, and is not only an error
	howCut  string
	isHalf  bool     // dpkg was cut off
	awake   []string // services that nobody started here
	needed  bool     // another program needs QEMU by now
	console string
	status  vm.Status
	servers map[string]running // the VPSs that run
}

var errCut = errors.New("the power is gone")

const fakeConnect = `#!/bin/sh
echo "$@" >>"$HOME/did"
c="$HOME/.config/VPS Control" u="$HOME/.config/systemd/user"
[ "$1" = disconnect ] || exit 1
rm -rf "$c" "$u/vps-connect.service"; rmdir "$u" "$HOME/.config/systemd" "$HOME/.config" 2>/dev/null
exit 10
`

func newPretend(t *testing.T, exchanges ...exchange) (p *pretend, shown func() string) {
	t.Helper()
	setup.RootCost = bcrypt.MinCost
	spareDrive(t, t.TempDir())
	root, err := os.MkdirTemp("", "") // the path of a socket cannot be long, and that of t.TempDir can
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if len(exchanges) == 0 { // a virtual machine, and nothing more
		exchanges = []exchange{{"", "1\n"}}
	}
	s, shown := talk(t, exchanges...)
	p = &pretend{T: t, root: root, home: "/home/me", console: "@@vps step Downloading Docker\n@@vps ready 10.213.76.2\n", status: vm.Status{State: vm.Running, CPU: 1, MemoryGB: 4}, servers: map[string]running{}}
	home := filepath.Join(root, p.home)
	for _, folder := range []string{"proc/sys/kernel", "run/systemd/system", "dev", "usr/bin", "usr/sbin", "usr/local/bin", "var/lib/dpkg/info", "etc/systemd/system/multi-user.target.wants", "var/lib", home[len(root):]} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(root, "dev/kvm"), "")
	write(t, filepath.Join(root, "etc/passwd"), fmt.Sprintf("me:x:%d:%d::%s:/bin/sh\nnobody:x:65534:65534::/nonexistent:/bin/false\n", os.Getuid(), os.Getgid(), home))
	write(t, filepath.Join(root, "etc/group"), "root:x:0:\n")
	write(t, filepath.Join(root, "usr/bin/apt-get"), "")
	write(t, filepath.Join(root, "usr/sbin/ufw"), "")
	write(t, filepath.Join(root, "etc/ufw"), "")
	t.Setenv("SUDO_UID", "")
	p.host = host{
		guest:  guest{config: filepath.Join(home, ".config", product), cache: filepath.Join(home, ".cache/vps-controller"), unit: filepath.Join(home, ".config/systemd/user/vps-connect.service"), self: filepath.Join(root, "download")},
		places: placesIn(root), screen: s, isRoot: true, isSmall: true,
		payload: fstest.MapFS{
			"payload/vps-control": {Data: []byte("control")}, "payload/vps-sites": {Data: []byte("sites")}, "payload/install.sh": {Data: []byte("sh")}, "payload/vps-control.service": {Data: []byte("unit")},
			"payload/vps-agent": {Data: []byte("agent")}, "payload/vps-connect": {Data: []byte(fakeConnect)}, "payload/agent-pool.tar": {Data: []byte("tar")},
		},
		supervisor: func(name string) vm.Client {
			return vm.Client{Socket: filepath.Join(root, socketFolder, name, "control.sock")}
		},
		download: func(_ context.Context, path string, _ func(done, total int64)) error {
			return errors.Join(p.cut(), os.WriteFile(path, image(), 0o600))
		},
	}
	p.host.system = linux{root: root, run: p.run}
	write(t, p.self, "setup")
	t.Cleanup(p.turnOff)
	for _, wait := range []struct {
		what *time.Duration
		test time.Duration
	}{{&connectWithin, time.Second}, {&beginsWithin, time.Second}, {&lookEvery, 5 * time.Millisecond}} {
		before := *wait.what
		*wait.what = wait.test
		t.Cleanup(func() { *wait.what = before })
	}
	return p, shown
}

func (p *pretend) cut() error {
	if p.calls++; p.cutAt > 0 && p.calls >= p.cutAt {
		return errCut
	}
	return nil
}

func (p *pretend) has(path string) bool { return exists(filepath.Join(p.root, path)) }
func (p *pretend) read(path string) string {
	raw, _ := os.ReadFile(filepath.Join(p.root, path))
	return string(raw)
}

func (p *pretend) change(path string, how func(string) string) {
	write(p.T, filepath.Join(p.root, path), how(p.read(path)))
}

// without deletes the lines that begin like this.
func without(start string) func(string) string {
	return func(text string) string {
		var left strings.Builder
		for line := range strings.Lines(text) {
			if !strings.HasPrefix(line, start) {
				left.WriteString(line)
			}
		}
		return left.String()
	}
}

func (p *pretend) run(_ context.Context, program string, args ...string) (string, error) {
	words := strings.Join(append([]string{program}, args...), " ")
	last := args[len(args)-1]
	isLook := program == "getent" || program == "dpkg-query" || strings.Contains(words, " show ") || strings.Contains(words, " list-units ") || strings.Contains(words, "status") || strings.HasPrefix(words, "journalctl") || last == "--version"
	if !isLook { // a look changes nothing, so a cut there is like one before the next change
		if err := p.cut(); err != nil {
			if isChange := strings.Contains(words, " install --no-install") || strings.Contains(words, " purge "); p.calls == p.cutAt && isChange && args[0] != "-s" {
				switch p.howCut {
				case goesOn:
					p.changePackages(words)
				case half:
					p.isHalf = true
					write(p.T, filepath.Join(p.root, qemuHere), "")
				}
			}
			if p.dies {
				panic(err)
			}
			return "", err
		}
		p.did = append(p.did, words)
	}
	if strings.HasPrefix(words, "systemctl stop") {
		p.awake = slices.DeleteFunc(p.awake, func(service string) bool { return service == last })
	}
	wants := "etc/systemd/system/multi-user.target.wants/"
	switch {
	case program == "getent":
		return p.read("etc/passwd"), nil
	case program == "useradd":
		p.change("etc/passwd", func(s string) string {
			return s + fmt.Sprintf("%s:x:%d:%d::/nonexistent:/usr/sbin/nologin\n", last, os.Getuid(), os.Getgid())
		})
		p.change("etc/group", func(s string) string { return s + last + ":x:900:\n" })
	case program == "userdel":
		p.change("etc/passwd", without(last+":"))
		p.change("etc/group", without(last+":"))
	case last == "--version":
		return "QEMU emulator version 10.2.1 (Debian)\n", nil
	case strings.HasPrefix(words, "apt-get -s install"):
		return "Inst libold [1.0] (1.1 Ubuntu)\nInst qemu-system-x86 (1:10.2 Ubuntu [amd64])\nInst seabios (1.17 Ubuntu [all])\nConf seabios (1.17)\n", nil
	case strings.HasPrefix(words, "apt-get -s purge"):
		if p.needed {
			return "Purg qemu-system-x86 [1]\nPurg libvirt-daemon [1]\nPurg seabios [1]\n", nil
		}
		return "Purg qemu-system-x86 [1]\nPurg seabios [1]\n", nil
	case strings.Contains(words, " install --no-install") || strings.Contains(words, " purge "):
		if p.isHalf {
			return "", errors.New("apt-get: exit status 100 E: dpkg was interrupted, you must manually run 'dpkg --configure -a' to correct the problem.")
		}
		p.changePackages(words)
	case words == "dpkg --configure -a":
		p.isHalf = false
		p.changePackages("install")
	case program == "groupdel":
		p.change("etc/group", without(last+":"))
	case program == "dpkg-query":
		if !p.has(qemuHere) {
			return "", errors.New("no packages found")
		}
		return "installed", nil
	case words == "ufw status":
		return "Status: active\n", nil
	case words == "ufw show added":
		return p.read("etc/ufw"), nil
	case strings.HasPrefix(words, "ufw allow"):
		p.change("etc/ufw", func(s string) string { return s + "ufw allow " + args[1] + " comment 'VPS Control'\n" })
	case strings.HasPrefix(words, "ufw delete"):
		p.change("etc/ufw", without("ufw allow "+last))
	case strings.HasPrefix(words, "systemctl show --property=InvocationID"):
		return "abc\n", nil
	case strings.HasPrefix(words, "systemctl show --property=LoadState"):
		if p.has("etc/systemd/system/vps-machine@.service") {
			return "loaded\n", nil
		}
		return "not-found\n", nil
	case strings.HasPrefix(words, "systemctl list-units"):
		awake := slices.Clone(p.awake)
		for name := range p.servers {
			awake = append(awake, machineService(name))
		}
		if p.has("var/run-agent") {
			awake = append(awake, agentService)
		}
		said := "vps-old.service loaded failed failed VPS\n"
		for _, service := range awake {
			if slices.ContainsFunc(args, func(pattern string) bool { fits, _ := filepath.Match(pattern, service); return fits }) {
				said += service + " not-found active running " + service + "\n"
			}
		}
		return said, nil
	case program == "journalctl":
		if p.has("var/run-agent") {
			said := "starts\n"
			for _, name := range placesIn(p.root).withAgent() {
				var its agent.Settings
				raw, _ := os.ReadFile(filepath.Join(placesIn(p.root).agentConfig(name), agentSettings))
				_ = json.Unmarshal(raw, &its)
				said += agent.ConnectedTo(its.VMName) + "\n"
			}
			return said, nil
		}
		return "It has no key", nil
	case strings.HasPrefix(words, "systemctl enable"):
		for _, unit := range args[1:] {
			if unit != "--now" {
				write(p.T, filepath.Join(p.root, wants, unit), "")
			}
		}
		if name, isMachine := machineOf(last); isMachine && args[1] == "--now" {
			return "", p.turnOn(name)
		}
	case strings.HasPrefix(words, "systemctl start"):
		if name, isMachine := machineOf(last); isMachine {
			return "", p.turnOn(name)
		}
	case strings.HasPrefix(words, "systemctl disable"):
		_ = os.Remove(filepath.Join(p.root, wants, last))
	case words == "systemctl restart "+agentService:
		if len(placesIn(p.root).withAgent()) > 0 && p.has("usr/local/libexec/vps-host/vps-agent") {
			write(p.T, filepath.Join(p.root, "var/run-agent"), "")
		}
	case strings.HasPrefix(words, "systemctl stop") && last == agentService:
		_ = os.Remove(filepath.Join(p.root, "var/run-agent"))
	case strings.HasPrefix(words, "systemctl stop"):
		if name, isMachine := machineOf(last); isMachine {
			p.turnOffOne(name)
		}
	}
	return "", nil
}

func machineOf(service string) (name string, isMachine bool) {
	name, isMachine = strings.CutPrefix(strings.TrimSuffix(service, ".service"), "vps-machine@")
	return name, isMachine
}

// How the power can go while the packages change.
const (
	goesOn = "only setup ends, and apt-get goes on"
	half   = "the files are there, and nothing is configured"
)

// changePackages is apt-get install or purge.
func (p *pretend) changePackages(words string) {
	script := filepath.Join(p.root, "var/lib/dpkg/info/seabios:all.postinst")
	if strings.Contains(words, "purge") {
		_ = errors.Join(os.Remove(filepath.Join(p.root, qemuHere)), os.Remove(script)) // the group stays
		return
	}
	write(p.T, filepath.Join(p.root, qemuHere), "")
	write(p.T, script, "getent group rdma >/dev/null || addgroup --system \\\n  rdma\n")
	p.change("etc/group", func(s string) string { return without("rdma:")(s) + "rdma:x:101:\n" })
}

const qemuHere = "usr/bin/qemu-system-x86_64"

// runs is about the main VPS.
func (p *pretend) runs() bool { _, is := p.servers[usualName]; return is }

// turnOn is the supervisor with a VPS that is ready at once.
func (p *pretend) turnOn(name string) error {
	if _, isOn := p.servers[name]; isOn {
		return nil
	}
	vps, err := turnOnIn(filepath.Join(p.root, socketFolder, name), func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			p.did = append(p.did, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(p.status)
	}, &p.console)
	if err == nil {
		p.servers[name] = vps
	}
	return err
}

func (p *pretend) turnOff() {
	for name := range p.servers {
		p.turnOffOne(name)
	}
}

func (p *pretend) turnOffOne(name string) {
	if vps, isOn := p.servers[name]; isOn {
		vps.turnOff()
		delete(p.servers, name)
		_ = os.RemoveAll(filepath.Join(p.root, socketFolder, name)) // systemd leaves the folder above
	}
}

// tree is everything on the computer, with modes and the content of small files.
func (p *pretend) tree() string {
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

func (p *pretend) do(want int, args ...string) error {
	p.Helper()
	code, err := appOn(p.host, p.host.screen).run(p.Context(), args)
	if code != want {
		p.Errorf("%q: %d, %v, want %d. It did:\n%s", args, code, err, want, strings.Join(p.did, "\n"))
	}
	return err
}

// answers are for the virtual machine, the name, the password twice, the drive for the spare key, and the last question.
const answers = "1\nserver\nlong password\nlong password\n2\n\n"

// isKnown is the VPS after its first connection. The key is there since the last steps of the installation.
func (p *pretend) isKnown() {
	p.Helper()
	store, _ := p.keys(mainVPS)
	key, err := store.Find(nil)
	if err != nil {
		p.Fatal(err)
	}
	tells(p.T, store, orders.Owner{PasswordHash: rightHash(), HostKey: key.Public, Challenge: "first"})
}

func TestLinuxInstallAndRemove(t *testing.T) {
	p, shown := newPretend(t, exchange{"", answers + strings.Repeat(ownPassword+"\n", 3)})
	before := p.tree()
	if err := p.do(exitDone, "uninstall", "--check"); err != nil || p.tree() != before {
		t.Fatal("a look changed something", err)
	}
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	t.Log(strings.Join(p.did, "\n"))

	s, err := vm.Load(p.settingsOf(usualName))
	if err != nil {
		t.Fatal(err)
	}
	if s.Port != tunnel.Port || s.Hypervisor != "/"+qemuHere || s.Folder != p.folder(usualName) || s.LimitCPU < 2 || s.LimitMemoryGB < 4 {
		t.Errorf("%+v", s)
	}
	info, err := os.Stat(filepath.Join(s.Folder, diskFile))
	if err != nil || info.Size() != 15*gigabyte || info.Mode().Perm() != 0o600 {
		t.Errorf("the disk: %v, %v", info, err)
	}
	if share := p.read("var/lib/vps-host/vps/share.json"); share != `{"cpu":1,"memoryGB":4}` {
		t.Error(share)
	}
	// The agent calls this computer itself, and other computers its address at home.
	forAgent, err1 := readKey(filepath.Join(p.settings, agentKey))
	forOwner, err2 := readKey(filepath.Join(p.root, p.home, keyCopy+".conf"))
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(forAgent.Endpoints, []string{"127.0.0.1:51820"}) || !slices.Equal(forOwner.Endpoints, []string{tunnel.OwnAddress(tunnel.Port)}) || forAgent.ServerKey != forOwner.ServerKey || forAgent.PrivateKey == forOwner.PrivateKey {
		t.Errorf("%v, %v", forAgent.Endpoints, forOwner.Endpoints)
	}
	for path, mode := range map[string]fs.FileMode{
		"etc/vps-host/agent.conf": 0o400, "etc/vps-host/vps.json": 0o640, "etc/vps-host/computer.json": 0o644, "etc/vps-host/agent.json": 0o644,
		"home/me/vps-key.conf": 0o600, "var/lib/vps-host-agent/now.json": 0o644, "usr/local/libexec/vps-host/vps-setup": 0o755, "usr/local/libexec/vps-host/vps-agent": 0o755,
		"var/lib/vps-host/vps": 0o700 | fs.ModeDir, "var/lib/vps-host-update/work": 0o700 | fs.ModeDir, "var/lib/vps-host-update": 0o755 | fs.ModeDir,
	} {
		if info, err := os.Stat(filepath.Join(p.root, path)); err != nil || info.Mode() != mode {
			t.Errorf("%s: %v, %v", path, info, err)
		}
	}
	for _, path := range []string{"var/lib/vps-host/keys-vps", "var/lib/vps-host/vps/seed.iso", "var/lib/vps-host/ubuntu.img"} {
		if p.has(path) {
			t.Errorf("%s is still there", path)
		}
	}
	if text := p.read("etc/vps-host/computer.json"); text != `{"packages":["qemu-system-x86","seabios"],"accounts":["group rdma"],"firewall":["ufw 51820/udp"],"folders":["`+p.root+`/usr/local/libexec"]}` {
		t.Error(text)
	}
	if text := p.read("etc/systemd/system/vps-machine@.service"); strings.Contains(text, "@KVM@") || !strings.Contains(text, "User=vps-host") {
		t.Error(text)
	}

	_ = p.do(exitFailed, "add") // there is one already
	_ = p.do(exitDone, "status")
	p.isKnown()
	_ = p.do(exitDone, "stop")
	p.status.State = vm.Stopped
	_ = p.do(exitDone, "start")
	p.status.State = vm.Running
	if !slices.Contains(p.did, "/stop") || p.did[len(p.did)-1] != "/start" {
		t.Error(p.did)
	}
	if to, err := os.Readlink(p.command); err != nil || to != p.program("vps-setup") || p.typed() != "vps" || !strings.Contains(shown(), "until you run: vps start") {
		t.Errorf("the command vps: %s, %v", to, err)
	}
	if !hasSpare(p.host, mainVPS) {
		t.Error("the first screen would advise to save a spare key")
	}
	if p.startsAtBoot() {
		t.Error("nobody has asked that it starts with the computer")
	}
	for _, on := range []bool{true, false} {
		p.did = nil
		_ = p.do(exitDone, "autostart", map[bool]string{true: "on", false: "off"}[on]) // the key is enough
		if p.startsAtBoot() != on || !p.runs() || len(p.did) != 1 {
			t.Errorf("autostart %v, it did %q", on, p.did)
		}
	}
	p.did = nil
	_ = p.do(exitDone, "restart")
	if strings.Join(p.did, "|") != "/stop|systemctl start "+machineService(usualName)+"|/start" {
		t.Error(p.did)
	}
	_ = p.do(exitSomethingThere, "uninstall", "--check")
	_ = p.do(exitGone, "uninstall", "--yes")
	if after := p.tree(); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
	_ = p.do(exitDone, "uninstall", "--check")
}

// Another port is known everywhere: to the program that has it, the agent, the firewall and all keys.
func TestLinuxPort(t *testing.T) {
	p, shown := newPretend(t, exchange{"", answers})
	if err := p.do(exitDone, "add", "--port", "51999"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	s, err := vm.Load(p.settingsOf(usualName))
	if err != nil || s.Port != 51999 {
		t.Error(s.Port, err)
	}
	if text := p.read("etc/vps-host/agent.json"); !strings.Contains(text, `"port":51999`) {
		t.Error(text)
	}
	if !slices.Contains(p.did, "ufw allow 51999/udp comment VPS Control") {
		t.Error(p.did)
	}
	for file, want := range map[string]string{filepath.Join(p.settings, agentKey): "127.0.0.1:51999", filepath.Join(p.root, p.home, keyCopy+".conf"): tunnel.OwnAddress(51999)} {
		if client, err := readKey(file); err != nil || !slices.Equal(client.Endpoints, []string{want}) {
			t.Errorf("%s: %v, %v", file, client.Endpoints, err)
		}
	}
}

// Whatever call is the last one before the power goes, the installation can go on, and can be removed.
func TestLinuxCutOff(t *testing.T) {
	for _, how := range []string{"nothing goes on", goesOn, half} {
		for _, isResumed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, resumed %t", how, isResumed), func(t *testing.T) { testCutOff(t, how, isResumed) })
		}
	}
}

func testCutOff(t *testing.T, how string, isResumed bool) {
	for at := 1; ; at++ {
		p, shown := newPretend(t, exchange{"", answers + answers})
		before := p.tree()
		p.cutAt, p.howCut = at, how
		_, err := appOn(p.host, p.host.screen).run(t.Context(), []string{"add"})
		if err == nil {
			t.Logf("%d calls", p.calls)
			if at != p.calls+1 || at < 10 {
				t.Errorf("cut at %d, and it says that it is done", at)
			}
			return
		}
		if !errors.Is(err, errCut) && !strings.Contains(err.Error(), errCut.Error()) {
			t.Fatalf("%d: %v", at, err)
		}
		p.turnOff()
		p.cutAt = 0
		key, err := (hostkey.Store{Folder: p.data, Agent: p.data}).Find(nil)
		if err != nil {
			t.Fatalf("%d: %v", at, err)
		}
		p.change("etc/group", func(s string) string { return s + others }) // somebody makes it before the next try
		if isResumed {
			if err := p.do(exitDone, "resume"); err != nil {
				t.Fatalf("%d: %v\n%s", at, err, shown())
			}
			if again, err := (hostkey.Store{Folder: p.data, Agent: p.data}).Find(nil); err != nil || again != key {
				t.Errorf("%d: another key, %v", at, err)
			}
			if p.unfinished() != "" {
				t.Errorf("%d: it is still not done", at)
			}
			if p.isHalf {
				t.Errorf("%d: the packages are not complete", at)
			}
			if text := p.read("etc/vps-host/computer.json"); !strings.Contains(text, `"accounts":["group rdma"],"firewall"`) {
				t.Errorf("%d: %s", at, text)
			}
		}
		_ = p.do(exitGone, "uninstall", "--yes")
		if !strings.Contains(p.read("etc/group"), others) {
			t.Errorf("%d: the account of somebody else is gone", at)
		}
		p.change("etc/group", without(others))
		if after := p.tree(); after != before {
			t.Fatalf("%d: before:\n%s\nafter:\n%s", at, before, after)
		}
	}
}

const others = "postgres:x:102:\n"

// A removal that was cut off anywhere can also go on.
func TestLinuxRemovalCutOff(t *testing.T) {
	for _, how := range []string{"nothing goes on", goesOn, half} {
		for at := 1; ; at++ {
			p, shown := newPretend(t, exchange{"", answers})
			before := p.tree()
			if err := p.do(exitDone, "add"); err != nil {
				t.Fatalf("%v\n%s", err, shown())
			}
			p.calls, p.cutAt, p.howCut, p.dies = 0, at, how, true
			isDone := func() (isDone bool) {
				defer func() {
					if why := recover(); why != nil && why != errCut {
						panic(why)
					}
				}()
				_ = p.do(exitGone, "uninstall", "--yes")
				return true
			}()
			if isDone {
				t.Logf("%s: %d calls", how, p.calls)
				if at < 10 {
					t.Error("it did not do much")
				}
				break
			}
			p.turnOff()
			p.cutAt = 0
			_ = p.do(exitGone, "uninstall", "--yes")
			if after := p.tree(); after != before {
				t.Fatalf("%s, %d: before:\n%s\nafter:\n%s", how, at, before, after)
			}
		}
	}
}

func (p *pretend) startsAtBoot() bool { return p.system.startsAtBoot(usualName) }

// Version 1.0.0 had no command, and its VPS started with the computer.
func TestLinuxUpdateFromTheFirstVersion(t *testing.T) {
	for _, command := range []string{"update", "programs"} {
		p, shown := newPretend(t, exchange{"", answers})
		if err := p.do(exitDone, "add"); err != nil {
			t.Fatal(err)
		}
		p.isKnown()
		_ = p.do(exitDone, "autostart", "on")
		if err := errors.Join(os.Remove(p.command), os.Remove(p.decidedFile())); err != nil {
			t.Fatal(err)
		}
		if err := p.do(exitDone, command); err != nil {
			t.Fatal(err)
		}
		if p.startsAtBoot() || !p.runs() || !p.hasCommand() || !strings.Contains(shown(), "vps autostart on") {
			t.Errorf("%s: at boot %v, runs %v, command %v\n%s", command, p.startsAtBoot(), p.runs(), p.hasCommand(), shown())
		}
		_ = p.do(exitDone, "autostart", "on")
		if _ = p.do(exitDone, command); !p.startsAtBoot() {
			t.Errorf("%s has changed what the owner decided", command)
		}
		// One that is off stays off.
		_ = p.do(exitDone, "autostart", "off")
		p.turnOff()
		p.status.State = vm.Stopped
		if _ = p.do(exitDone, command); p.runs() {
			t.Errorf("%s has turned the VPS on", command)
		}
	}
}

// The name can be taken already. That program stays, and the VPS works all the same.
func TestLinuxAnotherProgramWithThisName(t *testing.T) {
	p, shown := newPretend(t, exchange{"", answers})
	write(t, p.command, "of somebody else")
	before := p.tree()
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(strings.Fields(shown()), " "); !strings.Contains(text, "There is another program at "+p.command) || !strings.Contains(text, "run: "+npx+" start") {
		t.Error(shown())
	}
	_ = p.do(exitGone, "uninstall", "--yes")
	if after := p.tree(); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
	folder := t.TempDir()
	other := filepath.Join(folder, commandName)
	write(t, other, "x")
	if got := foreignCommand([]string{folder, filepath.Dir(p.command)}, p.command); got != "" {
		t.Errorf("%s is no program", got)
	}
	if err := os.Chmod(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := foreignCommand([]string{"", folder, filepath.Dir(p.command)}, p.command); got != other {
		t.Errorf("found %q", got)
	}
	if got := foreignCommand([]string{filepath.Dir(p.command), folder}, p.command); got != "" {
		t.Errorf("ours is found before %s", got)
	}
}

// Each trace can be there alone, for example when a removal was cut off.
func TestLinuxTraces(t *testing.T) {
	key := func(p *pretend) string {
		c := tunnel.Client{Address: netip.MustParseAddr("10.0.0.2"), Endpoints: []string{"192.0.2.1:51820"}}
		return c.String()
	}
	for name, plant := range map[string]func(*pretend){
		"command": func(p *pretend) {
			if err := os.Symlink(p.program("vps-setup"), p.command); err != nil {
				t.Fatal(err)
			}
		},
		"programs":  func(p *pretend) { write(t, p.program("vps-setup"), "x") },
		"settings":  func(p *pretend) { write(t, p.settingsOf(usualName), "{}") },
		"computer":  func(p *pretend) { write(t, p.computerFile(), `{"packages":[],"firewall":[]}`) },
		"disk":      func(p *pretend) { write(t, filepath.Join(p.folder(usualName), diskFile), "x") },
		"other VPS": func(p *pretend) { write(t, filepath.Join(p.folder("web"), diskFile), "x") },
		"keys":      func(p *pretend) { write(t, p.key(usualName, agentKey), "x") },
		"host key": func(p *pretend) {
			for _, name := range append(slices.Clone(hostKeyFiles), "host-key.new") {
				write(t, filepath.Join(p.data, name), "x")
			}
		},
		"order": func(p *pretend) { write(t, filepath.Join(filepath.Dir(p.trigger), "order.json"), "x") },
		"image": func(p *pretend) { write(t, filepath.Join(p.data, imageFile), "x") },
		"unit":  func(p *pretend) { write(t, filepath.Join(p.root, unitFolder, "vps-machine@.service"), "x") },
		"link": func(p *pretend) {
			write(t, filepath.Join(p.root, unitFolder, "multi-user.target.wants", agentService), "x")
		},
		"updates": func(p *pretend) { write(t, filepath.Join(p.workFolder(), "lock"), "") },
		"trigger": func(p *pretend) { write(t, p.trigger, "") },
		"user":    func(p *pretend) { _, _ = p.run(t.Context(), "useradd", machineAccount) },
		"group":   func(p *pretend) { p.change("etc/group", func(s string) string { return s + "vps-agent:x:9:\n" }) },
		"firewall": func(p *pretend) {
			write(t, p.computerFile(), `{"packages":[],"firewall":["ufw 51820/udp"]}`)
			_, _ = p.run(t.Context(), "ufw", "allow", "51820/udp")
		},
		"VPS that runs":    func(p *pretend) { p.awake = []string{"vps-machine@web.service"} },
		"agent that runs":  func(p *pretend) { p.awake = []string{agentService, "vps-awake.service"} },
		"connect":          func(p *pretend) { write(t, filepath.Join(p.guest.config, "device.conf"), key(p)) },
		"unit of a person": func(p *pretend) { write(t, p.guest.unit, "x") },
		"downloads":        func(p *pretend) { write(t, filepath.Join(p.cache, "1.0.0", "vps-setup"), "x") },
	} {
		p, shown := newPretend(t)
		before := p.tree()
		plant(p)
		_ = p.do(exitSomethingThere, "uninstall", "--check")
		if err := p.do(exitGone, "uninstall", "--yes"); err != nil {
			t.Errorf("%s: %v\n%s", name, err, shown())
		}
		_ = p.do(exitDone, "uninstall", "--check")
		after := p.tree()
		for _, folder := range []string{"/home/me/.cache", "/home/me/did", "/usr/local/libexec"} { // the test made these, and not setup
			after = without(folder + " ")(after)
			before = without(folder + " ")(before)
		}
		if after != before {
			t.Errorf("%s: before:\n%s\nafter:\n%s", name, before, after)
		}
	}
}

// Setup takes only away what it brought.
func TestLinuxStays(t *testing.T) {
	p, shown := newPretend(t)
	write(t, p.computerFile(), `{"packages":["qemu-system-x86","seabios"],"firewall":["ufw 51820/udp"],"folders":["`+p.root+`/usr/local/libexec"]}`)
	write(t, filepath.Join(p.root, qemuHere), "")
	write(t, filepath.Join(p.root, "etc/ufw"), "ufw allow 51820/udp\n") // without our comment, so it is of the owner
	write(t, filepath.Join(p.root, "usr/local/libexec/other"), "x")
	write(t, filepath.Join(p.data, "Notes of the owner"), "x")
	write(t, filepath.Join(p.root, p.home, "vps-key.conf"), "of another VPS")
	if err := os.MkdirAll(p.programs, 0o755); err != nil {
		t.Fatal(err)
	}
	p.needed = true
	_ = p.do(exitGone, "uninstall", "--yes")
	for _, path := range []string{qemuHere, "etc/ufw", "usr/local/libexec/other", "var/lib/vps-host/Notes of the owner", "home/me/vps-key.conf"} {
		if !p.has(path) {
			t.Errorf("%s is gone", path)
		}
	}
	for _, text := range []string{"vps-spare-key.txt", "libvirt-daemon", "did not make", "not a key of the VPS"} {
		if !strings.Contains(strings.Join(strings.Fields(shown()), " "), text) {
			t.Errorf("nobody hears about %q:\n%s", text, shown())
		}
	}

	// Somebody is in a group of a package by now.
	write(t, filepath.Join(p.root, "etc/group"), "rdma:x:101:me\ntss:x:102:tss\n")
	if got := (linux{root: p.root}).accounts(); slices.Contains(got, "group rdma") || !slices.Contains(got, "group tss") {
		t.Errorf("%q", got)
	}

	// A link in the place of a folder leads to something that is not ours.
	p, _ = newPretend(t)
	write(t, filepath.Join(p.root, "mine/disk.raw"), "x")
	if err := errors.Join(os.MkdirAll(filepath.Dir(p.programs), 0o755), os.Symlink(filepath.Join(p.root, "mine"), p.programs)); err != nil {
		t.Fatal(err)
	}
	wantError(t, p.do(exitFailed, "uninstall", "--yes"), "is not a folder")
	if !p.has("mine/disk.raw") {
		t.Error("the removal followed a link")
	}
}

// Only the keys of the VPS that goes are deleted: a person can also have some for other computers.
func TestLinuxDelete(t *testing.T) {
	p, shown := newPretend(t, exchange{"", answers}, exchange{agree, "delete\n"}, exchange{"did not take back", "2\n"}, exchange{"remove the programs and settings", "\n"})
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.root, "home/me/vps-key.conf.addresses"), "x")
	write(t, filepath.Join(p.data, "host-key"), "x")
	other := filepath.Join(p.guest.config, "device.conf")
	c, err := readKey(filepath.Join(p.settings, agentKey))
	if err != nil {
		t.Fatal(err)
	}
	c.ServerKey, c.PrivateKey = c.PrivateKey, c.ServerKey
	write(t, other, c.String())
	if err := p.do(exitDone, "delete"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	if len(hostKeyIn(p.data)) > 0 || p.has("home/me/vps-key.conf") || p.has("home/me/vps-key.conf.addresses") || !exists(other) || exists(p.folder(usualName)) || exists(p.settingsOf(usualName)) || p.has("var/run-agent") || p.read("etc/ufw") != "" {
		t.Error(p.tree())
	}
	if p.unfinished() != "" || !p.has(qemuHere) {
		t.Error("the programs were to stay")
	}
	wantError(t, p.do(exitFailed, "delete"), "no VPS on this computer")
	wantError(t, p.do(exitFailed, "update"), "no VPS on this computer")
	if list, err := p.list(t.Context()); len(list) != 0 || err != nil {
		t.Error(list, err)
	}
}

func TestLinuxChecks(t *testing.T) {
	for name, tc := range map[string]struct {
		how  func(*pretend)
		want string
	}{
		"WSL": {func(p *pretend) {
			write(t, filepath.Join(p.root, "proc/sys/kernel/osrelease"), "6.6.87.2-Microsoft-standard-WSL2\n")
		}, "terminal of Windows itself"},
		"no systemd": {func(p *pretend) { os.RemoveAll(filepath.Join(p.root, "run/systemd")) }, "systemd"},
		"no KVM":     {func(p *pretend) { os.Remove(filepath.Join(p.root, "dev/kvm")) }, "SVM"},
		"no room":    {func(p *pretend) { p.isSmall = false }, "at least"}, // a container has less than one of both
		"old QEMU": {func(p *pretend) {
			write(t, filepath.Join(p.root, qemuHere), "")
			p.host.system = linux{root: p.root, run: func(context.Context, string, ...string) (string, error) { return "QEMU emulator version 6.2.0", nil }}
		}, "7.2 or newer"},
	} {
		p, _ := newPretend(t)
		tc.how(p)
		if name == "no room" {
			f, _ := p.look(t.Context(), plan{Server: setup.Server{Port: tunnel.Port}, vps: usualName}, func(_ string, part func() (string, error)) error { _, err := part(); return err })
			if f.memoryGB >= leastMemory && f.freeGB >= leastDisk {
				continue
			}
		}
		before := p.tree()
		wantError(t, p.do(exitFailed, "add"), tc.want)
		if p.tree() != before {
			t.Errorf("%s: it changed something", name)
		}
	}
	taken, err := net.ListenUDP("udp", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	p, _ := newPretend(t)
	port := taken.LocalAddr().(*net.UDPAddr).Port
	wantError(t, p.do(exitFailed, "add", "--port", fmt.Sprint(port)), fmt.Sprintf("--port %d", port+1))
}

func TestLinuxInstallFails(t *testing.T) {
	// The VPS says why. Its keys stay, so it can go on.
	p, _ := newPretend(t, exchange{"", answers})
	p.console = "@@vps step Downloading\n@@vps log no network\n@@vps failed\n"
	wantError(t, p.do(exitFailed, "add"), "no network")
	if p.unfinished() == "" || !p.has("var/lib/vps-host/vps/seed.iso") {
		t.Error("it cannot go on")
	}
	wantError(t, p.do(exitFailed, "update"), "did not get to its end")
	p.console = "@@vps ready 10.213.76.2\n"
	if err := p.do(exitDone, "resume"); err != nil {
		t.Error(err)
	}
	wantError(t, p.do(exitFailed, "resume"), "no installation to go on with")

	// QEMU does not start, so the console stays silent.
	p, _ = newPretend(t, exchange{"", answers})
	p.status = vm.Status{State: vm.Starting, Error: "no KVM"}
	if err := p.turnOn(usualName); err != nil {
		t.Fatal(err)
	}
	listener := filepath.Join(p.root, socketFolder, usualName, "console.sock")
	_ = os.Remove(listener)
	silent, err := net.Listen("unix", listener)
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	wantError(t, p.do(exitFailed, "add"), "no KVM")
}

func TestLinuxUpdate(t *testing.T) {
	p, _ := newPretend(t, exchange{"", answers})
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatal(err)
	}
	orders := filepath.Join(p.root, "var/lib/vps-host-agent/orders")
	if err := os.RemoveAll(orders); err != nil { // as version 1.0.0 leaves it
		t.Fatal(err)
	}
	p.payload.(fstest.MapFS)["payload/vps-agent"].Data = []byte("newer agent")
	write(t, p.self, "newer setup")
	for i, command := range []string{"update", "programs"} {
		p.did = nil
		if err := p.do(exitDone, command); err != nil {
			t.Fatal(err)
		}
		if p.read("usr/local/libexec/vps-host/vps-agent") != "newer agent" || p.read("usr/local/libexec/vps-host/vps-setup") != "newer setup" {
			t.Error("the programs are old")
		}
		switch info, err := os.Stat(orders); {
		case err != nil || info.Mode().Perm() != 0o700:
			t.Errorf("the folder for orders: %v, %v", info, err)
		case i == 0:
			write(t, filepath.Join(orders, "vps.json"), "what the VPS said")
		case p.read("var/lib/vps-host-agent/orders/vps.json") != "what the VPS said":
			t.Error("an update lost what the VPS said")
		}
		if did := strings.Join(p.did, "\n"); !strings.Contains(did, "restart "+agentService) || strings.Contains(did, "vps-machine@") {
			t.Errorf("the VPS does not have to stop for this:\n%s", did)
		}
	}
	// An agent that does not reach the VPS is no update that worked, and vps-setup stays the old one.
	write(t, p.self, "broken setup")
	run := p.run
	p.host.system = linux{root: p.root, run: func(ctx context.Context, program string, args ...string) (string, error) {
		if program == "journalctl" {
			return "It crashed\n", nil
		}
		return run(ctx, program, args...)
	}}
	wantError(t, p.do(exitFailed, "programs"), "It crashed")
	if p.read("usr/local/libexec/vps-host/vps-setup") != "newer setup" {
		t.Error("vps-setup was replaced too early")
	}
	// The command update only touches the file that systemd watches.
	trigger, long := filepath.Join(p.root, "var/lib/vps-host-agent/update"), time.Now().Add(-time.Hour)
	if err := errors.Join(os.Chtimes(trigger, long, long), p.host.startUpdater(t.Context())); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(trigger); err != nil || time.Since(info.ModTime()) > time.Minute {
		t.Errorf("the updater does not start: %v", err)
	}
	// Nobody can reach a VPS that is off, and its programs can still be new.
	p.status.State = vm.Stopped
	if err := p.do(exitDone, "update"); err != nil {
		t.Error(err)
	}
	if err := p.do(exitDone, "service"); err != nil || strings.Contains(p.read("var/lib/vps-host-update/update.json"), "undone") {
		t.Error(err)
	}
}

// Setup is stopped, and apt-get still works. Only at its end everybody can see what it has brought.
func TestLinuxWaits(t *testing.T) {
	p, _ := newPretend(t)
	before := p.tree()
	write(t, p.computerFile(), `{"packages":["qemu-system-x86","seabios"],"accountsBefore":["group root"],"firewall":[]}`)
	apt := filepath.Join(p.root, "proc/12/cmdline")
	write(t, apt, strings.Join([]string{"/usr/bin/apt-get", "-y", "install", packagers[0].packages[runtime.GOARCH][0], ""}, "\x00"))
	time.AfterFunc(100*time.Millisecond, func() {
		p.changePackages("install")
		_ = os.RemoveAll(filepath.Dir(apt))
	})
	_ = p.do(exitGone, "uninstall", "--yes")
	if after := p.tree(); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}

// Somebody can put a program of his own in the place of the one that root runs for him.
func TestLinuxOtherPeople(t *testing.T) {
	me := person{name: "me", home: t.TempDir(), uid: os.Getuid(), gid: os.Getgid()}
	cmd, _ := linux{}.as(t.Context(), me, "sh", "-c", `read -r pid name state parent group session rest <"/proc/$$/stat"; echo "$pid $session"`)
	said, err := cmd.Output()
	if fields := strings.Fields(string(said)); err != nil || len(fields) != 2 || fields[0] != fields[1] {
		t.Errorf("it has the session of root, and so its terminal: %q, %v", said, err)
	}
}

func TestLinuxPackages(t *testing.T) {
	const dnf = `Package                      Arch    Version        Repository      Size
Installing:
 qemu-system-x86-core        x86_64  2:10.1.2-1     updates     30.2 MiB
Upgrading:
 glibc                       x86_64  2.42-5         updates      6.6 MiB
   replacing glibc           x86_64  2.42-4         fedora       6.6 MiB
Installing dependencies:
 seabios-bin                 noarch  1.17.0-7       fedora     512.0 KiB

Transaction Summary:
 Installing:         2 packages
`
	if got := dnfTable(dnf, "Installing"); !slices.Equal(got, []string{"qemu-system-x86-core", "seabios-bin"}) {
		t.Errorf("%q", got)
	}
	if got := dnfTable(strings.NewReplacer("Installing", "Removing").Replace(dnf), "Removing"); len(got) != 2 {
		t.Errorf("%q", got)
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "usr/bin/dnf"), "")
	for about, want := range map[string]string{"PLATFORM_ID=\"platform:f43\"\n": "qemu-system-x86-core", "PLATFORM_ID=\"platform:el10\"\n": "qemu-kvm-core"} {
		write(t, filepath.Join(root, "etc/os-release"), about)
		if p, ok := (linux{root: root}).packager(); !ok || p.packages["amd64"][0] != want {
			t.Errorf("%s: %q", about, p.packages)
		}
	}
	if got := names(aptGone, "Remv a [1]\nPurg b* [1]\nInst c (1)\n"); len(got) != 2 {
		t.Errorf("%q", got)
	}
}

// The files that a person can change are never followed out of the home folder.
func TestLinuxKeyCopy(t *testing.T) {
	home := t.TempDir()
	outside := filepath.Join(t.TempDir(), "passwd")
	me := person{home: home, uid: os.Getuid(), gid: os.Getgid()}
	write(t, outside, "x")
	if err := os.Symlink(outside, filepath.Join(home, "vps-key.conf")); err != nil {
		t.Fatal(err)
	}
	path, err := giveKey(me, []byte("key"), "vps-key.conf")
	if err != nil || filepath.Base(path) != "vps-key-2.conf" {
		t.Fatal(path, err)
	}
	if again, err := giveKey(me, []byte("key"), "vps-key.conf"); err != nil || again != path {
		t.Error("a second try makes a second file", again, err)
	}
	if raw, _ := os.ReadFile(outside); string(raw) != "x" {
		t.Error("it wrote through a link")
	}
}

func TestLinuxPeople(t *testing.T) {
	p, _ := newPretend(t)
	write(t, p.guest.unit, "x")
	p.guest.config, p.guest.unit = "/root/x", "/root/y" // what sudo would look at
	if os.Geteuid() == 0 {
		p.change("etc/passwd", func(string) string {
			return "you:x:1234:1234::" + filepath.Join(p.root, p.home) + ":/bin/sh\n"
		})
		p.host.system = linux{root: p.root, run: func(context.Context, string, ...string) (string, error) { return p.read("etc/passwd"), nil }}
		t.Setenv("SUDO_UID", "1234")
		if rows := p.host.status(); rows[len(rows)-1].Text != "installed" {
			t.Errorf("%+v", rows)
		}
		t.Setenv("SUDO_UID", "")
		p, _ = newPretend(t)
	}
	p.change("etc/passwd", func(s string) string { return s + "daemon:x:1:1::/:/usr/sbin/nologin\nbroken\n+::::::\n" })
	people, err := p.people(t.Context())
	if err != nil || len(people) != 2 || people[0].name != "me" { // the other has no folder at all
		t.Errorf("%+v, %v", people, err)
	}
}

// Without a VPS nothing needs the rights of root.
func TestLinuxGuest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "relative") // the launcher ignores that too
	t.Setenv("SUDO_UID", "")
	h := newMachine(screen(t, "")).(host)
	for _, path := range []string{h.config, h.cache, h.unit} {
		if !strings.HasPrefix(path, home) {
			t.Error(path)
		}
	}
	h.isRoot, h.places, h.system = false, placesIn(t.TempDir()), linux{root: t.TempDir(), run: runProgram}
	if h.isHere() || !h.needsRights() {
		t.Error("only add makes sense here, and it needs rights")
	}
	write(t, h.unit, "x")
	if !h.isHere() || h.needsRights() {
		t.Error("VPS Connect belongs to a person")
	}
	write(t, h.settingsOf(usualName), "{}")
	if !h.isHere() || !h.needsRights() {
		t.Error("a VPS belongs to root")
	}
}

func TestParsePeople(t *testing.T) {
	const passwd = "root:x:0:0:root:/root:/bin/bash\nme:x:1000:1001:Me,,,:/home/me/:/bin/bash\n" +
		"wraps:x:4294967296:1:it would become root:/home/wraps:/bin/sh\nminus:x:-1:1::/home/minus:/bin/sh\nshort:x:5:5\nnowhere:x:6:6:::/bin/sh\n"
	want := []person{{name: "root", home: "/root"}, {name: "me", home: "/home/me", uid: 1000, gid: 1001}}
	if got := parsePeople(passwd); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}

// waits runs a command in another window until its last question. enter answers that one.
func (p *pretend) waits(typed string, args ...string) (enter func() error) {
	p.Helper()
	reader, keyboard, err := os.Pipe()
	if err != nil {
		p.Fatal(err)
	}
	file := filepath.Join(p.TempDir(), "slow")
	out, err := os.Create(file)
	if err != nil {
		p.Fatal(err)
	}
	slow := p.host
	standard.Lock()
	in, stdout, stderr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = reader, out, out
	slow.screen = terminal.Open(product)
	os.Stdin, os.Stdout, os.Stderr = in, stdout, stderr
	standard.Unlock()
	ended := make(chan error, 1)
	go func() {
		_, err := appOn(slow, slow.screen).run(p.Context(), args)
		ended <- err
	}()
	fmt.Fprint(keyboard, strings.TrimSuffix(typed, "\n"))
	for end := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		if raw, _ := os.ReadFile(file); strings.Contains(string(raw), "Press Enter to install") {
			break
		}
		if time.Now().After(end) {
			p.Fatal("no last question")
		}
	}
	return func() error {
		fmt.Fprint(keyboard, "\n")
		return <-ended
	}
}

// Two windows can run the same command. The first one waits at its last question while the second one makes the VPS.
func TestLinuxTwoWindows(t *testing.T) {
	p, _ := newPretend(t, exchange{"", answers + answersForWeb})
	for _, tc := range []struct{ name, typed, want string }{{usualName, answers, "has a VPS already"}, {"web", answersForWeb, "a VPS called web already"}} {
		enter := p.waits(tc.typed, "add", tc.name)
		if err := p.do(exitDone, "add", tc.name); err != nil {
			t.Fatal(err)
		}
		used := filepath.Join(p.folder(tc.name), "used")
		write(t, used, "x")
		wantError(t, enter(), tc.want)
		if !exists(used) || p.unfinished() != "" {
			t.Errorf("the finished VPS %s was changed", tc.name)
		}
	}
}

// While one window installs, no other one goes on with the installation, makes another VPS or deletes one. After its end, all
// of that is possible.
func TestLinuxInstallsAlready(t *testing.T) {
	p, _ := newPretend(t)
	unlock, err := p.hold()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(p.lock); err != nil || info.Mode().Perm() != 0o600 { // others could lock what they can open
		t.Error(info, err)
	}
	if err := p.begin(plan{vps: usualName}); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{"add", "add web", "resume", "delete vps", "uninstall --yes"} {
		wantError(t, p.do(exitFailed, strings.Fields(args)...), "Another window")
	}
	if p.unfinished() == "" {
		t.Error("the installation is gone")
	}
	unlock()
	if exists(p.lock) {
		t.Error("the lock is still there")
	}
	write(t, p.lock, "") // of a program that was killed
	p.do(exitGone, "uninstall", "--yes")
	if p.unfinished() != "" || exists(p.lock) {
		t.Error("the installation or its lock is still there")
	}
}

// Without settings, nobody knows what a folder with a disk is. It can be all that is left of a VPS.
func TestLinuxKeepsADisk(t *testing.T) {
	p, _ := newPretend(t, exchange{"", answers})
	disk := filepath.Join(p.folder(usualName), diskFile)
	if err := os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, disk, "x")
	wantError(t, p.do(exitFailed, "add"), "Move away what you still need")
	if !exists(disk) || p.unfinished() != "" {
		t.Error("something was changed")
	}
}
