//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"vps-control/internal/agent"
	orders "vps-control/internal/host"
	"vps-control/internal/hostkey"
	vm "vps-control/internal/machine"
	"vps-control/internal/release"
	"vps-control/internal/tunnel"
)

// newPretendWithVPS has the main VPS, and somebody who has opened its dashboard.
func newPretendWithVPS(t *testing.T, exchanges ...exchange) (p *pretend, shown func() string) {
	t.Helper()
	p, shown = newPretend(t, append([]exchange{{"", answers}}, exchanges...)...)
	if err := p.do(exitDone, "add"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	p.did = nil
	return p, shown
}

// but is the tree without computer.json, which also remembers rules of the firewall that are gone.
func (p *pretend) but(paths ...string) string {
	tree := without("/etc/vps-host/computer.json ")(p.tree())
	for _, path := range paths {
		tree = without(path)(tree)
	}
	return tree
}

func (p *pretend) store(name string) hostkey.Store {
	store, _ := p.keys(p.former(name))
	return store
}

func (p *pretend) settingsFor(name string) vm.Settings {
	p.Helper()
	s, err := vm.Load(p.settingsOf(name))
	if err != nil {
		p.Fatal(err)
	}
	return s
}

func TestLinuxSecondVPS(t *testing.T) {
	p, shown := newPretendWithVPS(t)
	p.host.screen, shown = talk(t, exchange{"", answersForWeb}, exchange{agree, "delete\n"}, exchange{"did not take back", "2\n"})
	clean := p.but()
	if err := p.do(exitDone, "add", "web"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	s := p.settingsFor("web")
	if s.Name != "web" || s.Port != tunnel.Port+1 || s.Folder != p.folder("web") || s.LimitCPU != anotherCPU || s.LimitMemoryGB != anotherMemory {
		t.Errorf("%+v", s)
	}
	if did := strings.Join(p.did, "\n"); !strings.Contains(did, "restart "+agentService) || strings.Contains(did, machineService(usualName)) || !strings.Contains(did, "ufw allow 51821/udp") {
		t.Errorf("it touched what is not its:\n%s", did)
	}
	// It has a part of the agent, an SSH key and a spare one of its own.
	if main, web := p.read("etc/vps-host/agent.json"), p.read("etc/vps-host/others/web/agent.json"); !strings.Contains(main, `"vps"`) || strings.Contains(main, "web") || !strings.Contains(web, `"web"`) || p.has("var/lib/vps-host/keys-web") {
		t.Error(main, web)
	}
	place := findPlaces()[0].folder
	mainSSH, err1 := p.store(usualName).Find(nil)
	webSSH, err2 := p.store("web").Find(nil)
	if err := errors.Join(err1, err2); err != nil || mainSSH.Public == webSSH.Public || !p.store(usualName).IsSpare(filepath.Join(place, hostkey.SpareName)) || !p.store("web").IsSpare(filepath.Join(place, "vps-spare-key-web.txt")) {
		t.Errorf("the SSH keys: %v", err)
	}
	key, err := readKey(filepath.Join(p.root, p.home, "vps-key-web.conf"))
	main, err2 := readKey(filepath.Join(p.root, p.home, "vps-key.conf"))
	if err := errors.Join(err, err2); err != nil || key.Endpoints[0] != tunnel.OwnAddress(51821) || key.ServerKey == main.ServerKey {
		t.Errorf("%v, %v", key.Endpoints, err)
	}
	for name, want := range map[string]tunnel.Client{usualName: main, "web": key} {
		if got, isThere := p.recordedKey(name); !isThere || got.ServerKey != want.ServerKey {
			t.Errorf("the record of %s: %v", name, isThere)
		}
	}
	// It is off, so its port looks free.
	p.turnOffOne("web")
	wantError(t, p.do(exitFailed, "add", "shop", "--port", "51821"), "Another VPS on this computer has UDP port 51821")
	if port := p.freePort(plan{vps: "shop"}); port != 51822 {
		t.Errorf("the next one would get port %d", port)
	}
	wantError(t, p.do(exitFailed, "add", "web"), "There is a VPS called web already")

	if err := p.do(exitDone, "delete", "web"); err != nil {
		t.Fatalf("%v\n%s", err, shown())
	}
	if other := differences(clean, p.but()); other != "" {
		t.Errorf("%s", other)
	}
}

// Version 1.0.2 knew one VPS. An update finds its key and all that the VPS has said where that version left them, and web
// can be turned off and on without a word to the main one.
func TestLinuxPowerOfTheSecondVPS(t *testing.T) {
	p, _ := newPretendWithVPS(t, exchange{"", answersForWeb + strings.Repeat(ownPassword+"\n", 2)})
	if got, want := p.store(usualName), (hostkey.Store{Folder: p.data, Agent: filepath.Join(p.root, "var/lib/vps-host-agent/orders"), Spare: "vps-spare-key.txt"}); got != want || p.agentConfig(usualName) != p.settings {
		t.Errorf("the main VPS has moved: %+v", got)
	}
	if err := p.do(exitDone, "add", "web"); err != nil {
		t.Fatal(err)
	}
	store := p.store("web")
	key, err := store.Find(nil)
	if err != nil {
		t.Fatal(err)
	}
	tells(t, store, orders.Owner{PasswordHash: rightHash(), HostKey: key.Public, Challenge: "first"})
	p.did = nil
	_ = p.do(exitDone, "stop", "web")
	p.status.State = vm.Stopped
	_ = p.do(exitDone, "start", "web")
	if did := strings.Join(p.did, "\n"); strings.Contains(did, machineService(usualName)) || !strings.Contains(did, machineService("web")) || p.servers[usualName].control == nil {
		t.Errorf("it did:\n%s", did)
	}
	if owner, err := p.store(usualName).Owner(); err == nil && owner.HostKey != "" {
		t.Errorf("the main VPS heard of it: %+v", owner)
	}
}

// uninstall takes all of them.
func TestLinuxUninstallSeveral(t *testing.T) {
	p, _ := newPretend(t, exchange{"", answers + answersForWeb + answersForWeb})
	before := p.tree()
	for _, args := range [][]string{{"add"}, {"add", "web"}, {"add", "shop", "--port", "51999"}} {
		if err := p.do(exitDone, args...); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := p.list(t.Context()); len(list) != 3 || err != nil {
		t.Errorf("%+v, %v", list, err)
	}
	_ = p.do(exitGone, "uninstall", "--yes")
	if other := differences(before, p.tree()); other != "" {
		t.Errorf("%s", other)
	}
}

// The main one goes first, and the other one works on.
func TestLinuxDeleteTheMainOneOfSeveral(t *testing.T) {
	p, _ := newPretend(t, exchange{"", answers + answersForWeb})
	before := p.tree()
	for _, args := range [][]string{{"add"}, {"add", "web"}} {
		if err := p.do(exitDone, args...); err != nil {
			t.Fatal(err)
		}
	}
	del := func(name string, want int, more ...exchange) string {
		s, shown := talk(t, append([]exchange{{agree, "delete\n"}, {"did not take back", "2\n"}}, more...)...)
		p.host.screen = s
		if err := p.do(want, "delete", name); err != nil {
			t.Errorf("%v\n%s", err, shown())
		}
		return shown()
	}
	if shown := del(usualName, exitDone); strings.Contains(shown, "last VPS") {
		t.Error(shown)
	}
	if !p.has("var/run-agent") || p.has("etc/vps-host/agent.conf") || !p.has("etc/vps-host/others/web/agent.conf") || p.has("home/me/vps-key.conf") || p.servers["web"].control == nil || !p.has("home/me/vps-key-web.conf") {
		t.Error(p.tree())
	}
	if rules := p.read("etc/ufw"); rules != "ufw allow 51821/udp comment 'VPS Control'\n" {
		t.Error(rules)
	}
	// The programs can still be new for the one that stays.
	p.payload.(fstest.MapFS)["payload/vps-agent"].Data = []byte("newer agent")
	if err := p.do(exitDone, "update"); err != nil || p.read("usr/local/libexec/vps-host/vps-agent") != "newer agent" || !p.has("var/run-agent") {
		t.Error(err)
	}
	wantError(t, p.do(exitFailed, "add", "shop"), "Make it with add alone")
	del("web", exitGone, exchange{"last VPS", "2\n"}, exchange{"Remove QEMU too", "1\n"})
	_ = p.do(exitGone, "uninstall", "--yes")
	if other := differences(before, p.tree()); other != "" {
		t.Errorf("%s", other)
	}
}

// Whatever call is the last one before the power goes, a second VPS can go on or go, and the main one does not notice.
func TestLinuxSecondVPSCutOff(t *testing.T) {
	for _, then := range []string{"resume", "delete", "uninstall"} {
		t.Run(then, func(t *testing.T) {
			for at := 1; ; at++ {
				p, _ := newPretend(t, exchange{"", answers + answersForWeb})
				before := p.tree()
				if err := p.do(exitDone, "add"); err != nil {
					t.Fatal(err)
				}
				if err := p.do(exitDone, "update"); err != nil { // it leaves a file for its own
					t.Fatal(err)
				}
				withMain := p.but()
				p.calls, p.cutAt = 0, at
				code, err := appOn(p.host, p.host.screen).run(t.Context(), []string{"add", "web"})
				if err == nil {
					if at < 3 || code != exitDone {
						t.Errorf("cut at %d: %d", at, code)
					}
					return
				}
				p.turnOffOne("web")
				p.cutAt = 0
				if p.unfinished() != "web" {
					t.Fatalf("%d: %q is not finished, %v", at, p.unfinished(), err)
				}
				p.did = nil
				if err := p.do(exitDone, "update"); err != nil { // the programs are for the main one, which is complete
					t.Errorf("%d: %v", at, err)
				}
				s, shown := talk(t, exchange{"", map[string]string{"resume": ""}[then]}, exchange{agree, "delete\n"}, exchange{"did not take back", "2\n"})
				p.host.screen = s
				switch then {
				case "resume":
					if err := p.do(exitDone, "resume"); err != nil || p.unfinished() != "" || p.settingsFor("web").Port != 51821 {
						t.Fatalf("%d: %v\n%s", at, err, shown())
					}
				case "delete":
					if err := p.do(exitDone, "delete", "web"); err != nil || p.unfinished() != "" {
						t.Fatalf("%d: %v\n%s", at, err, shown())
					}
					if other := differences(withMain, p.but()); other != "" {
						t.Fatalf("%d: %s", at, other)
					}
				}
				_ = p.do(exitGone, "uninstall", "--yes")
				if other := differences(before, p.tree()); other != "" {
					t.Fatalf("%d: %s", at, other)
				}
			}
		})
	}
}

// Both run while the programs change, and nobody restarts them for that.
func TestLinuxUpdateWithSeveral(t *testing.T) {
	p, _ := newPretend(t, exchange{"", answers + answersForWeb})
	for _, args := range [][]string{{"add"}, {"add", "web"}} {
		if err := p.do(exitDone, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(p.record(usualName)); err != nil { // an installation from before did not have it
		t.Fatal(err)
	}
	p.payload.(fstest.MapFS)["payload/vps-agent"].Data = []byte("newer agent")
	for _, command := range []string{"update", "programs"} {
		p.did = nil
		if err := p.do(exitDone, command); err != nil {
			t.Fatal(err)
		}
		if did := strings.Join(p.did, "\n"); strings.Contains(did, "vps-machine@") || !strings.Contains(did, "restart "+agentService) {
			t.Error(did)
		}
	}
	if _, isThere := p.recordedKey(usualName); !isThere || len(p.servers) != 2 || p.read("usr/local/libexec/vps-host/vps-agent") != "newer agent" {
		t.Error("no record of the main VPS, or something ended")
	}
}

// VPS Connect of a person has a key for each VPS. That of the main one stays the same whatever happens to the other.
func TestLinuxKeysOfSeveral(t *testing.T) {
	p, _ := newPretend(t, exchange{"", answers + answersForWeb})
	for _, args := range [][]string{{"add"}, {"add", "web"}} {
		if err := p.do(exitDone, args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := p.keyOf(t.Context(), "web"); err == nil || !strings.Contains(err.Error(), "You have no key for web") {
		t.Error(err)
	}
	if _, _, err := p.keyOf(t.Context(), "shop"); err == nil || !strings.Contains(err.Error(), "There is no VPS called shop") {
		t.Error(err)
	}
	mainKey, webKey := p.read("home/me/vps-key.conf"), p.read("home/me/vps-key-web.conf")
	device, web, current := filepath.Join(p.config, deviceKey), filepath.Join(p.config, "web.conf"), filepath.Join(p.config, currentKey)
	write(t, device, mainKey)
	write(t, web, webKey)
	write(t, web+".addresses", "x")
	c, err := readKey(web) // of a VPS on another computer, and perhaps the only copy
	if err != nil {
		t.Fatal(err)
	}
	c.ServerKey, c.PrivateKey = c.PrivateKey, c.ServerKey
	office := filepath.Join(p.config, "office.conf")
	write(t, office, c.String())
	for inUse, want := range map[string][2]bool{"device.conf\n": {true, false}, "web.conf\n": {false, true}, "": {false, false}} {
		write(t, current, inUse)
		for i, name := range []string{usualName, "web"} {
			file, isInUse, err := p.keyOf(t.Context(), name)
			if err != nil || file != []string{device, web}[i] || isInUse != want[i] {
				t.Errorf("%q, %s: %s, %v, %v", inUse, name, file, isInUse, err)
			}
		}
	}
	if err := os.Remove(current); err != nil { // an old version
		t.Fatal(err)
	}
	if _, isInUse, err := p.keyOf(t.Context(), usualName); !isInUse || err != nil {
		t.Error("device.conf is in use without that file", err)
	}

	write(t, current, "web.conf\n")
	s, shown := talk(t, exchange{agree, "delete\n"}, exchange{"did not take back", "2\n"})
	a := appOn(p.host, s)
	a.runConnect = func(args ...string) (int, error) {
		if strings.Join(args, " ") != "connect "+device+" --keep-newer" {
			t.Errorf("%q", args)
		}
		write(t, current, "device.conf\n")
		return exitDone, nil
	}
	if code, err := a.run(t.Context(), []string{"delete", "web"}); code != exitDone || err != nil {
		t.Fatalf("%d, %v\n%s", code, err, shown())
	}
	if raw, _ := os.ReadFile(device); string(raw) != mainKey || exists(web) || exists(web+".addresses") || !exists(office) || p.has("home/me/did") || !p.has("home/me/vps-key.conf") || p.has("home/me/vps-key-web.conf") {
		t.Error(p.tree())
	}
}

// The rule against older versions needs to know what is here.
// Another VPS changes no program, so it needs those that this setup would install.
func TestLinuxAnotherVPSWithOtherPrograms(t *testing.T) {
	p, _ := newPretendWithVPS(t)
	p.plant("1.10.0", "1.10.0")
	before := release.Version
	t.Cleanup(func() { release.Version = before })
	for this, want := range map[string]string{"1.9.0": "which is older", "1.11.0": "Run vps update first"} {
		release.Version = this
		tree := p.tree()
		if err := p.do(exitFailed, "add", "web"); err == nil || !strings.Contains(err.Error(), want) || p.tree() != tree {
			t.Errorf("%s: %v", this, err)
		}
	}
}

func TestShareOfASecondVPS(t *testing.T) {
	f := facts{threads: 20, memoryGB: 32, freeGB: 500}
	for name, want := range map[string]string{usualName: "16 vCPU and 16 GB RAM 16 24 400", "web": "2 vCPU and 4 GB RAM 2 4 40"} {
		share, cpu, memory := host{}.share(plan{vps: name}, f)
		if got := fmt.Sprint(share, cpu, memory, host{}.diskGB(plan{vps: name}, f)); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// Between the look at the keys and the use of one, somebody could put a link there.
func TestReadKeyFile(t *testing.T) {
	me := person{home: t.TempDir()}
	folder, outside := connectFolder(me.home), filepath.Join(t.TempDir(), "web.conf")
	write(t, filepath.Join(folder, "web.conf"), "mine")
	write(t, outside, "secret")
	for file, want := range map[string]string{filepath.Join(folder, "web.conf"): "mine", outside: "secret"} {
		if raw, err := readKeyFile(me, file); string(raw) != want || err != nil {
			t.Errorf("%s: %q, %v", file, raw, err)
		}
	}
	if err := errors.Join(os.RemoveAll(folder), os.Symlink(filepath.Dir(outside), folder)); err != nil {
		t.Fatal(err)
	}
	if raw, err := readKeyFile(me, filepath.Join(folder, "web.conf")); err == nil || len(raw) > 0 {
		t.Errorf("read %q through a link", raw)
	}
}

// The port is chosen before the questions, and another VPS can take it, or be cut off, until somebody has answered them.
func TestLinuxTwoVPSsAtOnce(t *testing.T) {
	p, _ := newPretendWithVPS(t, exchange{"", answersForWeb + answersForWeb})
	enter := p.waits(answersForWeb, "add", "shop")
	if err := p.do(exitDone, "add", "web"); err != nil {
		t.Fatal(err)
	}
	if err := enter(); err != nil || p.settingsFor("web").Port != 51821 || p.settingsFor("shop").Port != 51822 {
		t.Errorf("%v, %+v", err, p.settingsFor("shop"))
	}

	enter = p.waits(answersForWeb, "add", "third", "--port", "51999")
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: 51999})
	if err != nil {
		t.Fatal(err)
	}
	if wantError(t, enter(), "Another program uses UDP port 51999"); p.unfinished() != "" { // the port was asked for, so it is no other one
		t.Error("it has begun")
	}
	conn.Close()

	enter = p.waits(answersForWeb, "add", "third")
	works := p.host.download
	p.host.download = func(context.Context, string, func(int64, int64)) error { return errCut }
	_ = p.do(exitFailed, "add", "fourth")
	p.host.download = works
	wantError(t, enter(), "The installation of fourth did not get to its end")
	if p.unfinished() != "fourth" || exists(p.folder("third")) {
		t.Error("the one that was cut off is not the one to go on with")
	}
}

// Somebody opens a second window during an installation. It must not call that cut off, and offer to delete it.
func TestLinuxAnotherWindowDuringAdd(t *testing.T) {
	p, _ := newPretendWithVPS(t, exchange{"", answersForWeb})
	works := p.host.download
	p.host.download = func(ctx context.Context, path string, progress func(int64, int64)) error {
		for _, args := range []string{"", "add", "add shop", "add web", "resume", "delete web", "uninstall --yes"} {
			s, shown := talk(t)
			other := p.host
			other.screen = s
			code, err := appOn(other, s).run(ctx, strings.Fields(args))
			if args == "" && code == exitWrongUse { // it has no keyboard here
				continue
			}
			if wantError(t, err, "Another window"); code != exitFailed || strings.Contains(shown(), "did not get to its end") {
				t.Errorf("%s: %d\n%s", args, code, shown())
			}
		}
		return works(ctx, path, progress)
	}
	if err := p.do(exitDone, "add", "web"); err != nil || p.unfinished() != "" || !exists(p.settingsOf("web")) {
		t.Error(err)
	}
}

// What setup has closed is not its rule any more: the owner can open the same port for something else.
func TestLinuxRuleOfTheOwner(t *testing.T) {
	p, _ := newPretend(t, exchange{"", answers + answersForWeb + answersForWeb})
	if err := os.Remove(filepath.Join(p.root, "usr/sbin/ufw")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.root, "usr/bin/firewall-cmd"), "")
	open, isBroken := map[string]bool{}, false
	p.host.system = linux{root: p.root, run: func(ctx context.Context, program string, args ...string) (string, error) {
		if program != "firewall-cmd" {
			return p.run(ctx, program, args...)
		}
		what, port, _ := strings.Cut(args[len(args)-1], "=")
		switch {
		case what == "--query-port" && !open[port], what == "--remove-port" && isBroken:
			return "no", errCut
		case what == "--add-port":
			open[port] = true
		case what == "--remove-port":
			delete(open, port)
		}
		return "", nil
	}}
	add := func(args ...string) {
		t.Helper()
		if err := p.do(exitDone, append([]string{"add"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	del := func(name string, want int) {
		t.Helper()
		before := p.host.screen
		p.host.screen, _ = talk(t, exchange{agree, "delete\n"}, exchange{"did not take back", "2\n"})
		_ = p.do(want, "delete", name)
		p.host.screen = before
	}
	is := func(want ...string) {
		t.Helper()
		if len(open) != len(want) || slices.ContainsFunc(want, func(port string) bool { return !open[port+"/udp"] }) {
			t.Errorf("open: %v, want %v, %s", open, want, p.read("etc/vps-host/computer.json"))
		}
	}
	add()
	add("web")
	is("51820", "51821")
	isBroken = true
	del("web", exitFailed) // its settings are gone, and its rule is still known
	isBroken = false
	del("web", exitDone)
	is("51820")
	open["51821/udp"] = true
	add("shop", "--port", "51999")
	is("51820", "51821", "51999")
	del("shop", exitDone)
	is("51820", "51821")
	_ = p.do(exitGone, "uninstall", "--yes")
	is("51821")
}

// Without its settings, nobody knows what a folder is. It can be a VPS from a backup.
func TestLinuxKeepsTheDiskOfWeb(t *testing.T) {
	p, _ := newPretendWithVPS(t, exchange{"", answersForWeb})
	disk := filepath.Join(p.folder("web"), diskFile)
	if err := os.MkdirAll(p.folder("web"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, disk, "x")
	if wantError(t, p.do(exitFailed, "add", "web"), "Move away what you still need"); !exists(disk) || p.unfinished() != "" {
		t.Error("something was changed")
	}
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	if err := p.do(exitDone, "add", "web"); err != nil { // an empty folder has nothing to lose
		t.Error(err)
	}
}

// Another program takes the port of an installation that was cut off. Then only another port helps.
func TestLinuxGoesOnWithAnotherPort(t *testing.T) {
	p, _ := newPretendWithVPS(t, exchange{"", answersForWeb})
	works := p.host.download
	p.host.download = func(context.Context, string, func(int64, int64)) error { return errCut }
	_ = p.do(exitFailed, "add", "web")
	p.host.download = works
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: 51821})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	goOn := func(want int, args ...string) error {
		p.host.screen, _ = talk(t, exchange{"The installation of web", "1\n"})
		return p.do(want, args...)
	}
	wantError(t, goOn(exitFailed, "add"), "add web --port 51822")
	wantError(t, goOn(exitFailed, "add", "shop", "--port", "51900"), "add web --port 51822") // that port is for another one
	if err := goOn(exitDone, "add", "web", "--port", "51900"); err != nil || p.settingsFor("web").Port != 51900 {
		t.Error(err)
	}
}

// roomy is a computer with this much memory, in GB.
type roomy struct {
	linux
	memoryGB int64
}

func (r roomy) memory() (int64, error) { return r.memoryGB * gigabyte, nil }

// The limits of all VPSs together leave something for the computer itself.
func TestLinuxMemoryOfAll(t *testing.T) {
	for memory := 16; memory <= 256; memory++ {
		for others := 1; fitsAnother(memory, others) == nil; others++ {
			if main := limitNextTo(others, memory); main < agent.LeastMemoryGB || main+others*anotherMemory+hostMemory > memory {
				t.Fatalf("%d GB, %d others: the main one may have %d", memory, others, main)
			}
		}
	}

	p, _ := newPretend(t, exchange{"", answers + answersForWeb + answersForWeb + answersForWeb})
	p.host.system = roomy{p.host.system.(linux), 24}
	limit := func(want int) {
		t.Helper()
		if got := p.settingsFor(usualName).LimitMemoryGB; got != want || !strings.Contains(p.read("etc/vps-host/agent.json"), fmt.Sprintf(`"limitMemoryGB":%d,`, want)) {
			t.Errorf("the main VPS may have %d GB, want %d: %s", got, want, p.read("etc/vps-host/agent.json"))
		}
	}
	for i, args := range []string{"add", "add web", "add shop"} {
		if err := p.do(exitDone, strings.Fields(args)...); err != nil {
			t.Fatal(err)
		}
		limit([]int{16, 16, 12}[i])
	}
	f := facts{memoryGB: 24, others: 1}
	big := p.host
	big.isSmall = false
	if err := big.hasMemory(plan{vps: "third"}, f); err != nil {
		t.Error(err)
	}
	wantError(t, big.hasMemory(plan{vps: "third"}, facts{memoryGB: 24, others: 2}), "at least 32 GB")
	if text := p.lessForMain(plan{vps: "third"}, facts{memoryGB: 24, others: 2}); !strings.Contains(text, "up to 8 GB, and not 12 GB") {
		t.Errorf("%q", text)
	}
	if err := p.mainLeaves(f); err != nil {
		t.Error(err)
	}
	write(t, filepath.Join(p.folder(usualName), "share.json"), `{"cpu":2,"memoryGB":14}`)
	wantError(t, p.mainLeaves(f), "has 14 GB of memory, and with one more VPS on this computer it can have 12 GB")

	screen := p.host.screen
	p.host.screen, _ = talk(t, exchange{agree, "delete\n"}, exchange{"did not take back", "2\n"})
	if err := p.do(exitDone, "delete", "shop"); err != nil {
		t.Fatal(err)
	}
	limit(16)
	p.host.screen = screen
	p.change("etc/vps-host/vps.json", func(s string) string { return strings.Replace(s, `"limitMemoryGB":16`, `"limitMemoryGB":9`, 1) })
	p.change("etc/vps-host/agent.json", func(s string) string { return strings.Replace(s, `"limitMemoryGB":16`, `"limitMemoryGB":9`, 1) })
	if err := p.do(exitDone, "add", "third"); err != nil {
		t.Fatal(err)
	}
	limit(9) // the owner wants it so
}

// The settings of a VPS and the programs that run it have to be of one version, also after a break.
func TestLinuxGoesOnWithTheSameVersion(t *testing.T) {
	p, _ := newPretendWithVPS(t, exchange{"", answersForWeb})
	works := p.host.download
	p.host.download = func(context.Context, string, func(int64, int64)) error { return errCut }
	_ = p.do(exitFailed, "add", "web")
	p.host.download = works
	p.plant("1.10.0", "1.10.0")
	before := release.Version
	t.Cleanup(func() { release.Version = before })
	release.Version = "1.11.0"
	wantError(t, p.do(exitFailed, "resume"), "Run vps update first")
	release.Version = "1.10.0"
	if err := p.do(exitDone, "resume"); err != nil {
		t.Error(err)
	}
}

// The power goes while the last folder of an installation is deleted. The VPS is complete, and nobody may offer to delete it.
func TestLinuxCutOffAtTheVeryEnd(t *testing.T) {
	p, _ := newPretendWithVPS(t)
	for _, left := range []string{"", agentKey} {
		if err := os.MkdirAll(p.key(usualName, ""), 0o700); err != nil {
			t.Fatal(err)
		}
		if left != "" {
			write(t, p.key(usualName, left), "x")
		}
		if got := p.unfinished(); got != "" {
			t.Errorf("with %q: %s", left, got)
		}
	}
	write(t, p.key(usualName, deviceKey), "x")
	if p.unfinished() != usualName {
		t.Error("nobody goes on")
	}
}

// Without the settings of the main VPS, its port would look free, and its rule of the firewall like one that nobody needs.
func TestLinuxDamagedSettings(t *testing.T) {
	p, _ := newPretendWithVPS(t, exchange{"", answersForWeb})
	if err := p.do(exitDone, "add", "web"); err != nil {
		t.Fatal(err)
	}
	write(t, p.settingsOf(usualName), "{")
	before := p.tree()
	wantError(t, p.do(exitFailed, "delete", "web"), "The settings of vps cannot be used")
	wantError(t, p.do(exitFailed, "add", "shop"), "The settings of vps cannot be used")
	if other := differences(before, p.tree()); other != "" {
		t.Error(other)
	}
}

// Whether systemd really hides the others was tried by hand in a container with systemd.
func TestLinuxVPSsAreApart(t *testing.T) {
	raw, err := units.ReadFile("units/vps-machine@.service")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"TemporaryFileSystem=/var/lib/vps-host:ro /run/vps-host:ro", "BindPaths=/var/lib/vps-host/%i /run/vps-host/%i", "PrivateUsers=yes", "ProtectProc=invisible", "Group=vps-agent"} {
		if !strings.Contains(string(raw), "\n"+line+"\n") {
			t.Errorf("without %s", line)
		}
	}
}

// The rule of a VPS stayed when its deletion failed, and by now another one has that port. A second try leaves the rule alone,
// and that of a third one too.
func TestLinuxRuleOfAnotherVPS(t *testing.T) {
	p, _ := newPretendWithVPS(t, exchange{"", answersForWeb})
	if err := p.do(exitDone, "add", "web"); err != nil {
		t.Fatal(err)
	}
	if err := p.note(func(c *computer) { c.Firewall = append(c.Firewall, "ufw 51821/udp old", "ufw 51900/udp third") }); err != nil {
		t.Fatal(err)
	}
	p.change("etc/ufw", func(s string) string { return s + "ufw allow 51900/udp comment 'VPS Control'\n" })
	parts := p.tracesOf(p.former("old"))
	for _, last := range parts[len(parts)-1] {
		if err := last.remove(t.Context(), nil); err != nil {
			t.Error(err)
		}
	}
	if rules := p.read("etc/ufw"); !strings.Contains(rules, "51821/udp") || !strings.Contains(rules, "51900/udp") {
		t.Error("another VPS lost its rule:", rules)
	}
}
