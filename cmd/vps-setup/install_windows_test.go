package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"

	"vps-control/internal/hostkey"
)

// newWorldToInstall is a world on which nothing of ours was ever installed. sleep is what Windows does now.
func newWorldToInstall(t *testing.T) (w *world, sleep map[setting]uint32) {
	t.Helper()
	w = newWorld(t)
	w.useRealFolders()
	w.put(w.pc.self)
	w.state.Feature = "Disabled"
	w.save()
	if err := os.MkdirAll(w.pc.root("V"), 0o700); err != nil {
		t.Fatal(err)
	}
	sleep = map[setting]uint32{sleepAfter: 1200, hibernateAfter: 0}
	w.pc.sleep = sleepSettings{
		scheme: func() (string, error) { return "{balanced}", nil },
		read:   func(_ string, id setting) (uint32, error) { return sleep[id], nil },
		write: func(scheme string, id setting, seconds uint32) error {
			if scheme != "balanced" {
				t.Errorf("changed the plan %s", scheme)
			}
			sleep[id] = seconds
			return nil
		},
	}
	w.pc.restart = func() error { return errRestart }
	return w, sleep
}

var errRestart = errors.New("this is where Windows restarts")

func (w *world) run(args string, exchanges ...exchange) (int, error, string) {
	w.t.Helper()
	s, shown := talk(w.t, exchanges...)
	w.screen = s
	code, err := appOn(w.installer, s).run(w.t.Context(), strings.Fields(args))
	return code, err, shown()
}

// noUbuntu answers in place of the internet, and what it sends is damaged. So an installation ends in the download.
func noUbuntu(t *testing.T) {
	before := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = before })
	http.DefaultClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		text := "half a disk"
		if strings.HasSuffix(r.URL.Path, "SHA256SUMS") {
			text = ""
			for _, processor := range []string{"amd64", "arm64"} {
				text += strings.Repeat("0", 64) + " *ubuntu-26.04-server-cloudimg-" + processor + ".img\n"
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(text)), Request: r}, nil
	})}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The answers for a new installation. The VPS can only be on one drive, so nobody asks for it.
var newAnswers = []exchange{{"How should this PC run the VPS?", "1\n"}, {"Name", "home\n"}, {"New password", "long enough\nlong enough\n"}, {"spare key be saved", "2\n"}, {"Press Enter to install", "\n"}}

const askedToGoOn = "did not get to its end"

// An installation can be cut off at any moment. Then it is in the list of installed apps, it can go on without asking
// anything again, and all of it can go.
func TestCutOff(t *testing.T) {
	quick(t)
	noUbuntu(t)
	beforeRestart := func(t *testing.T, w *world, _ map[setting]uint32) {
		code, err, shown := w.run("add", append(newAnswers, exchange{"Press Enter to restart now", "\n"})...)
		if code != exitFailed || !errors.Is(err, errRestart) || !strings.Contains(shown, "npx.cmd @nhatprx/vps-controller") || !w.saved().Task {
			t.Fatalf("%d, %v\n%s", code, err, shown)
		}
	}
	inDownload := func(t *testing.T, w *world, sleep map[setting]uint32) {
		beforeRestart(t, w, sleep)
		w.state = w.saved()
		w.state.Feature = "Enabled"
		w.save()
		code, err, shown := w.run("resume")
		wantError(t, err, "download is damaged")
		if code != exitFailed || strings.Contains(shown, "Password") || w.saved().Task {
			t.Fatalf("%d\n%s", code, shown)
		}
	}
	for _, tc := range []struct {
		name  string
		until func(*testing.T, *world, map[setting]uint32)
		goOn  string // the error at the next stop
	}{
		{"before the restart", beforeRestart, errRestart.Error()},
		{"in the download, after the restart", inDownload, "download is damaged"},
		{"while the machine was made", func(t *testing.T, w *world, sleep map[setting]uint32) {
			inDownload(t, w, sleep)
			w.state = w.saved()
			w.machine("V", usualName)
			w.put(filepath.Join(w.dir, "seed-1", "tunnel.json"), filepath.Join(w.dir, "hyperv.ps1"))
			w.save()
		}, "download is damaged"},
		{"inside the VPS", func(t *testing.T, w *world, sleep map[setting]uint32) {
			inDownload(t, w, sleep)
			w.state = w.saved()
			w.machine("V", usualName)
			w.save()
			write(t, w.key(plan{Name: usualName}, windowsKey), keyOf("this"))
			write(t, w.key(plan{Name: usualName}, addressFile), "192.0.2.7")
			if err := os.Remove(w.planFile()); err != nil {
				t.Fatal(err)
			}
			sleep[sleepAfter] = 0
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, sleep := newWorldToInstall(t)
			tc.until(t, w, sleep)
			store, spareFile := hostkey.Store{Folder: w.dir, Agent: w.dir}, filepath.Join(findPlaces()[0].folder, hostkey.SpareName)
			key, err := store.Find(nil)
			if err != nil || !store.IsSpare(spareFile) {
				t.Errorf("no key or no spare one: %v", err)
			}
			w.pc.isElevated = func() bool { return false }
			if text, err := w.pc.machine.value(appsKey, "UninstallString"); err != nil || !strings.HasSuffix(text, `vps-setup.exe" uninstall`) || w.unfinished() == "" || !w.isHere() {
				t.Errorf("nobody can see it: %s, %v", text, err)
			}
			w.pc.isElevated = func() bool { return true }
			record, err := os.ReadFile(w.computerFile())
			if want := `{"hyperVWasOn":false,"powerScheme":"balanced","sleepAfter":1200,"hibernateAfter":0}`; err != nil || string(record) != want {
				t.Errorf("wrote down %s, %v", record, err)
			}

			sleep[sleepAfter] = 0 // as setup makes it
			if tc.goOn != "" {
				for range 2 {
					code, err, shown := w.run("add", exchange{askedToGoOn, "1\n"}, exchange{"", "\n"})
					wantError(t, err, tc.goOn)
					if code != exitFailed || strings.Contains(shown, "Password") || w.unfinished() == "" || len(w.saved().Machines) > 0 {
						t.Errorf("it does not go on: %d\n%s", code, shown)
					}
				}
				if again, _ := os.ReadFile(w.computerFile()); string(again) != string(record) {
					t.Errorf("wrote down its own settings: %s", again)
				}
				if again, err := store.Find(nil); err != nil || again != key {
					t.Errorf("another key: %+v, %v", again, err)
				}
				if p, _, err := w.savedPlan(); err != nil || p.HostKey != key.Public {
					t.Errorf("the VPS would get another key: %s, %v", p.HostKey, err)
				}
				if raw, _ := os.ReadFile(w.planFile()); !strings.Contains(string(raw), `"server":"home"`) || !strings.Contains(string(raw), `"drive":"V"`) {
					t.Errorf("the plan is lost: %s", raw)
				}
			}

			code, err, shown := w.run("add", exchange{askedToGoOn, "2\n"}, exchange{agree, "delete\n"}, exchange{"Hyper-V", "2\n"})
			if code != exitGone || err != nil || w.saved().Feature != "DisablePending" || sleep[sleepAfter] != 1200 {
				t.Errorf("%d, %v, Hyper-V %s, sleep %d\n%s", code, err, w.saved().Feature, sleep[sleepAfter], shown)
			}
			if code, err, shown := w.uninstall("--check"); code != exitDone || err != nil || w.unfinished() != "" || exists(w.dir) || exists(w.drive("V")) {
				t.Errorf("a look afterwards: %d, %v\n%s", code, err, shown)
			}
		})
	}
}

// The task of Windows can still be there when somebody has removed the rest by hand.
func TestResumeWithoutAPlan(t *testing.T) {
	w, _ := newWorldToInstall(t)
	w.state.Task, w.state.Feature = true, "EnablePending"
	w.save()
	code, err, shown := w.run("resume")
	wantError(t, err, "no installation to go on with")
	if code != exitFailed || w.saved().Task || exists(w.dir) {
		t.Errorf("%d\n%s", code, shown)
	}
}

// Somebody deletes the machine in Hyper-V Manager, or a removal is cut off right after it. The keys are still there then.
func TestContinueWithoutTheMachine(t *testing.T) {
	quick(t)
	noUbuntu(t)
	for _, wasReady := range []bool{false, true} {
		w, _ := newWorldToInstall(t)
		w.own(w.dir)
		w.state.Feature = "Enabled"
		w.save()
		if err := errors.Join(w.register(), w.markUnfinished(usualName)); err != nil {
			t.Fatal(err)
		}
		write(t, w.key(plan{Name: usualName}, windowsKey), keyOf("this"))
		if wasReady {
			write(t, w.key(plan{Name: usualName}, addressFile), "192.0.2.7")
		}
		code, err, shown := w.run("add", append([]exchange{{askedToGoOn, "1\n"}, {"Press Enter to begin again", "\n"}}, newAnswers[1:]...)...) // how the PC runs the VPS is decided
		wantError(t, err, "download is damaged")
		if code != exitFailed || exists(w.key(plan{Name: usualName}, windowsKey)) || !exists(w.planFile()) {
			t.Errorf("ready %v: %d\n%s", wasReady, code, shown)
		}
		code, err, shown = w.run("add", exchange{askedToGoOn, "1\n"}) // and now it goes on with the answers
		wantError(t, err, "download is damaged")
		if code != exitFailed || strings.Contains(shown, "Password") {
			t.Errorf("ready %v, again: %d\n%s", wasReady, code, shown)
		}
	}
}

// While Hyper-V is off, nobody can know whether the machine is there. So it is not called gone, and nothing begins again.
func TestContinueWithoutHyperV(t *testing.T) {
	w, _ := newWorldToInstall(t)
	w.own(w.dir, w.drive("V"))
	w.machine("V", usualName)
	w.save()
	if err := errors.Join(w.register(), w.markUnfinished(usualName)); err != nil {
		t.Fatal(err)
	}
	key := w.key(plan{Name: usualName}, windowsKey)
	write(t, key, keyOf("this"))
	code, err, shown := w.run("add", exchange{askedToGoOn, "1\n"}, exchange{"Press Enter to turn it on", "\n"}, exchange{"Press Enter to restart now", "\n"})
	if code != exitFailed || !errors.Is(err, errRestart) || !strings.Contains(shown, "Hyper-V is off") || strings.Contains(shown, "is gone") || strings.Contains(shown, "Password") {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	if s := w.saved(); len(s.Machines) != 1 || !s.Task || s.Feature != "EnablePending" || !exists(key) || exists(w.planFile()) {
		t.Errorf("after the restart it would not go on where it stopped: %+v", s)
	}
}

// A damaged plan is no reason to be stuck.
func TestADamagedPlanAsksAgain(t *testing.T) {
	w, _ := newWorldToInstall(t)
	w.own(w.dir)
	write(t, w.planFile(), `{"name":"vps","server"`)
	code, err, shown := w.run("add", append([]exchange{{askedToGoOn, "1\n"}}, append(newAnswers[1:], exchange{"Press Enter to restart now", "\n"})...)...)
	if code != exitFailed || !errors.Is(err, errRestart) {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	if exists(w.computerFile()) { // what began this installation did not write it down, so nobody knows how it was
		t.Error("wrote down settings that may be from setup")
	}
}

// A VPS that somebody uses never goes, whatever is left of the installation.
func TestResumeKeepsAVPSThatWasReady(t *testing.T) {
	for name, file := range map[string]string{"ready": addressFile, "finished": ""} {
		w, _ := newWorldToInstall(t)
		w.own(w.dir, w.drive("V"))
		w.state.Feature = "Enabled"
		w.machine("V", usualName)
		w.save()
		write(t, w.planFile(), `{"name":"vps","server":"home","drive":"V","rootHash":"x"}`)
		if file != "" {
			write(t, w.key(plan{Name: usualName}, file), "192.0.2.7")
		}
		code, err, _ := w.run("resume")
		wantError(t, err, "has a VPS already")
		if code != exitFailed || len(w.saved().Machines) != 1 || !exists(w.drive("V", usualName, "disk.vhdx")) || exists(w.planFile()) {
			t.Errorf("%s: %d, %+v", name, code, w.saved().Machines)
		}
	}
}

func TestRecordComputer(t *testing.T) {
	record := func(w *world, f facts) (c computer, isThere bool) {
		w.t.Helper()
		if err := errors.Join(w.prepare(), w.recordComputer(w.t.Context(), f)); err != nil {
			w.t.Fatal(err)
		}
		raw, err := os.ReadFile(w.computerFile())
		if err != nil {
			return c, false
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			w.t.Error(err)
		}
		return c, true
	}
	for feature, want := range map[string]bool{"Enabled": true, "EnablePending": true, "Disabled": false, "DisablePending": false, "": false} {
		w, _ := newWorldToInstall(t)
		w.own(w.dir)
		w.put(w.computerFile() + newFile) // a power cut, right here
		if c, isThere := record(w, facts{Feature: feature, HyperV: feature == "Enabled"}); !isThere || c != (computer{HyperVWasOn: want, PowerScheme: "balanced", SleepAfter: 1200}) {
			t.Errorf("%q: %+v, %v", feature, c, isThere)
		}
	}
	// With any of these, the settings may be ours already.
	for name, put := range map[string]func(*world){
		"the plan of an older version": func(w *world) { w.put(w.planFile()) },
		"its agent":                    func(w *world) { w.put(filepath.Join(w.agentDir(), agentKey)) },
		"its entry in Apps":            func(w *world) { setValue(w.t, w.pc.machine, appsKey, "DisplayName", product) },
		"its VPS on another drive":     func(w *world) { w.put(w.drive("V", usualName, "disk.vhdx")) },
		"a VPS for trying out":         func(w *world) { w.put(filepath.Join(w.dir, "vps-test", "disk.vhdx")) },
	} {
		w, _ := newWorldToInstall(t)
		w.own(w.dir, w.drive("V"))
		put(w)
		if c, isThere := record(w, facts{}); isThere {
			t.Errorf("%s: wrote down %+v", name, c)
		}
	}
	w, _ := newWorldToInstall(t)
	w.own(w.dir)
	write(t, w.computerFile(), "{}")
	if raw, _ := os.ReadFile(w.computerFile()); string(raw) != "{}" {
		t.Errorf("wrote again: %s", raw)
	}
	if c, _ := record(w, facts{HyperV: true}); c.HyperVWasOn {
		t.Error("wrote over what it was in the beginning")
	}
	w, _ = newWorldToInstall(t)
	w.pc.sleep.scheme = func() (string, error) { return "", errors.New("no power plan") }
	if _, isThere := record(w, facts{}); isThere {
		t.Error("wrote down what it does not know")
	}
}

// After a deletion, there is nothing to go on with, unless the plan is there.
func TestDeleteAnUnfinishedVPS(t *testing.T) {
	for _, hasPlan := range []bool{false, true} {
		w, _ := newWorldToInstall(t)
		w.own(w.dir, w.drive("V"))
		w.machine("V", usualName)
		w.save()
		write(t, w.key(plan{Name: usualName}, windowsKey), keyOf("this"))
		if err := errors.Join(w.register(), w.markUnfinished(usualName)); err != nil {
			t.Fatal(err)
		}
		if hasPlan {
			w.put(w.planFile())
		}
		w.pc.runOwn = func(string, ...string) error { return nil }
		code, err, shown := w.delete(usualName, exchange{"last VPS", "1\n"})
		if code != exitDone || err != nil || (w.unfinished() != "") != hasPlan {
			t.Errorf("%d, %v, unfinished %q\n%s", code, err, w.unfinished(), shown)
		}
	}
}

func TestProgramsAreForAFinishedInstallation(t *testing.T) {
	w, _ := newWorldToInstall(t)
	_, err, _ := w.run("programs")
	wantError(t, err, "has no key for it")
	write(t, w.planFile(), "{}")
	_, err, _ = w.run("programs")
	wantError(t, err, "The command add goes on")
	_, err, _ = w.run("service now")
	wantError(t, err, "Only Windows starts this")
	if has, _ := w.pc.machine.has(appsKey); has {
		t.Error("changed something")
	}
}

func TestStatusSaysThatItIsUnfinished(t *testing.T) {
	w, _ := newWorldToInstall(t)
	key, _, err := registry.CreateKey(w.pc.machine.key, w.pc.machine.path+appsKey, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	key.Close()
	if err := w.markUnfinished(usualName); err != nil {
		t.Fatal(err)
	}
	if text := w.status()[0].Text; !strings.Contains(text, askedToGoOn) {
		t.Error(text)
	}
}
