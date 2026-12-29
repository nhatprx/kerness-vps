package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"vps-control/internal/agent"
	"vps-control/internal/fakewindows"
)

type request map[string]any

// scripted runs setup.ps1 against testdata/Hyper-V.
type scripted struct {
	t                  *testing.T
	powerShell, script string
	calls, vms         string // files
}

func newScripted(t *testing.T) scripted {
	t.Helper()
	dir := t.TempDir()
	s := scripted{t: t, calls: filepath.Join(dir, "calls"), vms: filepath.Join(dir, "vms")}
	s.powerShell, s.script = fakewindows.Script(t, "setup.ps1", "testdata/Hyper-V/Hyper-V.psm1")
	t.Setenv("FAKE_CALLS", s.calls)
	t.Setenv("FAKE_VMS", s.vms)
	t.Setenv("SystemDrive", "C:")
	s.machines("")
	return s
}

// machines says which ones there are, as the fake describes.
func (s scripted) machines(lines string) {
	s.t.Helper()
	if err := os.WriteFile(s.vms, []byte(lines), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// fail makes a command of Windows fail this many times.
func (s scripted) fail(command string, times int) {
	s.t.Helper()
	s.t.Setenv("FAKE_FAIL", command)
	s.t.Setenv("FAKE_FAILURES", fmt.Sprint(times))
}

func (s scripted) do(r request, into any) (calls string, err error) {
	s.t.Helper()
	if err := os.WriteFile(s.calls, nil, 0o600); err != nil {
		s.t.Fatal(err)
	}
	err = agent.RunScript(s.t.Context(), s.powerShell, s.script, r, into)
	raw, _ := os.ReadFile(s.calls)
	return string(raw), err
}

func createRequest(folder string) request {
	return request{"action": "create", "name": "vps", "folder": folder, "image": "u.vhd", "cd": "setup.iso", "pipe": `\\.\pipe\x`,
		"mac": "00155D010401", "cpu": 16, "minGB": 2, "startupGB": 4, "maxGB": 24, "diskGB": 300, "autoStart": "Start"}
}

func TestScriptCreate(t *testing.T) {
	s := newScripted(t)
	create := createRequest(t.TempDir())
	s.machines("other 00155D999999 Running /x\n")
	got, err := s.do(create, nil)
	if want := `convert u.vhd Dynamic
resize 300
new vps generation 2 memory 4 on Standardswitch
cpu 16
memory 2 to 24
set Start ShutDown Disabled
firmware On MicrosoftUEFICertificateAuthority 
mac 00155D010401
cd setup.iso
firmware   the-disk
com1 \\.\pipe\x
`; err != nil || got != want {
		t.Errorf("%v\n%s", err, got)
	}
	s.machines("old 00155D010401 Off /x\n")
	if got, err := s.do(create, nil); err != nil || strings.Contains(got, "mac 00155D010401\n") || !strings.Contains(got, "mac 00155D") {
		t.Errorf("a second machine with the same MAC: %v\n%s", err, got)
	}
	s.machines("vps 00155D010401 Off /x\n")
	if got, err := s.do(create, nil); err == nil || got != "" {
		t.Errorf("replaced a machine: %v\n%s", err, got)
	}
}

// What the installer does when it cannot make a virtual machine: it stops at once, and takes away what is there.
func TestScriptCreateFails(t *testing.T) {
	s := newScripted(t)
	folder := t.TempDir()
	for _, c := range []struct {
		command, last string // the call that was the last one
		isMade        bool
	}{
		{"Convert-VHD", "convert", false},
		{"Resize-VHD", "resize", false},
		{"New-VM", "new", false},
		{"Set-VMProcessor", "cpu", true},
		{"Set-VMMemory", "memory", true},
		{"Set-VM", "set", true},
		{"Set-VMFirmware", "firmware", true},
		{"Set-VMNetworkAdapter", "mac", true},
		{"Add-VMDvdDrive", "cd", true},
		{"Set-VMComPort", "com1", true},
	} {
		s.machines("other 1 Running /x\n")
		s.fail(c.command, 1)
		got, err := s.do(createRequest(folder), nil)
		lines := strings.Split(strings.TrimSpace(got), "\n")
		if err == nil || !strings.Contains(err.Error(), "broken: "+c.command) || !strings.HasPrefix(lines[len(lines)-1], c.last+" ") {
			t.Errorf("%s: %v\n%s", c.command, err, got)
		}
		s.fail("", 0)
		got, err = s.do(request{"action": "remove", "name": "vps", "folder": folder}, nil)
		if c.isMade && (err != nil || got != "remove vps\n") || !c.isMade && (err == nil || got != "") {
			t.Errorf("%s, then remove: %v\n%s", c.command, err, got)
		}
		if raw, _ := os.ReadFile(s.vms); strings.TrimSpace(strings.ReplaceAll(string(raw), "\r", "")) != "other 1 Running /x" {
			t.Errorf("%s left behind:\n%s", c.command, raw)
		}
	}
}

func TestScriptRemove(t *testing.T) {
	s := newScripted(t)
	remove := request{"action": "remove", "name": "vps", "folder": `D:\VPS [1]\vps`}
	for _, c := range []struct{ name, machines, calls string }{
		{"running", `vps 1 Running D:\VPS [1]\vps\vps`, "off vps\nremove vps\n"},
		{"off", `vps 1 Off D:\VPS [1]\vps\vps`, "remove vps\n"},
		{"saved", `vps 1 Saved D:\VPS [1]\vps\vps`, "remove vps\n"},
		{"other spelling", `VPS 1 Off d:\vps [1]\VPS`, "remove VPS\n"},
	} {
		s.machines("vps-test 2 Running D:\\VPS [1]\\vps-test\\vps-test\n" + c.machines + "\n")
		if got, err := s.do(remove, nil); err != nil || got != c.calls {
			t.Errorf("%s: %v\n%s", c.name, err, got)
		}
	}
	if got, err := s.do(request{"action": "remove", "name": "vps-test"}, nil); err == nil || got != "" {
		t.Errorf("without a folder: %v\n%s", err, got)
	}
	for _, c := range []struct{ name, machines, fail, calls string }{
		{"of somebody else", `vps 1 Running D:\Machines\vps`, "", ""},
		{"in a folder with a similar name", `vps 1 Running D:\VPS [1]\vps-test\vps`, "", ""},
		{"in a folder that only a pattern matches", `vps 1 Running D:\VPS 1\vps\vps`, "", ""},
		{"in no known folder", `vps 1 Running `, "", ""},
		{"gone already", ``, "", ""},
		{"two of them", "vps 1 Off D:\\VPS [1]\\vps\\vps\nvps 2 Off D:\\VPS [1]\\vps\\vps", "", ""},
		{"does not stop", `vps 1 Running D:\VPS [1]\vps\vps`, "Stop-VM", "off vps\n"},
		{"cannot be removed", `vps 1 Off D:\VPS [1]\vps\vps`, "Remove-VM", "remove vps\n"},
	} {
		s.machines(c.machines + "\n")
		s.fail(c.fail, 1)
		if got, err := s.do(remove, nil); err == nil || got != c.calls {
			t.Errorf("%s: %v\n%s", c.name, err, got)
		}
	}
}

func TestScriptNetwork(t *testing.T) {
	s := newScripted(t)
	network := request{"action": "network"}
	if got, err := s.do(network, nil); err != nil || got != "remove switch LAN\n" {
		t.Errorf("%v\n%s", err, got)
	}
	s.machines("one 1 Running Mine\nother 1 Off LAN\n") // the fake keeps the switch in the path
	if got, err := s.do(network, nil); err != nil || got != "" {
		t.Errorf("took the network from another machine: %v\n%s", err, got)
	}
	s.machines("one 1 Running Mine\n")
	s.fail("Remove-VMSwitch", 1)
	if _, err := s.do(network, nil); err == nil {
		t.Error("nobody hears that the switch is still there")
	}
}

func TestScriptMachine(t *testing.T) {
	s := newScripted(t)
	s.machines("vps 1 Off /x\n")
	for name, want := range map[string]bool{"vps": true, "v*": false, "vp": false} {
		var exists bool
		if _, err := s.do(request{"action": "exists", "name": name}, &exists); err != nil || exists != want {
			t.Errorf("%s: %v, %v", name, exists, err)
		}
	}
	start, eject := request{"action": "start", "name": "vps"}, request{"action": "eject", "name": "vps"}
	if got, err := s.do(start, nil); err != nil || got != "start vps\n" {
		t.Errorf("start: %v\n%s", err, got)
	}
	s.machines("vps 1 Saved /x\n")
	if got, err := s.do(start, nil); err != nil || got != "start vps\n" {
		t.Errorf("start after somebody saved it: %v\n%s", err, got)
	}
	s.machines("vps 1 Running /x\n")
	if got, err := s.do(start, nil); err != nil || got != "" {
		t.Errorf("started twice: %v\n%s", err, got)
	}
	if _, err := s.do(request{"action": "start", "name": "*"}, nil); err == nil {
		t.Error("a pattern matched")
	}

	// Things that work after a while.
	const wait = "sleep 3\n"
	s.fail("Remove-VMDvdDrive", 2)
	if got, err := s.do(eject, nil); err != nil || got != strings.Repeat("eject the CD of vps\n"+wait, 2)+"eject the CD of vps\n" {
		t.Errorf("eject: %v\n%s", err, got)
	}
	s.fail("Remove-VMDvdDrive", 10)
	if got, err := s.do(eject, nil); err == nil || strings.Count(got, wait) != 9 {
		t.Errorf("eject: %v\n%s", err, got)
	}
	s.fail("Get-VM", 39)
	if got, err := s.do(request{"action": "ready"}, nil); err != nil || got != strings.Repeat(wait, 39) {
		t.Errorf("ready: %v\n%s", err, got)
	}
	s.fail("Get-VM", 40)
	if _, err := s.do(request{"action": "ready"}, nil); err == nil {
		t.Error("ready without Hyper-V")
	}

	s.fail("", 0)
	for _, action := range []string{"", "Remove", "status"} {
		if got, err := s.do(request{"action": action, "name": "vps", "folder": "/x"}, nil); err == nil || !strings.Contains(err.Error(), "unknown action") || got != "" {
			t.Errorf("%q: %v\n%s", action, err, got)
		}
	}
}

func TestScriptWindows(t *testing.T) {
	s := newScripted(t)
	var drives []struct {
		Letter, Label, Kind string
		Free, Size          int64
		IsSystem            bool
	}
	if _, err := s.do(request{"action": "drives"}, &drives); err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprint(drives), "[{C Windows SSD 100 500 true} {D Dữ liệu HDD 900 1000 false} {F Pool  70 80 false}]"; got != want {
		t.Errorf("drives %s, want %s", got, want)
	}

	enable := request{"action": "enable"}
	var restart bool
	if got, err := s.do(enable, &restart); err != nil || !restart || got != "enable Microsoft-Hyper-V-All all True, without restart True\n" {
		t.Errorf("enable: %v, %v\n%s", restart, err, got)
	}
	s.fail("Enable-WindowsOptionalFeature", 1)
	if _, err := s.do(enable, nil); err == nil {
		t.Error("nobody hears that Hyper-V is still off")
	}

	awake := request{"action": "awake"}
	const powercfg = "powercfg /change standby-timeout-ac 0\npowercfg /change hibernate-timeout-ac 0\n"
	if got, err := s.do(awake, nil); err != nil || got != powercfg {
		t.Errorf("awake: %v\n%s", err, got)
	}
	for _, setting := range []string{"standby-timeout-ac", "hibernate-timeout-ac"} {
		s.fail("powercfg /change "+setting+" 0", 1)
		if _, err := s.do(awake, nil); err == nil || !strings.Contains(err.Error(), setting+" (code 1)") {
			t.Errorf("awake: %v", err)
		}
	}

	forget := request{"action": "forget"}
	if got, err := s.do(forget, nil); err != nil || got != "" {
		t.Errorf("forget nothing: %v\n%s", err, got)
	}
	t.Setenv("FAKE_TASK", "yes")
	if got, err := s.do(forget, nil); err != nil || got != "unregister task VPS Setup\n" {
		t.Errorf("forget: %v\n%s", err, got)
	}
	s.fail("Unregister-ScheduledTask", 1)
	if _, err := s.do(forget, nil); err == nil {
		t.Error("nobody hears that setup still starts with Windows")
	}
}

// These ask Windows itself who the user is.
func TestScriptUser(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("needs Windows")
	}
	s := newScripted(t)
	resume := request{"action": "resume", "program": `C:\Program Data\vps setup.exe`}
	got, err := s.do(resume, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, me, _ := strings.Cut(strings.TrimSpace(got), " as ")
	me, _, _ = strings.Cut(me, " Interactive")
	if want := `register VPS Setup, replace True, run C:\Program Data\vps setup.exe -resume, at logon True of ` + me + ", as " + me + " Interactive Highest, limit 00:00:00\n"; me == "" || got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	s.fail("Register-ScheduledTask", 1)
	if _, err := s.do(resume, nil); err == nil {
		t.Error("nobody hears that setup does not go on after the restart")
	}

	for _, c := range []struct {
		name                                string
		pc                                  request
		virtualization, hyperV, isOtherUser bool
	}{
		{"ready", request{"edition": "Professional", "feature": "Enabled", "service": true, "hypervisor": true, "user": "ME"}, true, true, false},
		{"without Hyper-V", request{"edition": "Professional", "feature": "Disabled", "firmware": true, "user": "ME"}, true, false, false},
		{"switched off in the BIOS", request{"edition": "Professional", "feature": "Disabled", "user": "ME"}, false, false, false},
		{"switched off later", request{"edition": "Professional", "feature": "Enabled", "service": true, "firmware": true, "user": "ME"}, false, true, false},
		{"before the restart", request{"edition": "Professional", "feature": "EnablePending", "firmware": true, "user": "ME"}, true, false, false},
		{"Windows Home", request{"edition": "Core", "firmware": true, "user": "ME"}, true, false, false},
		{"another user", request{"edition": "Professional", "feature": "Disabled", "firmware": true, "user": `PC\guest`}, true, false, true},
		{"a remote session", request{"edition": "Professional", "feature": "Disabled", "firmware": true, "user": ""}, true, false, false},
	} {
		raw, err := json.Marshal(c.pc)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("FAKE_PC", string(raw))
		var got struct {
			Edition                           string
			Memory                            int64
			Threads, Cables                   int
			Virtualization, HyperV, OtherUser bool
		}
		if _, err := s.do(request{"action": "facts"}, &got); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		want := got
		want.Edition, want.Memory, want.Threads, want.Cables = c.pc["edition"].(string), 32<<30, 20, 1
		want.Virtualization, want.HyperV, want.OtherUser = c.virtualization, c.hyperV, c.isOtherUser
		if got != want {
			t.Errorf("%s: %+v, want %+v", c.name, got, want)
		}
	}
}
