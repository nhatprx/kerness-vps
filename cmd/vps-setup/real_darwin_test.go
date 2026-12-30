package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"vps-control/internal/hostupdate"
	vm "vps-control/internal/machine"
	"vps-control/internal/tunnel"
)

// A copy of this test with the name of vfkit is a virtual machine that does nothing.
func init() {
	if filepath.Base(os.Args[0]) == vfkitFile {
		time.Sleep(10 * time.Minute)
		os.Exit(0)
	}
}

// TestRealLaunchd has everything but a virtual machine: the services, the download, the firewall, the session of a person, and
// the removal. It is for a Mac that is thrown away afterwards, as root. The programs come from TEST_PROGRAMS.
func TestRealLaunchd(t *testing.T) {
	programs := os.Getenv("TEST_PROGRAMS")
	if programs == "" || os.Geteuid() != 0 {
		t.Skip("it changes the whole system")
	}
	s, shown := talk(t)
	h := newMachine(s).(host)
	m := h.system.(mac)
	ctx := t.Context()
	if h.hasHost() {
		t.Fatal("there is an installation already")
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(shown())
			logs, _ := filepath.Glob(filepath.Join(m.logs(), "*"))
			for _, file := range logs {
				raw, _ := os.ReadFile(file)
				t.Logf("%s:\n%s", file, raw)
			}
		}
	})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	within := func(what string, is func() bool) {
		t.Helper()
		for end := time.Now().Add(time.Minute); !is(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("in a minute, this did not happen: %s", what)
			}
		}
	}
	command := func(want int, args ...string) {
		t.Helper()
		if code, err := appOn(h, s).run(ctx, args); code != want {
			t.Fatalf("%q: %d, %v, want %d", args, code, err, want)
		}
	}
	command(exitDone, "uninstall", "--check")
	t.Logf("a VPS on this Mac: %v", m.check(ctx))
	must(m.isOnlyOfRoot())
	if memory, err := m.memory(); err != nil || memory < gigabyte {
		t.Error(memory, err)
	}
	t.Log(m.limits(ctx))

	// The programs, and vfkit from its makers.
	agentProgram, err := os.ReadFile(filepath.Join(programs, "vps-agent"))
	must(err)
	h.payload, h.self = fstest.MapFS{"payload/vps-agent": {Data: agentProgram}}, filepath.Join(programs, "vps-setup")
	unlock, err := h.hold()
	must(err)
	for path, most := range map[string]os.FileMode{filepath.Dir(h.lock): 0o755, h.lock: 0o600} { // or others could stop every setup
		info, err := os.Stat(path)
		must(err)
		if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Uid != 0 || info.Mode().Perm()&^most != 0 {
			t.Errorf("%s is not only for root: %v", path, info.Mode())
		}
	}
	must(h.begin(plan{vps: usualName}))
	command(exitFailed, "uninstall", "--yes")
	unlock()
	must(m.install(ctx, func(string) {}, computer{}, h.note))
	must(h.makeFolders())
	must(errors.Join(m.prepare(ctx), h.placeProgram("vps-agent"), h.placeProgram("vps-setup")))
	for _, args := range [][]string{
		{"/usr/bin/codesign", "--verify", "--strict", `-R=anchor apple generic and certificate leaf[subject.OU] = "HYSCB8KRL2"`, m.vfkit()},
		{m.vfkit(), "--version"},
	} {
		said, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if t.Logf("%q: %s", args, said); err != nil {
			t.Errorf("%q: %v", args, err)
		}
	}

	// A VPS with a program that does nothing in place of vfkit.
	self, err := os.Executable()
	must(err)
	pretend := filepath.Join(t.TempDir(), vfkitFile)
	must(hostupdate.Replace(self, pretend))
	must(os.Chmod(pretend, 0o755))
	must(os.Mkdir(h.folder(usualName), 0o700))
	must(os.WriteFile(h.settingsOf(usualName), []byte(`{"name":"vps","port":51999,"folder":"`+h.folder(usualName)+`","hypervisor":"`+pretend+`","limitCPU":2,"limitMemoryGB":4}`), 0o600))
	must(m.startVPS(ctx, usualName))
	must(h.supervised(ctx, usualName, vm.Client.Start))
	vms := func() []int {
		all, err := m.machines()
		must(err)
		return all[usualName]
	}
	first := vms()
	if awake, err := m.awakeVPSs(ctx); len(first) != 1 || err != nil || !slices.Equal(awake, []string{usualName}) {
		t.Fatal(first, awake, err)
	}
	if said := m.said(usualName); !strings.Contains(said, "The VPS runs") {
		t.Errorf("the log of the VPS: %q", said)
	}
	supervisor := func() string {
		said, _ := exec.Command("/usr/bin/pgrep", "-f", "vps-agent machine vps").Output()
		return strings.TrimSpace(string(said))
	}
	before := supervisor()
	pid, err := strconv.Atoi(before)
	must(err)
	must(m.kill(pid))
	within("the VPS comes back once, after its supervisor was killed", func() bool {
		now := vms()
		return len(now) == 1 && now[0] != first[0] && supervisor() != before
	})

	// Another VPS beside it. The end of one is not that of the other.
	must(os.Mkdir(h.folder("web"), 0o700))
	must(os.WriteFile(h.settingsOf("web"), []byte(`{"name":"web","port":51998,"folder":"`+h.folder("web")+`","hypervisor":"`+pretend+`","limitCPU":2,"limitMemoryGB":4}`), 0o600))
	stays := vms()
	for range 2 { // the second time, the service has to come back after its removal
		must(m.killVPS(ctx, "web"))
		must(m.startVPS(ctx, "web"))
		must(h.supervised(ctx, "web", vm.Client.Start))
		if awake, err := m.awakeVPSs(ctx); err != nil || !slices.Equal(awake, []string{usualName, "web"}) || !slices.Equal(vms(), stays) {
			t.Fatal(awake, vms(), stays, err)
		}
	}

	// The agent has no VPS to talk to, but it runs, and what it asks for is started.
	state, err := tunnel.LoadState(t.TempDir())
	must(err)
	key, err := state.AddDevice("agent")
	must(err)
	must(errors.Join(os.WriteFile(filepath.Join(h.settings, agentKey), []byte(key), 0o400), os.WriteFile(h.settingsOf("agent"), []byte(`{"vmName":"vps","limitCPU":2,"limitMemoryGB":4,"port":51999}`), 0o600)))
	for range 2 {
		must(m.restartAgent(ctx))
		within("the agent starts", func() bool { return strings.Count(m.agentSaid(ctx), "starts") == 1 })
	}
	time.Sleep(11 * time.Second) // launchd starts nothing twice within 10
	if status, err := hostupdate.ReadStatus(h.updates); status != nil || err != nil {
		t.Errorf("somebody looked for an update that nobody asked for: %+v, %v", status, err)
	}
	now := time.Now()
	must(os.Chtimes(h.trigger, now, now))
	within("the look for an update", func() bool {
		status, _ := hostupdate.ReadStatus(h.updates)
		return status != nil && status.Stage == hostupdate.Refused // this build gets none
	})

	// The firewall may be off, but it still knows its programs, and each one only once.
	for range 3 {
		err := m.allow(ctx)
		if said, _ := m.run(ctx, firewall, "--listapps"); err != nil || strings.Count(said, h.program("vps-agent")) != 1 {
			t.Errorf("the firewall: %v\n%s", err, said)
		}
	}

	// The person who has started sudo, with and without a desktop.
	if owner, err := m.owner(ctx); err != nil {
		t.Error(err)
	} else if owner != nil {
		people, err := m.people(ctx)
		if err != nil || !slices.Contains(people, *owner) {
			t.Errorf("%+v is not in %+v, %v", owner, people, err)
		}
		cmd, hasDesktop := m.as(ctx, *owner, "/bin/sh", "-c", `echo "$(id -u) $HOME ${SUDO_UID:-none}"; exit 10`)
		said, err := cmd.CombinedOutput()
		t.Logf("%+v, desktop %t: %s", owner, hasDesktop, said)
		if exit := new(exec.ExitError); !errors.As(err, &exit) || exit.ExitCode() != 10 || strings.TrimSpace(string(said)) != strconv.Itoa(owner.uid)+" "+owner.home+" none" {
			t.Errorf("%v: %q", err, said)
		}
	}

	command(exitSomethingThere, "uninstall", "--check")
	command(exitGone, "uninstall", "--yes")
	command(exitDone, "uninstall", "--check")
	if exists(h.lock) {
		t.Error("the lock is still there")
	}
	if left, err := m.machines(); len(left) > 0 || err != nil || supervisor() != "" {
		t.Errorf("still there: %v, %q", left, supervisor())
	}
}
