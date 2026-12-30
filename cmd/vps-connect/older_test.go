package main

import (
	"bytes"
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withCopies lets the programs of programOf answer.
func withCopies(t *testing.T) {
	t.Helper()
	settings := filepath.Join(t.TempDir(), "copy.json")
	write(t, settings, []byte("{}"), 0o600)
	t.Setenv(copyFile, settings)
}

// The launcher only knows which versions it has started itself. So this program looks at the one that is installed.
func TestAnOlderVersionDoesNotTakeThePlaceOfANewerOne(t *testing.T) {
	withCopies(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	this, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	const newKey = "new.conf"
	for _, tc := range []struct {
		name, version     string
		installed, before string // the versions. With the second one, the first one has its try
		args              string
		want              string // whose program is installed afterwards: "this", "installed" or "before"
	}{
		{"an older one", "1.1.0", "1.2.0", "", "connect", "installed"},
		{"an older one with a new key", "1.1.0", "1.2.0", "", "connect " + newKey, "installed"},
		{"with the name from before", "1.1.0", "1.2.0", "", "install", "installed"},
		{"ten is more than nine", "1.9.0", "1.10.0", "", "connect", "installed"},
		{"by somebody who wants it", "1.1.0", "1.2.0", "", "connect --older", "this"},
		{"the same one again", "1.2.0", "1.2.0", "", "connect", "this"},
		{"a newer one", "1.3.0", "1.2.0", "", "connect", "this"},
		{"one that does not answer", "1.1.0", "nothing", "", "connect", "this"},
		{"a build for development", "", "1.2.0", "", "connect", "this"},
		{"older than the one before a try", "1.1.0", "1.3.0", "1.2.0", "connect", "installed"},
		{"only older than the one in its try", "1.2.0", "1.3.0", "1.2.0", "connect", "this"},
		{"a key from our own programs", "1.1.0", "1.2.0", "", "connect " + newKey + " --keep-newer", "installed"},
		{"the same during a try", "1.1.0", "1.3.0", "1.2.0", "connect " + newKey + " --keep-newer", "before"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := inTemp(t)
			is(t, tc.version)
			programs := map[string][]byte{"this": this, "installed": programOf(t, tc.installed), "before": programOf(t, tc.before)}
			write(t, programIn(dir), programs["installed"], 0o700)
			if tc.before != "" {
				write(t, filepath.Join(dir, beforeFile), programs["before"], 0o700)
			}
			oldKey := []byte(deviceKey(t))
			write(t, filepath.Join(dir, "mac.conf"), oldKey, 0o600)
			write(t, filepath.Join(dir, currentKey), []byte("mac.conf\n"), 0o600)
			t.Chdir(t.TempDir())
			write(t, newKey, []byte(deviceKey(t)), 0o600)
			dashboardAnswers(t)
			begin, started, isStopped := system.start, "", false
			system.start = func(program, key, logFile string) error {
				started = filepath.Base(key)
				return begin(program, key, logFile)
			}
			system.stop, system.open = func() error { isStopped = true; return nil }, func() {}
			files := filesIn(dir)

			code, err := run(t.Context(), screen(t), strings.Fields(tc.args))
			hasNewKey, keeps := strings.Contains(tc.args, newKey), strings.Contains(tc.args, "--keep-newer")
			if tc.want != "this" && !keeps {
				if code != exitFailed || err == nil || !strings.Contains(err.Error(), cmp.Or(tc.before, tc.installed)) || !strings.Contains(err.Error(), tc.version) {
					t.Errorf("%d, %v", code, err)
				}
				if started != "" || isStopped || !slices.Equal(filesIn(dir), files) {
					t.Errorf("changed something: started %q, stopped %v, %v", started, isStopped, filesIn(dir))
				}
			} else if code != exitDone || err != nil || started != map[bool]string{true: newKey, false: "mac.conf"}[hasNewKey] {
				t.Errorf("%d, %v, started with %q", code, err, started)
			}
			if got, _ := os.ReadFile(programIn(dir)); !bytes.Equal(got, programs[tc.want]) {
				t.Error("the wrong program is installed")
			}
			if key, _ := os.ReadFile(filepath.Join(dir, "mac.conf")); !bytes.Equal(key, oldKey) {
				t.Error("the key is another one")
			}
		})
	}
}

// Setup starts this program without arguments, and waits for the answer.
func TestSetupHearsThatANewerVersionStays(t *testing.T) {
	withCopies(t)
	for _, has := range []string{"1.2.0", "1.0.0"} {
		dir, answer := inTemp(t), filepath.Join(t.TempDir(), staysFile)
		is(t, "1.1.0")
		write(t, programIn(dir), programOf(t, has), 0o700)
		key := filepath.Join(t.TempDir(), "windows.conf")
		write(t, key, []byte(deviceKey(t)), 0o600)
		write(t, answer, nil, 0o600)
		dashboardAnswers(t)
		system.open = func() {}
		err := installAndOpen(t.Context(), screen(t), key, firstKey, whenNewer{stays: true, tell: answer})
		if raw, _ := os.ReadFile(answer); err != nil || (string(raw) == has) != (has == "1.2.0") {
			t.Errorf("%s: %q, %v", has, raw, err)
		}
	}
}

// Setup also says how to call the key of another VPS than the main one. The one of that stays as it is.
func TestSetupNamesTheKey(t *testing.T) {
	withCopies(t)
	dir := inTemp(t)
	is(t, "1.1.0")
	main := []byte(deviceKey(t))
	write(t, filepath.Join(dir, firstKey), main, 0o600)
	folder := t.TempDir() // where setup unpacks it
	dashboardAnswers(t)
	system.open = func() {}
	for name, want := range map[string]string{"web.conf": "web.conf", "../x y.conf": "x-y.conf", "": "device-2.conf"} {
		key := []byte(deviceKey(t))
		write(t, filepath.Join(folder, "windows.conf"), key, 0o600)
		write(t, filepath.Join(folder, nameFile), []byte(name), 0o600)
		if err := installFrom(t.Context(), screen(t), folder); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(filepath.Join(dir, want))
		current, _ := os.ReadFile(filepath.Join(dir, currentKey))
		if before, _ := os.ReadFile(filepath.Join(dir, firstKey)); !bytes.Equal(got, key) || string(current) != want+"\n" || !bytes.Equal(before, main) {
			t.Errorf("%q: %q is in use, and there is %v", name, current, filesIn(dir))
		}
	}
}

// Somebody can hide the newest release at GitHub while a new version has its try.
func TestUpdateDoesNotGoBackDuringATry(t *testing.T) {
	withCopies(t)
	dir := inTemp(t)
	is(t, "1.0.0")
	write(t, programIn(dir), programOf(t, "1.4.0"), 0o700)
	before := programOf(t, "1.3.0")
	write(t, filepath.Join(dir, beforeFile), before, 0o700)
	write(t, filepath.Join(dir, firstKey), []byte(deviceKey(t)), 0o600)
	offer(t, "1.2.0", programOf(t, "1.2.0"))
	if code, err := run(t.Context(), screen(t), []string{"update"}); code != exitDone || err != nil {
		t.Errorf("%d, %v", code, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, beforeFile)); !bytes.Equal(got, before) {
		t.Error("the version from before is gone")
	}
}
