package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/elevate"
)

// putAgent is VPS Agent as an installation has it.
func (w *world) putAgent() {
	w.service, w.groups = "running", true
	w.put(filepath.Join(w.agentDir(), agentProgram), filepath.Join(w.pc.profiles, agentService, "NTUSER.DAT"))
	setValue(w.t, w.pc.machine, profileList+`\`+elevate.ServiceSID(agentService), "ProfileImagePath", "x")
}

// This has stopped the first removal on a real PC. The rest has to go all the same.
func TestWindowsKeepsTheProfile(t *testing.T) {
	w := newWorld(t)
	putAll := func() {
		w.putAgent()
		w.put(filepath.Join(w.programDir(), setupFile), w.computerFile())
		setValue(t, w.pc.machine, appsKey, "DisplayName", product)
	}
	putAll()
	w.machine("V", usualName)
	w.save()
	w.holdsProfile = true
	hasProfile := func() bool { return exists(filepath.Join(w.pc.profiles, agentService)) }
	check := func(when string, args string, want int, says string) {
		t.Helper()
		code, err, shown := w.uninstall(args)
		if code != want || err != nil || strings.Contains(strings.Join(strings.Fields(shown), " "), "deletes it when you restart Windows") != (says != "") {
			t.Errorf("%s, %s: %d, %v\n%s", when, args, code, err, shown)
		}
	}

	check("before", "--check", exitSomethingThere, "")
	check("the first time", "--yes", exitGone, "later")
	if has, _ := w.pc.machine.has(appsKey); has || w.service != "" || exists(w.agentDir()) || exists(w.programDir()) || exists(w.dir) || exists(w.drive("V")) || !hasProfile() {
		t.Error("the rest is still there, or the profile is gone already")
	}
	check("before the restart", "--check", exitDone, "later")
	check("the second time", "--yes", exitGone, "later")

	putAll() // before the restart. The new service uses the same profile
	check("installed again", "--check", exitSomethingThere, "")
	w.restart()
	if !hasProfile() {
		t.Error("the new service has lost its profile")
	}
	w.holdsProfile = true
	check("the new one", "--yes", exitGone, "later")
	w.restart()
	check("after the restart", "--check", exitDone, "")
	if hasProfile() {
		t.Error("the profile is still there")
	}
}

func TestDeleteWhileWindowsKeepsTheProfile(t *testing.T) {
	w := newWorld(t)
	w.putAgent()
	w.machine("V", usualName)
	w.save()
	w.holdsProfile = true
	code, err, shown := w.delete(usualName, exchange{"last VPS", "1\n"})
	if code != exitDone || err != nil || !strings.Contains(shown, "The VPS vps is gone") || !strings.Contains(shown, "Windows still has it open") {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

// A build without vps-agent.exe once deleted the VPS first, and only then said that it cannot remove the agent.
func TestABuildWithoutTheAgentDeletesNothing(t *testing.T) {
	for _, command := range []string{"uninstall --yes", "delete vps"} {
		w := newWorld(t)
		w.pc.hasOwn = func(name string) bool { return name != agentProgram }
		w.putAgent()
		w.machine("V", usualName)
		w.put(filepath.Join(w.person(mySID).roaming, "device.conf"))
		w.save()
		code, err, shown := w.run(command)
		if code != exitFailed || len(w.saved().Machines) != 1 || !exists(w.drive("V", usualName, "disk.vhdx")) || !exists(w.person(mySID).roaming) || w.service == "" {
			t.Errorf("%s: %d, %v\n%s", command, code, err, shown)
		}
		wantError(t, err, "Nothing was deleted")
		wantError(t, err, agentProgram)

		// Without the agent, it can do everything.
		w.service, w.groups = "", false
		if err := w.deleteProfile(); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(w.agentDir()); err != nil {
			t.Fatal(err)
		}
		if err := w.obstacles(t.Context(), ""); err != nil {
			t.Errorf("%s, without the agent: %v", command, err)
		}
	}
}
