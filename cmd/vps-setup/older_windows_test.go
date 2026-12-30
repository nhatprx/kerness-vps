package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/hostupdate"
)

// programs puts real programs there that say these versions. "" is one that does not work.
func (w *world) programs(setup, agent, shown string) {
	w.t.Helper()
	for path, version := range map[string]string{filepath.Join(w.programDir(), setupFile): setup, filepath.Join(w.agentDir(), agentProgram): agent} {
		content := "broken"
		if version != "" {
			content = string(programOf(w.t, version))
		}
		write(w.t, path, content)
	}
	setValue(w.t, w.pc.machine, appsKey, "DisplayVersion", shown)
}

func TestInstalledVersion(t *testing.T) {
	for _, tc := range []struct{ name, setup, agent, shown, proven, want string }{
		{"all the same", v2, v2, v2, "", v2},
		{"a broken program", "", "", v2, "", v2},
		{"cut off before the list of apps", v2, v2, v1, "", v2},
		{"put back, but not in the list of apps", v1, v1, v2, "", v1},
		{"only the agent", v1, v2, v1, "", v2},
		{"nothing works", "", "", "", "", ""},
		{"nothing but the agent", "", v2, "", "", v2},
		{"in an update that is not finished", v2, v2, v2, v1, v1},
	} {
		w := newWorld(t)
		w.programs(tc.setup, tc.agent, tc.shown)
		if tc.proven != "" {
			write(t, filepath.Join(w.updateDir(), "previous", "files.json"), `{"version":"`+v2+`","from":"`+tc.proven+`","files":[]}`)
		}
		if got := w.installed(t.Context()); got != tc.want {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
}

// Without the check, all of this would go back: the agent, setup, and the updater that has all rights.
func TestUpdateByHandWithAnOldDownload(t *testing.T) {
	begin := func(t *testing.T) (w *world, options func() string, programs func() string) {
		w, _ = newWorldToInstall(t)
		w.state.Feature, w.state.Task = "Enabled", true // the task is the first thing that update takes away
		w.machine("V", usualName)
		w.save()
		write(t, filepath.Join(w.agentDir(), agentKey), keyOf("this"))
		u := updateTest{t: t, updateWorld: updateWorld{Folder: t.TempDir(), Role: "by hand"}}
		t.Setenv(worldVariable, u.file("world.json"))
		u.save()
		other, err := u.updateWorld.installer()
		if err != nil {
			t.Fatal(err)
		}
		w.pc.agentProgram, w.pc.registerUpdater = other.pc.agentProgram, func(string) error { return nil }
		write(t, w.pc.self, string(programOf(t, v1)))
		w.programs(v2, v2, v2)
		thisIs(t, v1)
		return w, func() string { raw, _ := os.ReadFile(u.file("options")); return string(raw) }, func() string {
			shown, _ := w.pc.machine.value(appsKey, "DisplayVersion")
			return versionOf(filepath.Join(w.programDir(), setupFile)) + " " + shown
		}
	}
	for _, args := range []string{"update", "programs", "add", "resume"} {
		w, options, programs := begin(t)
		code, err, _ := w.run(args)
		if code != exitFailed || err == nil || !strings.Contains(err.Error(), v1) || !strings.Contains(err.Error(), v2) {
			t.Errorf("%s: %d, %v", args, code, err)
		}
		if programs() != v2+" "+v2 || options() != "" || !w.saved().Task || exists(w.updateDir()) {
			t.Errorf("%s changed something: %s, agent %q", args, programs(), options())
		}
	}
	const withoutConnect = "without vps-connect.exe in it" // this test has no more
	w, options, programs := begin(t)
	_, err, _ := w.run("update --older")
	if wantError(t, err, withoutConnect); programs() != v1+" "+v1 || options() != "-vm vps -older" {
		t.Errorf("somebody wants it: %s, agent %q", programs(), options())
	}
	w, options, programs = begin(t)
	w.programs(v1, v1, v1)
	_, err, _ = w.run("update --older")
	if wantError(t, err, withoutConnect); programs() != v1+" "+v1 || options() != "-vm vps" {
		t.Errorf("the same version again: %s, agent %q", programs(), options())
	}
	// The new version is in place, but the updater would go back, and so may somebody.
	w, options, programs = begin(t)
	write(t, filepath.Join(w.updateDir(), "previous", "files.json"), `{"version":"`+v2+`","from":"`+v1+`","files":[]}`)
	_, err, _ = w.run("update --older")
	if wantError(t, err, withoutConnect); programs() != v1+" "+v1 || options() != "-vm vps -older" || hostupdate.Proven(w.updateDir()) != "" {
		t.Errorf("in an update that was cut off: %s, agent %q", programs(), options())
	}
}

func TestAnswerOfVPSConnect(t *testing.T) {
	file := filepath.Join(t.TempDir(), staysFile)
	for content, want := range map[string]string{"": "", v2: v2, "nonsense": "", v2 + "\nmore": ""} {
		if write(t, file, content); versionIn(file) != want {
			t.Errorf("%q: %q", content, versionIn(file))
		}
	}
}
