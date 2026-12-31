package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/hostkey"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
)

// pretendPC is a pretend computer with Ubuntu, a USB stick, and stand-ins for Incus and deploy/install.sh.
type pretendPC struct {
	*pretend
	usb       string // the folder of the stick
	lsblk     string
	source    string // the device of a folder that somebody types
	pools     string
	container string
	noZFS     bool
	instances map[string]map[string]any
	things    map[string]any // networks and so on, by their paths
	incus     *http.Server
	scriptErr error
}

const ubuntu = "ID=ubuntu\nVERSION_ID=\"24.04\"\nPRETTY_NAME=\"Ubuntu 24.04.3 LTS\"\n"

func drives(stick string) string {
	return `{"blockdevices":[{"path":"/dev/nvme0n1","type":"disk","fstype":null,"label":null,"size":"476.9G","model":"KIOXIA","tran":"nvme","rm":false,"mountpoints":[null],"children":[
		{"path":"/dev/nvme0n1p1","type":"part","fstype":"vfat","label":null,"size":"1G","model":null,"tran":"nvme","rm":false,"mountpoints":["/boot/efi"]},
		{"path":"/dev/nvme0n1p2","type":"part","fstype":"ext4","label":null,"size":"475G","model":null,"tran":"nvme","rm":false,"mountpoints":["/"]}]}` + stick + `]}`
}

const theStick = `,{"path":"/dev/sda","type":"disk","fstype":null,"label":null,"size":"28.9G","model":"Ultra Fit","tran":"usb","rm":true,"mountpoints":[null],"children":[
	{"path":"/dev/sda1","type":"part","fstype":"exfat","label":"KEYS","size":"28.9G","model":null,"tran":null,"rm":true,"mountpoints":[%s]}]}`

func newPC(t *testing.T, exchanges ...exchange) (p *pretendPC, shown func() string) {
	t.Helper()
	base, shown := newPretend(t, exchanges...)
	p = &pretendPC{pretend: base, instances: map[string]map[string]any{}, things: map[string]any{}, lsblk: drives(fmt.Sprintf(theStick, "null"))}
	p.host.system = linux{root: p.root, run: p.run}
	write(t, filepath.Join(p.root, "etc/os-release"), ubuntu)
	write(t, filepath.Join(p.root, "proc/sys/kernel/hostname"), "Home\n")
	write(t, filepath.Join(p.root, "dpkg"), "curl\n")
	p.usb = t.TempDir()
	for _, folder := range []string{"proc/net", "etc/sudoers.d", "etc/ssh/sshd_config.d", "etc/modprobe.d", "usr/local/lib", "home", "root/.config", "sys/module/zfs/parameters"} {
		if err := os.MkdirAll(filepath.Join(p.root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(p.root, "sys/module/zfs/parameters/zfs_arc_max"), "0")
	before := runScript
	runScript = p.script
	t.Cleanup(func() { runScript = before; p.endIncus() })
	return p, shown
}

// again is what the next start of the program finds.
func (p *pretendPC) again(want int, args ...string) error {
	p.Helper()
	m := machine(p.host)
	if p.isWhole() {
		m = p.asWhole()
	}
	code, err := appOn(m, p.host.screen).run(p.Context(), args)
	if code != want {
		p.Errorf("%q: %d, %v, want %d. It did:\n%s", args, code, err, want, strings.Join(p.did, "\n"))
	}
	return err
}

func (p *pretendPC) run(ctx context.Context, program string, args ...string) (string, error) {
	words := strings.Join(append([]string{program}, args...), " ")
	last := args[len(args)-1]
	switch program { // these only look
	case "lsblk":
		return p.lsblk, nil
	case "findmnt":
		return p.source + "\n", nil
	case "systemd-detect-virt":
		return p.container + "\n", nil
	case "modinfo":
		if p.noZFS {
			return "", errors.New("not found")
		}
		return "", nil
	case "zpool":
		return p.pools, nil
	case "dpkg-query":
		if !slices.Contains(strings.Fields(p.read("dpkg")), last) {
			return "", errors.New("no packages found")
		}
		return "installed", nil
	}
	if strings.HasPrefix(words, "apt-get -s ") {
		word, all := "Inst", args[2:]
		if args[1] == "purge" {
			word = "Purg"
		} else {
			all = append(slices.Clone(all), "dnsmasq-base")
		}
		said := ""
		for _, name := range all {
			if word == "Purg" || !slices.Contains(strings.Fields(p.read("dpkg")), name) {
				said += word + " " + name + " (1 Ubuntu [amd64])\n"
			}
		}
		return said, nil
	}
	if program == "dpkg" { // it has nothing left to repair
		return "", p.cut()
	}
	said, err := p.pretend.run(ctx, program, args...)
	if program == "apt-get" && (err == nil || p.calls == p.cutAt && p.howCut == goesOn) {
		p.packages(args)
	}
	if err != nil {
		return said, err
	}
	wants := filepath.Join(p.root, "etc/systemd/system/multi-user.target.wants")
	switch {
	case program == "useradd" && slices.Contains(args, "--create-home"):
		err = os.MkdirAll(args[slices.Index(args, "--home-dir")+1], 0o750)
	case program == "umount":
		entries, _ := os.ReadDir(last)
		for _, e := range entries {
			err = errors.Join(err, os.Rename(filepath.Join(last, e.Name()), filepath.Join(p.usb, e.Name())))
		}
	case program == "mount":
		raw, e := os.ReadFile(filepath.Join(p.usb, hostkey.SpareName))
		if e == nil {
			write(p.T, filepath.Join(last, hostkey.SpareName), string(raw))
		}
	case strings.HasPrefix(words, "systemctl disable --now vps-control"):
		for _, unit := range args[2:] {
			_ = os.Remove(filepath.Join(wants, unit))
		}
		p.power(false)
	case strings.HasPrefix(words, "systemctl enable --now vps-control"):
		p.power(true)
	case strings.HasPrefix(words, "systemctl stop vps-control"):
		p.power(false)
	}
	return said, err
}

func (p *pretendPC) packages(args []string) {
	have := strings.Fields(p.read("dpkg"))
	incus := filepath.Join(p.root, "var/lib/incus")
	if slices.Contains(args, "purge") {
		have = slices.DeleteFunc(have, func(name string) bool { return slices.Contains(args, name) })
		if slices.Contains(args, "incus") {
			p.endIncus()
		}
	} else {
		have = append(have, wholePackages...)
		have = append(have, "dnsmasq-base")
		p.change("etc/group", func(s string) string { return without("incus-admin:")(s) + "incus-admin:x:101:\n" })
		write(p.T, filepath.Join(p.root, "var/lib/dpkg/info/incus.postinst"), "addgroup --system incus-admin\n")
		p.beginIncus()
		write(p.T, filepath.Join(incus, "database"), "x")
	}
	slices.Sort(have)
	write(p.T, filepath.Join(p.root, "dpkg"), strings.Join(slices.Compact(have), "\n")+"\n")
}

// power is whether the dashboard runs.
func (p *pretendPC) power(isOn bool) {
	events, port := filepath.Join(p.root, "sys/fs/cgroup/system.slice", dashboardService, "cgroup.events"), filepath.Join(p.root, "proc/net/udp")
	p.awake = slices.DeleteFunc(p.awake, func(name string) bool { return name == dashboardService })
	if !isOn {
		_ = errors.Join(os.RemoveAll(filepath.Join(p.root, "sys/fs")), os.Remove(port))
		return
	}
	p.awake = append(p.awake, dashboardService)
	if err := os.MkdirAll(filepath.Dir(events), 0o755); err != nil {
		p.Fatal(err)
	}
	write(p.T, events, "populated 1\nfrozen 0\n")
	write(p.T, port, "  sl  local_address\n 123: 00000000:CA6C 00000000:0000 07\n")
}

// script is what deploy/install.sh does to this computer.
func (p *pretendPC) script(_ context.Context, each func(string), program string, args ...string) error {
	if err := p.cut(); err != nil {
		return err
	}
	each("Downloading cloudflared…")
	p.did = append(p.did, "install.sh "+args[1])
	if raw, err := os.ReadFile(args[0]); program != "sh" || string(raw) != "sh" || err != nil {
		p.Errorf("%s %q: %s, %v", program, args, raw, err)
	}
	if p.scriptErr != nil {
		return p.scriptErr
	}
	p.beginIncus()
	p.things["/1.0/storage-pools/projects"] = map[string]any{}
	for _, name := range append(slices.Clone(wholeServices), "vps-control-recover.service", "vps-control-update@.service") {
		write(p.T, filepath.Join(p.root, "etc/systemd/system", name), "unit")
	}
	for _, name := range wholeServices {
		write(p.T, filepath.Join(p.root, "etc/systemd/system/multi-user.target.wants", name), "")
	}
	for _, folder := range []string{"usr/local/lib/vps-control", "var/lib/vps-control-web/sites", "var/lib/vps-control-sites", "var/lib/vps-control-update", "root/.config/incus"} {
		if err := os.MkdirAll(filepath.Join(p.root, folder), 0o755); err != nil {
			p.Fatal(err)
		}
	}
	for _, file := range []string{"usr/local/bin/vps-control", "etc/sudoers.d/vps-control", sshRule[1:], cacheRule[1:], "etc/systemd/system/incus.service.d/vps-control.conf"} {
		write(p.T, filepath.Join(p.root, file), "x")
	}
	write(p.T, filepath.Join(p.root, cacheLimit), "1073741824\n")
	p.change("etc/passwd", func(s string) string {
		return without("vps-control-web:")(s) + "vps-control-web:x:990:990::/nonexistent:/usr/sbin/nologin\n"
	})
	p.change("etc/group", func(s string) string {
		return without("vps-control-web:")(without("vps-control-door:")(s)) + "vps-control-web:x:990:\nvps-control-door:x:991:\n"
	})
	p.power(true)
	return nil
}

func (p *pretendPC) endIncus() {
	if p.incus != nil {
		p.incus.Close()
		p.incus = nil
	}
}

func (p *pretendPC) beginIncus() {
	if p.incus != nil {
		return
	}
	folder := filepath.Join(p.root, "var/lib/incus")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		p.Fatal(err)
	}
	socket := filepath.Join(folder, "unix.socket")
	_ = os.Remove(socket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		p.Fatal(err)
	}
	p.incus = &http.Server{Handler: p}
	go p.incus.Serve(listener)
}

func (p *pretendPC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(kind string, metadata any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"type": kind, "operation": "/1.0/operations/1", "metadata": metadata})
	}
	name, isInstance := strings.CutPrefix(r.URL.Path, "/1.0/instances/")
	name, isState := strings.CutSuffix(name, "/state")
	_, isThing := p.things[r.URL.Path]
	switch {
	case strings.HasPrefix(r.URL.Path, "/1.0/operations/"):
		reply("sync", map[string]any{"status_code": 200})
	case r.URL.Path == "/1.0/instances":
		list := []any{}
		for _, i := range p.instances {
			list = append(list, i)
		}
		reply("sync", list)
	case r.URL.Path == "/1.0/networks":
		reply("sync", []any{})
	case isInstance && p.instances[name] == nil || !isInstance && !isThing:
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error_code": 404, "error": "Not Found"})
	case r.Method == http.MethodGet && isInstance:
		reply("sync", p.instances[name])
	case r.Method == http.MethodGet: // of all things, only the disk has users
		users := []string{}
		for name, i := range p.instances {
			if len(i["config"].(map[string]string)) > 0 {
				users = append(users, "/1.0/instances/"+name)
			}
		}
		reply("sync", map[string]any{"used_by": users})
	case isState:
		var sent struct{ Action string }
		_ = json.NewDecoder(r.Body).Decode(&sent)
		p.did = append(p.did, "incus "+sent.Action+" "+name)
		p.instances[name]["status"] = map[string]string{"start": "Running", "stop": "Stopped"}[sent.Action]
		reply("async", nil)
	default:
		p.did = append(p.did, "incus "+r.Method+" "+r.URL.Path)
		delete(p.instances, name)
		delete(p.things, r.URL.Path)
		reply("async", nil)
	}
}

func (p *pretendPC) hasProject(name, status string, isOurs bool) {
	config := map[string]string{}
	if isOurs {
		config["user.vps-control.image"] = "debian/13"
	}
	p.instances[name] = map[string]any{"name": name, "status": status, "config": config}
}

// wholeAnswers are for the second way, the password twice, the page with the key, the stick, and the last question.
const wholeAnswers = "2\nlong password\nlong password\n\n1\n\n"

func TestWholeInstallAndRemove(t *testing.T) {
	p, shown := newPC(t, exchange{"", wholeAnswers + strings.Repeat(ownPassword+"\n", 4)})
	before := p.tree()
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	t.Log(strings.Join(p.did, "\n"))
	store, _ := p.keys(mainVPS)
	key, err := store.Find(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !store.IsSpare(filepath.Join(p.usb, hostkey.SpareName)) {
		t.Error("no copy on the stick")
	}
	// The screen shows where the key is, and never what is in it.
	secret, _ := os.ReadFile(store.KeyFile())
	for _, line := range strings.Fields(string(secret)) {
		if len(line) > 20 && strings.Contains(shown(), line) {
			t.Error("the private key was on the screen")
		}
	}
	for _, want := range []string{store.KeyFile(), "SHA256:", "home runs", "After a restart", "VPS Connect"} {
		if !strings.Contains(shown(), want) {
			t.Errorf("no %q on the screen:\n%s", want, shown())
		}
	}
	if n, err := p.readWhole(); err != nil || !n.IsReady || n.Name != "home" || n.User != "vps" || slices.Contains(n.Packages, "curl") || !slices.Contains(n.Packages, "incus") {
		t.Errorf("%+v, %v", n, err)
	}
	if text := p.read("etc/vps-host/agent.json"); !strings.Contains(text, `"whole":true`) || strings.Contains(text, "port") {
		t.Error(text)
	}
	if text := p.read("var/lib/vps-control/config.json"); !strings.Contains(text, key.Public) {
		t.Errorf("the dashboard does not know the key: %s", text)
	}
	for path, mode := range map[string]fs.FileMode{
		"var/lib/vps-host/host-key": 0o600, "etc/vps-host/agent.conf": 0o400, "etc/vps-host/whole_pc.json": 0o644, "var/lib/vps-control": 0o700 | fs.ModeDir,
		"var/lib/vps-control/config.json": 0o600, "var/lib/vps-control/tunnel.json": 0o600, "etc/sudoers.d/vps-control-owner": 0o440,
	} {
		if info, err := os.Stat(filepath.Join(p.root, path)); err != nil || info.Mode() != mode {
			t.Errorf("%s: %v, %v", path, info, err)
		}
	}
	if p.has("var/lib/vps-host/keys-vps") || p.has("etc/systemd/system/vps-machine@.service") || slices.ContainsFunc(p.did, func(s string) bool { return strings.Contains(s, "vps-host-machine") || strings.Contains(s, "qemu") }) {
		t.Error("there is something of a virtual machine, or a key is left")
	}
	wantError(t, p.again(exitFailed, "add"), "is the VPS itself")

	// Stop and start know what ran.
	p.isKnown()
	p.hasProject("shop", "Running", true)
	p.hasProject("old", "Stopped", true)
	p.hasProject("his", "Running", false)
	_ = p.again(exitDone, "stop")
	if p.instances["shop"]["status"] != "Stopped" || p.instances["his"]["status"] != "Running" || p.has("etc/systemd/system/multi-user.target.wants/vps-control.service") {
		t.Errorf("after stop: %v", p.instances)
	}
	_ = p.again(exitDone, "start")
	if p.instances["shop"]["status"] != "Running" || p.instances["old"]["status"] != "Stopped" || !p.has("etc/systemd/system/multi-user.target.wants/vps-control.service") || exists(p.stoppedFile()) {
		t.Errorf("after start: %v", p.instances)
	}
	// The stick puts a lost key back, although nobody has opened it.
	if err := os.Remove(store.KeyFile()); err != nil {
		t.Fatal(err)
	}
	_ = p.again(exitDone, "restart")
	if found, err := store.Find(nil); err != nil || found.Public != key.Public {
		t.Errorf("the key is %+v, %v", found, err)
	}
	wantError(t, p.again(exitFailed, "autostart", "off"), "comes back after a restart")
	wantError(t, p.again(exitFailed, "delete", "home"), "cannot be deleted")
	wantError(t, p.again(exitFailed, "console"), "no other screen")
	if err := p.again(exitDone, "update"); err != nil {
		t.Error(err)
	}

	// The instance of the owner stays, and with it Incus.
	_ = p.again(exitSomethingThere, "uninstall", "--check")
	_ = p.again(exitGone, "uninstall", "--yes")
	if p.instances["shop"] != nil || p.instances["his"] == nil || !strings.Contains(p.read("dpkg"), "incus") {
		t.Errorf("after the removal: %v", p.instances)
	}
	if !strings.Contains(shown(), "because you use them yourself: his in Incus") {
		t.Error("nobody says why Incus stays")
	}
	// Without it, everything is as before.
	p.packages([]string{"purge", "incus"})
	p.change("dpkg", func(string) string { return "curl\n" })
	p.change("etc/group", without("incus-admin:"))
	for _, path := range []string{"var/lib/incus", "root/.config/incus", "var/lib/dpkg/info/incus.postinst"} {
		_ = os.RemoveAll(filepath.Join(p.root, path))
	}
	if after := p.tree(); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}

// Whatever call is the last one before the power goes, the installation goes on without a question, and all of it can go.
func TestWholeCutOff(t *testing.T) {
	for _, how := range []string{"nothing goes on", goesOn} {
		for _, isResumed := range []bool{false, true} {
			for at := 1; ; at++ {
				p, shown := newPC(t, exchange{"", wholeAnswers})
				before := p.tree()
				p.cutAt, p.howCut = at, how
				_, err := appOn(p.host, p.host.screen).run(t.Context(), []string{"add"})
				if err == nil {
					if t.Logf("%s: %d calls", how, p.calls); at < 10 {
						t.Errorf("only %d calls", at)
					}
					break
				}
				if at > 1 && !strings.Contains(err.Error(), errCut.Error()) { // the first one opens the stick
					t.Fatalf("%d: %v", at, err)
				}
				p.cutAt = 0
				if !p.isWhole() { // the stick could not be opened
					if after := p.tree(); after != before {
						t.Fatalf("%d: something changed before the installation:\n%s\nafter:\n%s", at, before, after)
					}
					continue
				}
				if p.unfinished() == "" {
					t.Errorf("%d: it says that it is done", at)
				}
				if isResumed {
					if err := p.again(exitDone, "resume"); err != nil {
						t.Fatalf("%d: %v\n%s", at, err, shown())
					}
					if p.unfinished() != "" || p.has("var/lib/vps-host/keys-vps") {
						t.Errorf("%d: it is still not done", at)
					}
				}
				_ = p.again(exitGone, "uninstall", "--yes")
				_ = os.Remove(filepath.Join(p.root, "var/lib/dpkg/info/incus.postinst"))
				if after := p.tree(); after != before {
					t.Fatalf("%d, %s, resumed %v: before:\n%s\nafter:\n%s\nit did:\n%s\n%s", at, how, isResumed, before, after, strings.Join(p.did, "\n"), shown())
				}
			}
		}
	}
}

// A removal that was cut off anywhere can also go on.
func TestWholeRemovalCutOff(t *testing.T) {
	for at := 1; ; at++ {
		p, shown := newPC(t, exchange{"", wholeAnswers})
		before := p.tree()
		if err := p.do(exitDone, "add"); err != nil {
			t.Fatalf("%v\n%s", err, shown())
		}
		p.hasProject("shop", "Running", true)
		p.calls, p.cutAt, p.dies = 0, at, true
		isDone := func() (isDone bool) {
			defer func() {
				if why := recover(); why != nil && why != errCut {
					panic(why)
				}
			}()
			_ = p.again(exitGone, "uninstall", "--yes")
			return true
		}()
		p.cutAt, p.dies = 0, false
		if !isDone {
			_ = p.again(exitGone, "uninstall", "--yes")
		}
		_ = os.Remove(filepath.Join(p.root, "var/lib/dpkg/info/incus.postinst"))
		if after := p.tree(); after != before {
			t.Fatalf("%d: before:\n%s\nafter:\n%s\nit did:\n%s\n%s", at, before, after, strings.Join(p.did, "\n"), shown())
		}
		if isDone {
			if t.Logf("%d calls", p.calls); at < 8 {
				t.Errorf("only %d calls", at)
			}
			return
		}
	}
}

// What does not fit is said before anything changes: at the first question, or by the look at the computer.
func TestWholeRefusals(t *testing.T) {
	type pc = *pretendPC
	for name, tc := range map[string]struct {
		how    func(pc)
		want   string
		isLook bool // the second way can be chosen
	}{
		"Debian": {how: func(p pc) {
			p.change("etc/os-release", func(string) string { return "ID=debian\nPRETTY_NAME=\"Debian 13\"\n" })
		}, want: "This one runs Debian 13"},
		"old": {how: func(p pc) {
			p.change("etc/os-release", func(s string) string { return strings.ReplaceAll(s, "24.04", "22.04") })
		}, want: "24.04 or newer"},
		"WSL": {how: func(p pc) {
			write(t, filepath.Join(p.root, "proc/sys/kernel/osrelease"), "6.6-Microsoft-standard-WSL2\n")
		}, want: "terminal of Windows itself"},
		"no systemd":    {how: func(p pc) { os.RemoveAll(filepath.Join(p.root, "run/systemd")) }, want: "systemd"},
		"container":     {how: func(p pc) { p.container = "docker" }, want: "inside of a container"},
		"in the VPS":    {how: func(p pc) { write(t, filepath.Join(p.root, "usr/local/bin/vps-control"), "x") }, want: "programs of a VPS already"},
		"no ZFS":        {how: func(p pc) { p.noZFS = true; os.RemoveAll(filepath.Join(p.root, "sys/module")) }, want: "has no ZFS", isLook: true},
		"pool":          {how: func(p pc) { p.pools = "tank\nprojects\n" }, want: "pool called projects", isLook: true},
		"Incus storage": {how: func(p pc) { p.beginIncus(); p.things["/1.0/storage-pools/projects"] = map[string]any{} }, want: "storage called projects", isLook: true},
		"no room":       {how: func(p pc) { p.isSmall = false }, want: "at least", isLook: true},
	} {
		t.Run(name, func(t *testing.T) {
			p, shown := newPC(t, exchange{"", "2\n"})
			tc.how(p)
			w := p.asWhole()
			if _, err1 := w.lookPower(); name == "no room" && err1 == nil {
				if _, err2 := w.lookRoom(); err2 == nil {
					t.Skip("this computer has enough")
				}
			}
			before := p.tree()
			_, err := appOn(p.host, p.host.screen).run(t.Context(), []string{"add"})
			said := shown()
			if tc.isLook && err != nil {
				said = err.Error()
			}
			if err == nil || !strings.Contains(said, tc.want) {
				t.Errorf("%v\n%s", err, said)
			}
			if after := p.tree(); after != before {
				t.Errorf("it changed something: %s\nafter: %s", before, after)
			}
		})
	}
}

// The account of the owner can have any name, also ours. What is there already stays and is used.
func TestWholeBesideOthers(t *testing.T) {
	p, shown := newPC(t, exchange{"", wholeAnswers})
	p.change("etc/passwd", func(s string) string { return s + "vps:x:1000:1000::/home/vps:/bin/bash\n" })
	p.change("etc/group", func(s string) string { return s + "vps:x:1000:\n" })
	write(t, filepath.Join(p.root, "dpkg"), strings.Join(wholePackages, "\n")+"\n")
	write(t, filepath.Join(p.root, "etc/ufw"), "ufw allow 51820/udp\n")
	p.beginIncus()
	p.hasProject("his", "Running", false)
	p.pools = "tank\n"
	write(t, filepath.Join(p.root, "etc/group"), p.read("etc/group")+"incus-admin:x:101:\n")
	if err := os.MkdirAll(filepath.Join(p.root, "root/.config/incus"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := p.tree()
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	if !slices.Contains(p.did, "install.sh vps-control-owner") || slices.ContainsFunc(p.did, func(s string) bool {
		return strings.HasPrefix(s, "apt-get") || strings.HasPrefix(s, "ufw allow")
	}) {
		t.Errorf("%q", p.did)
	}
	_ = p.again(exitGone, "uninstall", "--yes")
	if after := p.tree(); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
	if p.instances["his"]["status"] != "Running" {
		t.Error("the machine of the owner is off")
	}
}

func TestWholeStopIsRefused(t *testing.T) {
	p, _ := newPC(t, exchange{"", wholeAnswers + strings.Repeat(ownPassword+"\n", 4)})
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatal(err)
	}
	p.isKnown()
	p.awake = append(p.awake, "vps-control-update@1.2.0.service")
	wantError(t, p.again(exitFailed, "stop"), "An update of the VPS runs")
	wantError(t, p.again(exitFailed, "uninstall", "--yes"), "An update of the VPS runs")
	p.awake = p.awake[:len(p.awake)-1]
	if err := os.MkdirAll(filepath.Join(p.root, "proc/self"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.root, "proc/self/cgroup"), "0::/system.slice/vps-control.service\n")
	wantError(t, p.again(exitFailed, "stop"), "part of the dashboard")
	if !p.asWhole().isRunning() {
		t.Error("it is off")
	}
}

func TestWholeInstallFails(t *testing.T) {
	p, shown := newPC(t, exchange{"", wholeAnswers})
	p.scriptErr = errors.New("no network")
	wantError(t, p.do(exitFailed, "add"), "no network")
	wantError(t, p.again(exitFailed, "update"), "did not get to its end")
	p.scriptErr = nil
	if err := p.again(exitDone, "resume"); err != nil {
		t.Errorf("%v\n%s", err, shown())
	}
}

const (
	pageKey   = "This PC has an SSH key"
	pageStick = "Which USB stick"
	pageCopy  = "The copy is not saved"
)

// There is no way around the stick, and the drive of Ubuntu is none.
func TestWholeKeyOnAStick(t *testing.T) {
	p, _ := newPC(t)
	folder, other := t.TempDir(), t.TempDir()
	how := reply{title: pagePassword}
	p.source = "/dev/nvme0n1p2"
	replies := []reply{how, {title: pageKey}, {title: pageStick, do: anotherFolder}, {title: pageFolder, do: folder}, {title: pageFolder, do: "keys"}, {title: pageFolder, err: terminal.ErrBack},
		{title: pageStick, err: terminal.ErrStopped}}
	who, code, err, _ := p.playsWhole(replies...)
	if code != exitInterrupted || err != nil || len(who.wrong) != 2 || !strings.Contains(who.wrong[0], "/dev/nvme0n1p2 is on the drive of Ubuntu") || !strings.Contains(who.wrong[1], "whole path") {
		t.Errorf("%d, %v, %q", code, err, who.wrong)
	}
	if slices.ContainsFunc(who.choices, func(c terminal.Choice) bool { return strings.Contains(strings.ToLower(c.Name+c.Detail), "later") }) || len(who.choices) != 2 {
		t.Errorf("%+v", who.choices)
	}
	// Nothing is left, also not on a stick, when it stops at the last question.
	before := p.tree()
	_, code, err, _ = p.playsWhole(how, reply{title: pageKey}, reply{title: pageStick}, reply{title: pageReady, err: terminal.ErrStopped})
	if entries, _ := os.ReadDir(p.usb); code != exitInterrupted || err != nil || len(entries) > 0 || p.tree() != before {
		t.Errorf("%d, %v, on the stick: %v", code, err, entries)
	}
	// Without a stick it waits. One that broke is not taken.
	p.lsblk = drives("")
	_, _, _, _ = p.playsWhole(how, reply{title: pageKey}, reply{title: pageStick, do: stick}, reply{title: pageCopy}, reply{title: pageStick, err: terminal.ErrStopped})
	// Another disk is fine.
	p.lsblk = drives(`,{"path":"/dev/sdb","type":"disk","fstype":"ext4","size":"1T","tran":"sata","rm":false,"mountpoints":["/data"]}`)
	p.source = "/dev/sdb"
	who, _, _, _ = p.playsWhole(how, reply{title: pageKey}, reply{title: pageStick, do: anotherFolder}, reply{title: pageFolder, do: other}, reply{title: pageReady, err: terminal.ErrStopped})
	if !slices.ContainsFunc(who.rows, func(r terminal.Row) bool { return r.Text == filepath.Join(other, hostkey.SpareName) }) {
		t.Errorf("%+v, %q", who.rows, who.wrong)
	}
	// Esc goes back through all pages, to the first question.
	p.lsblk = drives(fmt.Sprintf(theStick, "null"))
	back := terminal.ErrBack
	_, code, _, _ = p.playsWhole(how, reply{title: pageKey}, reply{title: pageStick, err: back}, reply{title: pageKey, err: back}, reply{title: pagePassword, err: back}, reply{title: pageHow, err: back})
	if code != exitUnchanged || p.tree() != before {
		t.Errorf("%d, or something is left", code)
	}
}

func (p *pretendPC) playsWhole(replies ...reply) (*player, int, error, string) {
	p.Helper()
	who := &player{t: p.T, replies: append([]reply{{title: pageHow, do: wholePC}}, replies...)}
	before := windowOf
	defer func() { windowOf = before }()
	windowOf = func(s *terminal.Screen) window { who.Screen = s; return who }
	s, shown := talk(p.T)
	p.host.screen = s
	code, err := appOn(p.host, s).run(p.Context(), []string{"add"})
	if len(who.replies) > 0 {
		p.Errorf("nobody asked for %+v", who.replies)
	}
	return who, code, err, shown()
}

func TestStickParts(t *testing.T) {
	l := linux{run: func(context.Context, string, ...string) (string, error) {
		return drives(fmt.Sprintf(theStick, `"/media/me/KEYS"`) + `,{"path":"/dev/sdb","type":"disk","tran":"usb","rm":true,"mountpoints":[null],"children":[
			{"path":"/dev/sdb1","type":"part","fstype":"vfat","mountpoints":["/boot/efi"]},{"path":"/dev/sdb2","type":"part","fstype":"ext4","mountpoints":[null]}]}`), nil
	}}
	all, err := l.disks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// The second one is a stick from which Ubuntu itself runs.
	if parts := stickParts(all); len(parts) != 1 || parts[0].Path != "/dev/sda1" || !strings.Contains(parts[0].choice().Name, "KEYS") {
		t.Errorf("%+v", parts)
	}
}

func TestPackagesForWhole(t *testing.T) {
	p, _ := newPC(t)
	of, ok := p.asWhole().pc.packager()
	if !ok || slices.Contains(of.install, "--no-install-recommends") || !slices.Contains(of.packages[runtime.GOARCH], "incus") || slices.Contains(of.packages[runtime.GOARCH], "docker.io") {
		t.Errorf("%+v", of)
	}
	if of, _ := p.host.system.(linux).packager(); !slices.Contains(of.install, "--no-install-recommends") {
		t.Error("the way with a virtual machine changed too")
	}
}

// A computer is the VPS itself, or it has VPSs in virtual machines, and never both.
func TestWholeOrMachines(t *testing.T) {
	t.Run("a virtual machine is here", func(t *testing.T) {
		p, _ := newPC(t)
		for name, file := range map[string]string{"vps": p.settingsOf("vps"), "shop": p.settingsOf("shop"), "old": filepath.Join(p.folder("old"), diskFile)} {
			write(t, file, "{}")
			if m, why := p.host.mayBeWhole(t.Context()); m != nil || !strings.Contains(why, "in a virtual machine: "+name+".") {
				t.Errorf("%s: %v, %q", name, m, why)
			}
			if free, err := p.asWhole().begin(t.Context(), setup.Server{Name: "home"}, wholeFacts{name: "home"}); err == nil { // the window with the questions was open before
				free()
				t.Error("it would begin next to " + name)
			}
			if p.isWhole() || exists(p.computerFile()) {
				t.Error("it has written something down")
			}
			if err := os.RemoveAll(file); err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(p.folder(name))
		}
		if _, why := p.host.mayBeWhole(t.Context()); why != "" {
			t.Error(why)
		}
	})
	t.Run("it is the VPS itself", func(t *testing.T) {
		p, shown := newPC(t, exchange{"", wholeAnswers})
		if err := p.do(exitDone, "add"); err != nil {
			t.Fatalf("%v\n%s", err, shown())
		}
		before := p.tree()
		wantError(t, p.again(exitFailed, "add", "shop"), "no other VPS can be on it")
		wantError(t, p.host.mayMake(plan{vps: "shop"}), "no other VPS can be on it") // a window that was open before
		a := appOn(p.asWhole(), p.host.screen)
		g := a.look(t.Context())
		if len(g.list) != 1 {
			t.Fatal(g.list)
		}
		for _, r := range a.rows(g.list[0], g, "", true) {
			if r.name == "Make another VPS" || r.name == "Start with the computer" {
				t.Error("the first screen offers: " + r.name)
			}
		}
		if after := p.tree(); after != before {
			t.Error("something has changed")
		}
	})
}
