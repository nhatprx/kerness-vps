package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
	t.Setenv("FAKE_PC", `{"service":true}`)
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
	t.Setenv("FAKE_RANDOM", "1048577 1048578 1048579")
	s.machines("old 00155D010401 Off /x\n")
	if got, err := s.do(create, nil); err != nil || strings.Contains(got, "mac 00155D010401\n") || !strings.Contains(got, "mac 00155D") {
		t.Errorf("a second machine with the same MAC: %v\n%s", err, got)
	}
	s.machines("vps 00155D010401 Off /x\n")
	if got, err := s.do(create, nil); err == nil || got != "" {
		t.Errorf("replaced a machine: %v\n%s", err, got)
	}
	// Another VPS than the main one brings no address, and gets one that nobody has: 100001 and 100002 are taken.
	delete(create, "mac")
	create["name"] = "web"
	s.machines("vps 00155D010401 Running /x\nshop 00155D100001 Off /y\nblog 00155D100002 Off /z\n")
	if got, err := s.do(create, nil); err != nil || !strings.Contains(got, "\nmac 00155D100003\n") {
		t.Errorf("a second VPS: %v\n%s", err, got)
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
		got, err = s.do(request{"action": "remove", "name": "vps", "folders": []string{folder}}, nil)
		if c.isMade && (err != nil || got != "remove vps\n") || !c.isMade && (err == nil || got != "") {
			t.Errorf("%s, then remove: %v\n%s", c.command, err, got)
		}
		if raw, _ := os.ReadFile(s.vms); strings.TrimSpace(strings.ReplaceAll(string(raw), "\r", "")) != "other 1 Running /x" {
			t.Errorf("%s left behind:\n%s", c.command, raw)
		}
	}
}

// Hyper-V names what it does with a machine when Windows starts.
func TestScriptAutostart(t *testing.T) {
	s := newScripted(t)
	t.Setenv("FAKE_AUTOSTART", "StartIfRunning")
	s.machines("web 1 Off /x\nrenamed 2 Running /x\n")
	var action string
	if calls, err := s.do(request{"action": "autostart", "id": "id-2"}, &action); err != nil || action != "StartIfRunning" || calls != "" {
		t.Errorf("%s, %v, did %q", action, err, calls)
	}
	if calls, err := s.do(request{"action": "autostart", "id": "id-2", "autoStart": "Nothing"}, nil); err != nil || calls != "set Nothing  \n" {
		t.Errorf("%v, did %q", err, calls)
	}
	if calls, err := s.do(request{"action": "autostart", "id": "id-3", "autoStart": "Start"}, nil); err == nil || calls != "" {
		t.Errorf("there is no such machine: %v, did %q", err, calls)
	}
}

func TestScriptRemove(t *testing.T) {
	s := newScripted(t)
	remove := request{"action": "remove", "name": "vps", "folders": []string{`D:\VPS [1]\vps`}}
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
	if want := `register VPS Setup, replace True, run C:\Program Data\vps setup.exe resume, at logon True of ` + me + ", as " + me + " Interactive Highest, limit 00:00:00\n"; me == "" || got != want {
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
		{"an ARM processor", request{"edition": "Professional", "feature": "Disabled", "firmware": true, "user": "ME", "arm": true}, true, false, false},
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
			Arm                               bool
		}
		if _, err := s.do(request{"action": "facts"}, &got); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		want := got
		want.Edition, want.Memory, want.Threads, want.Cables = c.pc["edition"].(string), 32<<30, 20, 1
		want.Virtualization, want.HyperV, want.OtherUser = c.virtualization, c.hyperV, c.isOtherUser
		want.Arm = c.pc["arm"] != nil
		if got != want {
			t.Errorf("%s: %+v, want %+v", c.name, got, want)
		}
	}
}

// Setup finds what it made by the folder, because the owner can give a machine another name.
func TestScriptMachines(t *testing.T) {
	s := newScripted(t)
	type machine struct {
		ID, Name, State, Path string
		CPU                   int
		Memory                int64
	}
	type answer struct {
		Mine      []machine
		Strangers []string
		Others    int
	}
	list := request{"action": "machines", "folders": []string{`C:\ProgramData\VPS Control`, `X:\VPS Control`}}
	s.machines(strings.Join([]string{
		`renamed 1 Running X:\VPS Control\vps\vps`,
		`other 2 Off x:\vps control\WEB\web`,
		`third 3 Off X:\VPS Control 2\vps\vps`,
		`fourth 4 Off D:\Machines\vps`,
		`fifth 5 Saved C:\ProgramData\VPS Control\vps-test\vps-test`,
		`sixth 6 Off `,
	}, "\n"))
	t.Setenv("FAKE_DISK", `fourth X:\VPS Control\vps\disk.vhdx`)
	got, want := answer{}, answer{Mine: []machine{
		{"id-1", "renamed", "Running", `X:\VPS Control\vps\vps`, 4, 2 << 30},
		{"id-2", "other", "Off", `x:\vps control\WEB\web`, 4, 2 << 30},
		{"id-5", "fifth", "Saved", `C:\ProgramData\VPS Control\vps-test\vps-test`, 4, 2 << 30},
	}, Strangers: []string{"fourth"}, Others: 3}
	if calls, err := s.do(list, &got); err != nil || calls != "" || !reflect.DeepEqual(got, want) {
		t.Errorf("%v\n%+v, want\n%+v\n%s", err, got, want, calls)
	}
	// A folder with a similar name is no part of ours.
	t.Setenv("FAKE_DISK", `fourth X:\VPS Control 2\vps\disk.vhdx`)
	if _, err := s.do(list, &got); err != nil || len(got.Strangers) > 0 {
		t.Errorf("%v, strangers %q", err, got.Strangers)
	}
	s.fail("Get-VM", 1) // without administrator rights
	if _, err := s.do(list, &got); err == nil {
		t.Error("nobody hears that the machines cannot be seen")
	}
	t.Setenv("FAKE_PC", `{"service":false}`) // Hyper-V is off
	got = answer{}
	if _, err := s.do(list, &got); err != nil || len(got.Mine)+len(got.Strangers)+got.Others > 0 {
		t.Errorf("%v, %+v", err, got)
	}
}

func TestScriptOneMachine(t *testing.T) {
	s := newScripted(t)
	const machines = "vps 1 Running X:\\VPS Control\\vps\\vps\nvps 2 Running D:\\Machines\\vps\n" // twice the same name
	folders := []string{`X:\VPS Control`}
	s.machines(machines)
	for _, c := range []struct {
		action, id, calls string
		fails             bool
	}{
		{"stop", "id-1", "stop vps\n", false},
		{"start", "id-1", "start vps\n", false},
		{"remove", "id-2", "", true}, // of somebody else
		{"remove", "id-3", "", true},
		{"remove", "id-1", "remove vps\n", false},
		{"remove", "id-1", "", true},
	} {
		if c.action == "start" {
			s.machines(strings.Replace(machines, "Running", "Off", 1))
		}
		if got, err := s.do(request{"action": c.action, "id": c.id, "folders": folders}, nil); got != c.calls || (err != nil) != c.fails {
			t.Errorf("%s %s: %v\n%s", c.action, c.id, err, got)
		}
	}
	s.machines("vps 1 Off /x\n")
	if got, err := s.do(request{"action": "stop", "id": "id-1"}, nil); err != nil || got != "" {
		t.Errorf("stopped twice: %v\n%s", err, got)
	}
}

func TestScriptSwitches(t *testing.T) {
	s := newScripted(t)
	type answer struct{ Ours, Unsure []string }
	list := request{"action": "switches", "folders": []string{`X:\VPS Control`}}
	for _, c := range []struct {
		name, machines, old string
		want                answer
	}{
		{"alone", "", "", answer{Ours: []string{"LAN"}}},
		{"another machine uses it", "other 1 Off LAN\n", "", answer{}}, // the fake keeps the switch in the path
		{"only a VPS uses it", "vps 1 Off X:\\VPS Control\\vps\n", "", answer{Ours: []string{"LAN"}}},
		{"without a note", "", "External", answer{Ours: []string{"LAN"}, Unsure: []string{"LAN"}}},
		{"an internal one", "", "Internal", answer{Ours: []string{"LAN"}}},
	} {
		s.machines(c.machines)
		t.Setenv("FAKE_OLD", c.old)
		var got answer
		calls, err := s.do(list, &got)
		if err != nil || calls != "" || strings.Join(got.Ours, " ") != strings.Join(c.want.Ours, " ") || strings.Join(got.Unsure, " ") != strings.Join(c.want.Unsure, " ") {
			t.Errorf("%s: %v, %+v\n%s", c.name, err, got, calls)
		}
	}

	// Another VPS of ours keeps the switch. Both actions have to say so, or a deletion never gets to its end.
	network := request{"action": "network"}
	s.machines("web 1 Off X:\\VPS Control\\web\n")
	t.Setenv("FAKE_CABLED", "web")
	t.Setenv("FAKE_OLD", "")
	var kept struct{ Ours, Shared []string }
	if _, err := s.do(request{"action": "switches", "folders": []string{`X:\VPS Control\vps`}}, &kept); err != nil || len(kept.Ours) > 0 || strings.Join(kept.Shared, " ") != "LAN" {
		t.Errorf("%v, %+v", err, kept)
	}
	if calls, err := s.do(network, nil); err != nil || calls != "" {
		t.Errorf("took the network from another VPS: %v\n%s", err, calls)
	}

	// Without a way to the internet, it waits for a minute.
	s.machines("")
	for offline, want := range map[string]struct {
		sleeps  int
		adapter string
	}{"0": {0, ""}, "3": {3, ""}, "21": {20, "Cable Up"}} {
		t.Setenv("FAKE_OFFLINE", offline)
		var adapter string
		calls, err := s.do(network, &adapter)
		if err != nil || !strings.HasPrefix(calls, "remove switch LAN\n") || strings.Count(calls, "sleep 3\n") != want.sleeps || adapter != want.adapter {
			t.Errorf("offline %s times: %v, %q\n%s", offline, err, adapter, calls)
		}
	}
	t.Setenv("FAKE_PC", `{"service":false}`)
	var got answer
	if _, err := s.do(list, &got); err != nil || len(got.Ours)+len(got.Unsure) > 0 {
		t.Errorf("without Hyper-V: %v, %+v", err, got)
	}
	if calls, err := s.do(network, nil); err != nil || calls != "" {
		t.Errorf("without Hyper-V: %v\n%s", err, calls)
	}
}

func TestScriptRemovesWhatIsPartOfWindows(t *testing.T) {
	s := newScripted(t)
	const ours, similar = `C:\Users\me\AppData\Roaming\VPS Control\vps-connect.exe`, `C:\Tools\vps-connect.exe`
	t.Setenv("FAKE_RULES", ";"+ours+";"+similar+";"+strings.ToUpper(ours))
	var programs []string
	if calls, err := s.do(request{"action": "firewall"}, &programs); err != nil || calls != "" ||
		strings.Join(programs, "|") != strings.Join([]string{`C:\Windows\System32\svchost.exe`, ours, similar, strings.ToUpper(ours)}, "|") {
		t.Errorf("%v, %q\n%s", err, programs, calls)
	}
	unblock := request{"action": "unblock", "programs": []string{ours}}
	if got, err := s.do(unblock, nil); err != nil || got != "remove rule for "+ours+"\nremove rule for "+strings.ToUpper(ours)+"\n" {
		t.Errorf("%v\n%s", err, got)
	}
	s.fail("Remove-NetFirewallRule", 1)
	if _, err := s.do(unblock, nil); err == nil {
		t.Error("nobody hears that a rule is still there")
	}

	for task, want := range map[string]bool{"": false, "yes": true} {
		t.Setenv("FAKE_TASK", task)
		var got bool
		if calls, err := s.do(request{"action": "task"}, &got); err != nil || got != want || calls != "" {
			t.Errorf("a task %q: %v, %v\n%s", task, got, err, calls)
		}
	}

	var restart bool
	if got, err := s.do(request{"action": "disable"}, &restart); err != nil || !restart || got != "disable Microsoft-Hyper-V-All, without restart True\n" {
		t.Errorf("disable: %v, %v\n%s", restart, err, got)
	}
}
