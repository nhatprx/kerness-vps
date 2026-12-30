//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	vm "vps-control/internal/machine"
	"vps-control/internal/tunnel"
)

func (p *pretendMac) mustDo(args ...string) {
	p.Helper()
	if p.do(exitDone, args...); p.Failed() {
		p.FailNow()
	}
}

// delete answers what it asks about one VPS.
func (p *pretendMac) delete(name string, want int, more ...exchange) string {
	p.Helper()
	s, shown := talk(p.T, append([]exchange{{agree, "delete\n"}, {"did not take back", "2\n"}}, more...)...)
	p.host.screen = s
	if err := p.do(want, "delete", name); err != nil {
		p.Fatalf("%v\n%s", err, shown())
	}
	return shown()
}

// quietTree is without what the agent writes at each of its starts.
func (p *pretendMac) quietTree() string {
	write(p.T, p.m.log("agent"), "")
	return p.tree()
}

func (p *pretendMac) isInFirewall() bool { return p.m.isAllowed(p.Context()) }

func TestMacSecondVPS(t *testing.T) {
	p, _ := newPretendMac(t, exchange{"", macAnswers + answersForWeb})
	p.mustDo("add")
	withMain := p.quietTree()
	p.did = nil
	p.mustDo("add", "web")
	const service = systemDomain + machineLabel + ".web"
	did := strings.Join(p.did, "\n")
	if !p.loaded[service] || len(p.servers) != 2 || strings.Contains(did, "vfkit") || strings.Contains(did, labelOf(usualName)) {
		t.Errorf("%v, it did:\n%s", p.loaded, did)
	}
	list, err := p.list(t.Context())
	ports, err2 := p.portsBut(usualName)
	if err != nil || err2 != nil || len(list) != 2 || list[1].Name != "web" || list[1].Folder != p.folder("web") || !slices.Equal(ports, []uint16{tunnel.Port + 1}) {
		t.Errorf("%+v, %v", list, err)
	}
	if awake, err := p.m.awakeVPSs(t.Context()); err != nil || !slices.Equal(awake, []string{usualName, "web"}) {
		t.Error(awake, err)
	}
	for _, name := range []string{usualName, "web"} {
		if _, isThere := p.recordedKey(name); !isThere {
			t.Errorf("open does not know the key of %s", name)
		}
	}
	limit := func() int {
		s, err := vm.Load(p.settingsOf(usualName))
		if err != nil {
			t.Fatal(err)
		}
		return s.LimitMemoryGB
	}
	if limit() != limitNextTo(1, 16) || !p.loaded[systemDomain+agentLabel] {
		t.Errorf("the dashboard can give the first one %d GB, and the agent runs: %t", limit(), p.loaded[systemDomain+agentLabel])
	}
	// The supervisor of the other one also has a virtual machine in our folder.
	p.vms[7] = "vfkit --device virtio-blk,path=" + p.folder(usualName) + "/disk.raw"
	p.vms[8] = "vfkit --device virtio-blk,path=" + p.folder("web") + "/disk.raw"
	write(t, p.m.log("web")+".old", "x")
	p.delete("web", exitDone)
	if p.vms[7] == "" || p.vms[8] != "" || p.loaded[service] || !p.loaded[systemDomain+labelOf(usualName)] || !p.loaded[systemDomain+agentLabel] {
		t.Errorf("%v, %v", p.vms, p.loaded)
	}
	if !p.isInFirewall() {
		t.Error("the firewall keeps other devices away from the VPS that stays")
	}
	if other := differences(withMain, p.quietTree()); other != "" {
		t.Error(other)
	}
}

// While one window makes or removes a VPS, no other one does, and the lock goes with the rest.
func TestMacOneAtATime(t *testing.T) {
	p, _ := newPretendMac(t)
	before := p.tree()
	unlock, err := p.hold()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.begin(plan{vps: usualName}); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{"add", "add web", "resume", "delete vps", "uninstall --yes"} {
		wantError(t, p.do(exitFailed, strings.Fields(args)...), "Another window")
	}
	unlock()
	write(t, p.lock, "") // of a program that was killed
	_ = p.do(exitGone, "uninstall", "--yes")
	p.isClean(before)
}

func TestMacUninstallSeveral(t *testing.T) {
	p, _ := newPretendMac(t, exchange{"", macAnswers + answersForWeb + answersForWeb})
	before := p.tree()
	for _, args := range [][]string{{"add"}, {"add", "web"}, {"add", "shop", "--port", "51999"}} {
		p.mustDo(args...)
	}
	for _, name := range p.withAgent() {
		write(t, tunnel.AddressesFile(p.agentFile(name)), "192.0.2.1:51820") // the agent notes where the VPS answered
	}
	_ = p.do(exitGone, "uninstall", "--yes")
	p.isClean(before)
	_ = p.do(exitDone, "uninstall", "--check")
}

// The main one goes first, and the other one works on, also after the Mac has started again.
func TestMacDeleteTheMainOneOfSeveral(t *testing.T) {
	p, _ := newPretendMac(t, exchange{"", macAnswers + answersForWeb})
	before := p.tree()
	p.mustDo("add")
	p.mustDo("add", "web")
	if err := p.m.setStartsAtBoot(t.Context(), "web", true); err != nil {
		t.Fatal(err)
	}
	if shown := p.delete(usualName, exitDone); strings.Contains(shown, "last VPS") {
		t.Error(shown)
	}
	onlyWeb := func(when string) {
		t.Helper()
		files, _ := filepath.Glob(p.path(plistOf("*")))
		if len(p.loaded) < 3 || p.loaded[systemDomain+labelOf(usualName)] || !p.loaded[systemDomain+labelOf("web")] || !p.loaded[systemDomain+agentLabel] || len(p.servers) != 1 || !slices.Contains(files, p.path(plistOf(labelOf("web")))) {
			t.Errorf("%s: %v, %v", when, p.loaded, files)
		}
		if !p.isInFirewall() {
			t.Errorf("%s, the firewall keeps other devices away from the VPS that stays", when)
		}
	}
	onlyWeb("after the deletion")
	p.payload.(fstest.MapFS)["payload/vps-agent"].Data = []byte("newer agent")
	p.did = nil
	p.mustDo("update")
	if !slices.ContainsFunc(p.did, func(did string) bool { return strings.Contains(did, "--add") }) {
		t.Error("the firewall only knows the program from before")
	}
	onlyWeb("after an update")
	p.powerCut()
	onlyWeb("after a restart")
	p.delete("web", exitGone, exchange{"last VPS", "2\n"})
	p.isClean(before)
}

// VPS Connect only has to stop when it uses the VPS that is asked, and otherwise nobody starts it again.
func TestMacConnectOfAnotherVPSRunsOn(t *testing.T) {
	p, _ := newPretendMac(t, exchange{"", macAnswers + answersForWeb})
	p.mustDo("add")
	p.mustDo("add", "web")
	if err := os.MkdirAll(p.guest.config, 0o700); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{"vps-key.conf": deviceKey, "vps-key-web.conf": "web.conf"} {
		if err := os.Rename(filepath.Join(p.home, from), filepath.Join(p.guest.config, to)); err != nil {
			t.Fatal(err)
		}
	}
	service := fmt.Sprintf("gui/%d/%s", os.Getuid(), connectLabel)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // nothing answers in this test
	for _, inUse := range []string{deviceKey, "web.conf"} {
		write(t, filepath.Join(p.guest.config, currentKey), inUse+"\n")
		p.loaded[service] = true
		if _, err := p.reach(ctx, p.former("web"), func(func()) {}); err == nil {
			t.Error("who has answered?")
		}
		if p.loaded[service] != (inUse == deviceKey) {
			t.Errorf("VPS Connect uses %s, and runs: %t", inUse, p.loaded[service])
		}
	}
}

// Whatever call is the last one before the power goes, a second VPS can go on or go, and the main one does not notice.
func TestMacSecondVPSCutOff(t *testing.T) {
	for _, then := range []string{"resume", "delete", "uninstall"} {
		t.Run(then, func(t *testing.T) {
			for at := 1; ; at++ {
				p, _ := newPretendMac(t, exchange{"", macAnswers + answersForWeb})
				before := p.tree()
				p.mustDo("add")
				if err := p.m.setStartsAtBoot(t.Context(), usualName, true); err != nil {
					t.Fatal(err)
				}
				withMain := p.quietTree()
				p.calls, p.cutAt = 0, at
				if _, err := appOn(p.host, p.host.screen).run(t.Context(), []string{"add", "web"}); err == nil {
					if at < 3 {
						t.Errorf("cut at %d, and it says that it is done", at)
					}
					return
				}
				p.powerCut()
				if p.unfinished() != "web" {
					t.Fatalf("%d: %q is not finished", at, p.unfinished())
				}
				switch then {
				case "resume":
					if p.mustDo("resume"); p.unfinished() != "" || !p.loaded[systemDomain+labelOf("web")] {
						t.Fatalf("%d: it is still not done", at)
					}
				case "delete":
					p.delete("web", exitDone)
					if other := differences(withMain, p.quietTree()); other != "" {
						t.Fatalf("%d: %s", at, other)
					}
				}
				_ = p.do(exitGone, "uninstall", "--yes")
				if p.isClean(before); t.Failed() {
					t.Fatalf("cut at %d", at)
				}
			}
		})
	}
}
