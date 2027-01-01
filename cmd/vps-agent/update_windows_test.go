package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/windows"

	"vps-control/internal/agent"
	"vps-control/internal/host"
	"vps-control/internal/hostupdate"
	"vps-control/internal/tunnel"
)

// The service itself is tried in cmd/vps-setup, which registers it.
func TestWithoutAnUpdater(t *testing.T) {
	u := &updater{service: "vps-control-test-that-nobody-has", folder: t.TempDir()}
	if last, isReady := u.Status(); last != nil || isReady {
		t.Errorf("%+v, %v", last, isReady)
	}
	if err := u.Start(t.Context()); !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		t.Error(err)
	}
}

func TestStatusOfTheUpdater(t *testing.T) {
	u := &updater{service: "vps-control-test-that-nobody-has", folder: t.TempDir()}
	path := filepath.Join(u.folder, hostupdate.StatusFile)
	write(t, path, `{"stage":"undone","version":"1.1.0","from":"1.0.0","error":"The installation failed","at":1767052800000}`)
	want := host.UpdateStatus{Stage: "undone", Version: "1.1.0", From: "1.0.0", Error: "The installation failed", At: 1767052800000}
	first, _ := u.Status()
	if first == nil || *first != want {
		t.Fatalf("%+v", first)
	}
	first.Stage = "changed by somebody" // each answer is a new one
	write(t, path, `{"stage":"un`)
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if last, _ := u.Status(); last == nil || *last != want {
				t.Errorf("while the file is being replaced: %+v", last)
			}
		})
	}
	all.Wait()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if last, _ := u.Status(); last != nil { // somebody has installed everything by hand
		t.Errorf("%+v", last)
	}
}

func TestReplaceWith(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, scriptFile)
	for _, content := range []string{"first", "second"} { // it makes it, and then replaces it
		if err := replaceWith(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content {
			t.Errorf("%q, %v", got, err)
		}
	}
	write(t, filepath.Join(dir, temporary+"123"), "half of a file")
	write(t, filepath.Join(dir, keyFile), "a key")
	if err := os.MkdirAll(filepath.Join(dir, temporary+"456", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	removeLeftovers(dir)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Errorf("%v, %v", entries, err)
	}
}

// An update must not ask Hyper-V, or choose limits again.
func TestSavedSettings(t *testing.T) {
	dir := t.TempDir()
	if _, err := savedSettings(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Error(err)
	}
	write(t, filepath.Join(dir, settingsFile), `{"vmName":"vps","limitCPU":3,"limitMemoryGB":5}`)
	if got, err := savedSettings(dir); err != nil || got != (agent.Settings{VMName: "vps", LimitCPU: 3, LimitMemoryGB: 5}) {
		t.Errorf("%+v, %v", got, err)
	}
	write(t, filepath.Join(dir, settingsFile), `{`)
	if _, err := savedSettings(dir); err == nil {
		t.Error("took a damaged file")
	}
}

func TestLogStaysShort(t *testing.T) {
	path := filepath.Join(t.TempDir(), logFile)
	if _, err := openLog(path); !errors.Is(err, fs.ErrNotExist) { // the installer makes it, with its rights
		t.Error(err)
	}
	for size, want := range map[int]string{3: "xxxnew", 2 << 20: "new"} {
		write(t, path, strings.Repeat("x", size))
		file, err := openLog(path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.WriteString("new")
		if err := errors.Join(err, file.Close()); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%d bytes, %v; want %d", len(got), err, len(want))
		}
	}
}

// VPS resources in the dashboard must accept what the VPS has already, also after an update of an agent that saved a lower limit.
func TestLimitsOnASmallPC(t *testing.T) {
	const script = `$request = $env:VPS_AGENT_REQUEST | ConvertFrom-Json
if ($request.action -eq 'list') { '{"result":["vps"]}' } else { '{"result":{"cpu":%d,"minGB":2,"maxGB":%d,"hostCPU":%d,"hostMemory":%d}}' }
`
	for _, tc := range []struct {
		name                        string
		threads, hostGB, cpu, vpsGB int // what the PC and the VPS have
		savedCPU, savedGB           int
		o                           options
		wantCPU, wantGB             int
	}{
		{name: "new", threads: 4, hostGB: 8, cpu: 2, vpsGB: 4, wantCPU: 2, wantGB: 4},
		{name: "a limit that was too low", threads: 4, hostGB: 8, cpu: 2, vpsGB: 4, savedCPU: 1, savedGB: 1, wantCPU: 2, wantGB: 4},
		{name: "10 GB", threads: 8, hostGB: 10, cpu: 4, vpsGB: 4, savedCPU: 4, savedGB: 2, wantCPU: 4, wantGB: 4},
		{name: "a limit that the owner chose", threads: 20, hostGB: 32, cpu: 16, vpsGB: 24, savedCPU: 3, savedGB: 5, wantCPU: 3, wantGB: 5},
		{name: "low, but enough for the VPS", threads: 20, hostGB: 32, cpu: 1, vpsGB: 2, savedCPU: 1, savedGB: 2, wantCPU: 1, wantGB: 2},
		{name: "asked for", threads: 20, hostGB: 32, cpu: 2, vpsGB: 4, savedCPU: 3, savedGB: 5, o: options{cpu: 1, memoryGB: 1}, wantCPU: 1, wantGB: 1},
		{name: "never more than the PC has", threads: 1, hostGB: 3, wantCPU: 1, wantGB: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{scriptFile: fmt.Sprintf(script, tc.cpu, tc.vpsGB, tc.threads, tc.hostGB<<30)}
			if tc.savedCPU > 0 {
				files[settingsFile] = fmt.Sprintf(`{"vmName":"vps","limitCPU":%d,"limitMemoryGB":%d}`, tc.savedCPU, tc.savedGB)
			}
			for name, text := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := chooseSettings(dir, tc.o)
			if want := (agent.Settings{VMName: "vps", LimitCPU: tc.wantCPU, LimitMemoryGB: tc.wantGB}); err != nil || got != want {
				t.Errorf("%+v, %v; want %+v", got, err, want)
			}
		})
	}
}

func TestUpdateKeepsLearnedAddresses(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyFile)
	if got := learnedAddresses(path, []byte("a key")); got != nil {
		t.Errorf("before the first installation: %q", got)
	}
	if err := os.WriteFile(path, []byte("a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := learnedAddresses(path, []byte("a key")); len(got) != 0 {
		t.Errorf("before the first connection: %q", got)
	}
	const learned = "home.example.com:51820, 192.0.2.77:51820\n"
	if err := os.WriteFile(tunnel.AddressesFile(path), []byte(learned), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := learnedAddresses(path, []byte("a key")); string(got) != learned {
		t.Errorf("an update: %q", got)
	}
	if got := learnedAddresses(path, []byte("a new key")); got != nil {
		t.Errorf("a new key: %q", got)
	}
}

// The VPS may be off during an update, and only these files know its password then.
func TestUpdateKeepsWhatTheVPSSaid(t *testing.T) {
	dir := t.TempDir()
	if got := keptLetters(dir, []byte("a key")); len(got) != 0 {
		t.Errorf("the first time: %q", got)
	}
	write(t, filepath.Join(dir, keyFile), "a key")
	if err := host.Folder(dir).SaveOwner(host.Owner{PasswordHash: "hash"}); err != nil {
		t.Fatal(err)
	}
	if got := keptLetters(dir, []byte("a key")); !strings.Contains(string(got["vps.json"]), "hash") {
		t.Errorf("an update: %q", got)
	}
	if got := keptLetters(dir, []byte("a new key")); len(got) != 0 {
		t.Errorf("another VPS: %q", got)
	}
}
