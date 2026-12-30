//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"vps-control/internal/agent"
	"vps-control/internal/host"
	"vps-control/internal/release"
	"vps-control/internal/tunnel"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// key is for a VPS that nobody can reach.
func key(t *testing.T) string {
	t.Helper()
	state, err := tunnel.LoadState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SetEndpoint("vps.invalid"); err != nil {
		t.Fatal(err)
	}
	file, err := state.AddAgent()
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestOptions(t *testing.T) {
	got, err := readOptions(strings.Fields("-no-wait -vm vps -max-cpu 4 -max-memory 16"))
	if want := (options{vm: "vps", cpu: 4, memoryGB: 16, noWait: true}); err != nil || got != want {
		t.Errorf("%+v, %v", got, err)
	}
	if got, err := readOptions(strings.Fields("-no-wait -uninstall")); err != nil || !got.uninstall {
		t.Errorf("%+v, %v", got, err)
	}
	if got, err := readOptions(strings.Fields("-no-wait -vm vps -update")); err != nil || got != (options{vm: "vps", noWait: true, update: true}) { // from cmd/vps-setup
		t.Errorf("%+v, %v", got, err)
	}
	if got, err := readOptions([]string{"-older"}); err != nil || got != (options{older: true}) {
		t.Errorf("%+v, %v", got, err)
	}
	for _, args := range []string{"uninstall", "-max-cpu many", "-vm vps extra"} {
		if _, err := readOptions(strings.Fields(args)); err == nil {
			t.Errorf("%s: no error", args)
		}
	}
}

// Somebody opens an old download by hand.
func TestAnOlderAgentDoesNotReplaceANewerOne(t *testing.T) {
	before := release.Version
	t.Cleanup(func() { release.Version = before })
	release.Version = "1.9.0"
	installed := filepath.Join(t.TempDir(), "vps-agent.cmd")
	if err := mayReplace(installed); err != nil {
		t.Errorf("the first time: %v", err)
	}
	for has, isRefused := range map[string]bool{"1.10.0": true, "1.9.0": false, "1.8.0": false, "broken": false} {
		write(t, installed, "@echo "+has+"\r\n")
		err := mayReplace(installed)
		if (err != nil) != isRefused || isRefused && !(strings.Contains(err.Error(), has) && strings.Contains(err.Error(), "1.9.0")) {
			t.Errorf("%s: %v", has, err)
		}
	}
}

func TestIsInstalled(t *testing.T) {
	const dir = `C:\Program Files\VPS Agent`
	for self, want := range map[string]bool{`C:\Program Files\VPS Agent\vps-agent.exe`: true, `c:\program files\vps agent\VPS-AGENT.EXE`: true,
		`C:\Program Files\VPS Agent\new\vps-agent.exe`: false, `C:\Users\x\Downloads\vps-agent.exe`: false} {
		if isInstalled(self, dir) != want {
			t.Errorf("%s: %v", self, !want)
		}
	}
}

func TestReadKey(t *testing.T) {
	dir := t.TempDir()
	next, installed := filepath.Join(dir, "new.conf"), filepath.Join(dir, "installed.conf")
	if _, err := readKey(next, installed); err == nil || !strings.Contains(err.Error(), "There is no file") {
		t.Error(err)
	}
	old, fresh := key(t), key(t)
	write(t, installed, old)
	if got, err := readKey(next, installed); err != nil || string(got) != old {
		t.Errorf("an update: %q, %v", got, err)
	}
	write(t, next, fresh)
	if got, err := readKey(next, installed); err != nil || string(got) != fresh {
		t.Errorf("a new key: %q, %v", got, err)
	}
	write(t, next, "damaged") // the old one would be a surprise
	if _, err := readKey(next, installed); err == nil {
		t.Error("took a damaged key")
	}
}

// fakeScript stands for hyperv.ps1. The computer has 32 GB of memory and 20 threads.
const fakeScript = `$request = $env:VPS_AGENT_REQUEST | ConvertFrom-Json
if ($request.action -eq 'list') { '{"result":@NAMES@}' }
elseif ($request.action -eq 'status' -and $request.vmName) { '{"result":{"hostCPU":20,"hostMemory":34212929536,"state":"Running"}}' }
else { '{"error":"unexpected"}' }
`

func TestChooseSettings(t *testing.T) {
	const saved = `{"vmName":"vps","limitCPU":3,"limitMemoryGB":5}`
	for _, tc := range []struct {
		name, vms, saved string
		o                options
		want             agent.Settings
		err              string
	}{
		{name: "the only one", vms: `["vps"]`, want: agent.Settings{VMName: "vps", LimitCPU: 16, LimitMemoryGB: 24}},
		{name: "an update keeps the limits", vms: `["other","vps"]`, saved: saved, want: agent.Settings{VMName: "vps", LimitCPU: 3, LimitMemoryGB: 5}},
		{name: "a new limit", vms: `["vps"]`, saved: saved, o: options{cpu: 20}, want: agent.Settings{VMName: "vps", LimitCPU: 20, LimitMemoryGB: 5}},
		{name: "another machine", vms: `["other","vps"]`, saved: saved, o: options{vm: "other"}, want: agent.Settings{VMName: "other", LimitCPU: 3, LimitMemoryGB: 5}},
		{name: "several", vms: `["other","vps"]`, err: "-vm NAME. Hyper-V has these: other, vps"},
		{name: "a wrong name", vms: `["vps"]`, o: options{vm: "vsp"}, err: "-vm NAME"},
		{name: "never another one by itself", vms: `["other"]`, saved: saved, err: "-vm NAME"},
		{name: "too much", vms: `["vps"]`, o: options{memoryGB: 33}, err: "from 1 to 32"},
		{name: "below zero", vms: `["vps"]`, o: options{cpu: -1}, err: "from 1 to 20"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			write(t, filepath.Join(dir, scriptFile), strings.Replace(fakeScript, "@NAMES@", tc.vms, 1))
			if tc.saved != "" {
				write(t, filepath.Join(dir, settingsFile), tc.saved)
			}
			got, err := chooseSettings(dir, tc.o)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("%v, want %q", err, tc.err)
				}
			} else if err != nil || got != tc.want {
				t.Errorf("%+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := load(dir); err == nil {
		t.Error("nothing is there")
	}
	write(t, filepath.Join(dir, settingsFile), `{"vmName":"vps","limitCPU":3,"limitMemoryGB":5}`)
	if _, _, err := load(dir); err == nil {
		t.Error("there is no key")
	}
	write(t, filepath.Join(dir, keyFile), key(t))
	settings, file, err := load(dir)
	if err != nil || file == nil || settings != (agent.Settings{VMName: "vps", LimitCPU: 3, LimitMemoryGB: 5}) {
		t.Errorf("%+v, %v", settings, err)
	}
}

func TestWritePrivate(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), keyFile)
	write(t, path, "before")
	if err := writePrivate(path, []byte("secret"), user.User.Sid, "FA"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "secret" {
		t.Errorf("%q, %v", got, err)
	}
	security, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	// Windows writes some accounts in another way, such as LA for its own Administrator, so want goes through it too.
	want, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	if got := security.String(); strings.Replace(got, "D:PAI", "D:P", 1) != want.String() {
		t.Errorf("who may use it: %s, want %s", got, want)
	}

	shared := filepath.Join(t.TempDir(), "now.json")
	if err := writeFor(shared, nil, everybodyReads+allow("FRFW", user.User.Sid)); err != nil {
		t.Fatal(err)
	}
	if security, err = windows.GetNamedSecurityInfo(shared, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION); err != nil || !strings.Contains(security.String(), "(A;;FR;;;BU)") {
		t.Errorf("not everybody may read it: %s, %v", security, err)
	}
	if err := host.SaveNow(shared, host.Now{Name: "vps"}); err != nil || host.ReadNow(shared).Name != "vps" {
		t.Errorf("the service cannot write it: %v", err)
	}

	// Writing the same key again would only risk it.
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(path, []byte("secret"), user.User.Sid, "FA"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(old) {
		t.Errorf("written again: %v", err)
	}
}

func TestWaitForConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), logFile)
	if err := waitForConnection(path, agent.ConnectedLog); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	write(t, path, "2026/12/30 Could not connect\n")
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = os.WriteFile(path, []byte("2026/12/30 "+agent.ConnectedLog+", and more\n"), 0o600)
	}()
	if err := waitForConnection(path, agent.ConnectedLog); err != nil {
		t.Error(err)
	}
}

type noSensors struct{}

func (noSensors) Read() (host.Machine, error) { return host.Machine{}, nil }

// Windows ends a service that does not answer.
func TestServiceStops(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyFile)
	write(t, path, key(t))
	file, err := tunnel.OpenKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, how := range []svc.Cmd{svc.Stop, svc.Shutdown} {
		requests, status := make(chan svc.ChangeRequest), make(chan svc.Status)
		ended := make(chan uint32, 1)
		go func() {
			_, code := service{agents{{agent.New(agent.Settings{}, agent.HyperV{}, noSensors{}), file}}}.Execute(nil, requests, status)
			ended <- code
		}()
		next := func(want svc.State) {
			t.Helper()
			select {
			case got := <-status:
				if got.State != want {
					t.Fatalf("state %d, want %d", got.State, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("no state %d", want)
			}
		}
		next(svc.Running)
		requests <- svc.ChangeRequest{Cmd: svc.Interrogate, CurrentStatus: svc.Status{State: svc.Running}}
		next(svc.Running)
		requests <- svc.ChangeRequest{Cmd: how}
		next(svc.StopPending)
		select {
		case code := <-ended:
			if code != 0 {
				t.Errorf("code %d", code)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("it does not stop")
		}
	}
}

func TestSensors(t *testing.T) {
	s := newSensors()
	for range 2 {
		m, err := s.Read()
		if err != nil {
			t.Fatal(err)
		}
		if m.CPU < 0 || m.CPU > 100 || m.MemTotal == 0 || m.MemUsed > m.MemTotal || len(m.Disks) == 0 {
			t.Errorf("%+v", m)
		}
		for _, d := range m.Disks {
			if d.Used > d.Total {
				t.Errorf("%+v", d)
			}
		}
	}
}
