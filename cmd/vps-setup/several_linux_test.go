//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	vm "vps-control/internal/machine"
	"vps-control/internal/release"
	"vps-control/internal/tunnel"
)

// answersForWeb are for a VPS after the first one: its name is known.
const answersForWeb = "long password\nlong password\n\n\n"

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

// differences are the lines that are only in one of two trees.
func differences(before, after string) string {
	var all strings.Builder
	for _, side := range []struct{ sign, these, others string }{{"-", before, after}, {"+", after, before}} {
		for line := range strings.Lines(side.these) {
			if !strings.Contains(side.others, line) {
				all.WriteString(side.sign + line)
			}
		}
	}
	return all.String()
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
	if did := strings.Join(p.did, "\n"); strings.Contains(did, agentService) || strings.Contains(did, machineService(usualName)) || strings.Contains(did, "daemon-reload") || !strings.Contains(did, "ufw allow 51821/udp") {
		t.Errorf("it touched what is not its:\n%s", did)
	}
	// Only the main one has an agent, so web can ask this computer for nothing. Its key is not even here.
	if text := p.read("etc/vps-host/agent.json"); !strings.Contains(text, `"vps"`) || strings.Contains(text, "web") || p.has("var/lib/vps-host/keys-web") {
		t.Error(text)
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
	if p.has("var/run-agent") || p.has("etc/vps-host/agent.conf") || p.has("home/me/vps-key.conf") || p.servers["web"] == nil || !p.has("home/me/vps-key-web.conf") {
		t.Error(p.tree())
	}
	if rules := p.read("etc/ufw"); rules != "ufw allow 51821/udp comment 'VPS Control'\n" {
		t.Error(rules)
	}
	// Its programs can still be new, and the agent does not come back with them.
	p.payload.(fstest.MapFS)["payload/vps-agent"].Data = []byte("newer agent")
	if err := p.do(exitDone, "update"); err != nil || p.read("usr/local/libexec/vps-host/vps-agent") != "newer agent" || p.has("var/run-agent") {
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
func TestLinuxInstalledVersion(t *testing.T) {
	p, _ := newPretendWithVPS(t)
	says := func(setup, agent string) {
		for name, version := range map[string]string{"vps-setup": setup, "vps-agent": agent} {
			if err := errors.Join(os.Remove(p.program(name)), os.WriteFile(p.program(name), []byte("#!/bin/sh\necho "+version+"\n"), 0o755)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct{ setup, agent, want string }{
		{"1.10.0", "1.10.0", "1.10.0"}, {"1.9.0", "1.10.0", "1.10.0"}, {"1.10.0", "1.9.0", "1.10.0"}, {"development", "1.9.0", "1.9.0"}, {"x", "x", ""},
	} {
		if says(tc.setup, tc.agent); p.installed(t.Context()) != tc.want {
			t.Errorf("%+v: %q", tc, p.installed(t.Context()))
		}
	}
	says("1.10.0", "1.10.0")
	before := release.Version
	t.Cleanup(func() { release.Version = before })
	for this, want := range map[string]string{"1.9.0": "which is older", "1.11.0": "Run update first"} {
		release.Version = this
		tree := p.tree()
		if err := p.do(exitFailed, "add", "web"); err == nil || !strings.Contains(err.Error(), want) || p.tree() != tree {
			t.Errorf("%s: %v", this, err)
		}
	}
	release.Version = "1.9.0"
	for _, command := range []string{"update", "programs"} {
		wantError(t, p.do(exitFailed, command), "which is older")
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
