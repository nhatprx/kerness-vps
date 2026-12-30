package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"vps-control/internal/elevate"
	"vps-control/internal/fakewindows"
	"vps-control/internal/temperature"
)

// fakeState names a file with the parts of Windows that setup.ps1 looks at and changes. The real script is tested in
// internal/setup, and here in TestUninstallWithTheRealScript.
const fakeState = "FAKE_STATE_OF_WINDOWS"

type windowsState struct {
	Task      bool
	Rules     []string
	HasSwitch bool
	Machines  []fakeMachine
	Feature   string
	Fails     string // an action
}

type fakeMachine struct{ ID, Name, State, Path, Disk, Auto string }

func answerFrom(file string, r request) string {
	var s windowsState
	raw, err := os.ReadFile(file)
	if err := errors.Join(err, json.Unmarshal(raw, &s)); err != nil {
		return `{"error":"no state"}`
	}
	if s.Fails == r.Action {
		return broken
	}
	isOurs := func(path string) bool {
		return slices.ContainsFunc(r.Folders, func(folder string) bool {
			return strings.HasPrefix(strings.ToLower(path)+`\`, strings.ToLower(folder)+`\`)
		})
	}
	var result any
	switch r.Action {
	case "facts":
		result = map[string]any{"feature": s.Feature, "edition": "Professional", "memory": 32 * int64(gigabyte), "threads": 20, "virtualization": true, "hyperV": s.Feature == "Enabled", "cables": 1}
	case "drives":
		result = []any{map[string]any{"letter": "C", "kind": "SSD", "free": 20 * int64(gigabyte), "size": 99 * int64(gigabyte), "isSystem": true},
			map[string]any{"letter": "V", "kind": "SSD", "free": 100 * int64(gigabyte), "size": 100 * int64(gigabyte)}}
	case "enable":
		s.Feature = "EnablePending"
	case "resume":
		s.Task = true
	case "ready", "start", "eject", "awake":
	case "join":
		result = ""
	case "create":
		s.Machines = append(s.Machines, fakeMachine{ID: "id-" + r.Name, Name: r.Name, State: "Off", Path: filepath.Join(r.Folder, r.Name)})
		if err := os.WriteFile(filepath.Join(r.Folder, "disk.vhdx"), []byte("x"), 0o600); err != nil {
			return `{"error":"no disk"}`
		}
	case "autostart":
		i := slices.IndexFunc(s.Machines, func(m fakeMachine) bool { return m.ID == r.ID })
		if i < 0 {
			return `{"error":"no such machine"}`
		}
		if r.AutoStart == "" {
			result = s.Machines[i].Auto
		} else {
			s.Machines[i].Auto = r.AutoStart
		}
	case "shared":
		result = false
	case "exists":
		result = slices.ContainsFunc(s.Machines, func(m fakeMachine) bool { return m.Name == r.Name })
	case "task":
		result = s.Task
	case "forget":
		s.Task = false
	case "firewall":
		result = s.Rules
	case "unblock":
		s.Rules = slices.DeleteFunc(s.Rules, func(rule string) bool { return slices.Contains(r.Programs, rule) })
	case "switches":
		result = map[string]any{}
		if s.HasSwitch {
			result = map[string]any{"ours": []string{"LAN"}}
		}
	case "network":
		s.HasSwitch = false
	case "disable":
		s.Feature = "DisablePending"
	case "machines":
		mine, strangers, others := []any{}, []string{}, 0
		for _, m := range s.Machines {
			if isOurs(m.Path) {
				mine = append(mine, map[string]any{"id": m.ID, "name": m.Name, "state": m.State, "path": m.Path, "cpu": 4, "memory": 2 << 30})
				continue
			}
			others++
			if isOurs(m.Disk) {
				strangers = append(strangers, m.Name)
			}
		}
		result = map[string]any{"mine": mine, "strangers": strangers, "others": others}
	case "remove":
		i := slices.IndexFunc(s.Machines, func(m fakeMachine) bool {
			return m.ID == r.ID && m.Name != r.Name && isOurs(m.Path) || r.ID == "" && m.Name == r.Name && isOurs(m.Path)
		})
		if i < 0 {
			return `{"error":"not ours"}`
		}
		s.Machines = slices.Delete(s.Machines, i, i+1)
	default:
		return `{"error":"not expected: ` + r.Action + `"}`
	}
	after, err1 := json.Marshal(s)
	answer, err2 := json.Marshal(map[string]any{"result": result})
	if err := errors.Join(err1, err2, os.WriteFile(file, after, 0o600)); err != nil {
		return `{"error":"no answer"}`
	}
	return string(answer)
}

// noDashboard is for the many tests in which nobody types the password.
type noDashboard struct{}

func (noDashboard) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("not expected")
}

const mySID, otherSID = "S-1-5-21-1-2-3-1001", "S-1-5-21-1-2-3-1002"

// installerIn has a computer of its own: drives, people and registry are below dir and a key for this test. A service, the
// groups and the list for the next restart are only variables. So nothing here reads or changes the real ones.
func installerIn(t *testing.T, dir string) installer {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf(`Software\vps-control-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() { deleteKey(path) })
	drives := filepath.Join(dir, "drives")
	p := pc{
		self: filepath.Join(dir, "download.exe"), sid: mySID, programFiles: filepath.Join(drives, "C", "Program Files"), temp: t.TempDir(), profiles: filepath.Join(drives, "C", "Windows", "ServiceProfiles"),
		machine: hive{registry.CURRENT_USER, path + `\machine\`}, users: hive{registry.CURRENT_USER, path + `\users\`},
		isElevated:  func() bool { return true },
		root:        func(letter string) string { return filepath.Join(drives, letter) },
		privateDir:  func(path, _ string) error { return os.MkdirAll(path, 0o700) },
		ownDir:      func(path string) error { return os.MkdirAll(path, 0o700) },
		letGo:       func() {},
		isOurs:      statIsOurs,
		service:     func(string) (string, error) { return "", nil },
		isInGroups:  func() (bool, error) { return false, nil },
		runOwn:      func(string, ...string) error { return errors.New("not expected") },
		hasOwn:      func(string) bool { return true },
		profileGoes: func() (bool, error) { return false, nil },
		connectTo:   func(context.Context, string) (connection, error) { return connection{noDashboard{}, func() {}}, nil },
		openProgram: func(string) error { return errors.New("not expected") },
		openConnect: openConnect, follow: follow,
		restart: func() error { return errors.New("not expected") },

		programsForVPS: func() (map[string][]byte, error) { return map[string][]byte{"install.sh": []byte("x")}, nil },

		agentProgram:    func(string) (string, error) { return "", errors.New("not expected") },
		restartAgent:    func(context.Context) error { return errors.New("not expected") },
		registerUpdater: func(string) error { return errors.New("not expected") },
		removeUpdater:   func() error { return nil },
		reader: readerParts{
			register: func(string) error { return errors.New("not expected") },
			remove:   func() error { return nil },
			restart:  func(context.Context) error { return errors.New("not expected") },
			run:      func(context.Context, string, ...string) (int, error) { return 0, errors.New("not expected") },
			get:      func(context.Context, download) ([]byte, error) { return nil, errors.New("not expected") },
			isSigned: func(string) error { return errors.New("not expected") },
			board:    temperature.Board{Root: registry.CURRENT_USER, Path: path + `\temperature`},
			firstIn:  time.Second,
		},

		ownFile:      func(name string) ([]byte, error) { return []byte(name), nil },
		tellPrograms: func() {},
	}
	p.isPresent = func(letter string) bool { return exists(p.root(letter)) }
	p.people = func() ([]person, error) { return peopleIn(p.machine) }
	var later []string
	p.atRestart = func(file string) error { later = append(later, file); return nil }
	p.goesAtRestart = func(file string) (bool, error) { return slices.Contains(later, file), nil }
	p.sleep = sleepSettings{
		scheme: func() (string, error) { return "balanced", nil },
		read:   func(string, setting) (uint32, error) { return 900, nil },
		write:  func(string, setting, uint32) error { return errors.New("not expected") },
	}
	me, other := filepath.Join(dir, "Users", "me [1]"), filepath.Join(dir, "Users", "other")
	for sid, folder := range map[string]string{mySID: me, otherSID: other, "S-1-5-18": filepath.Join(dir, "system")} {
		if err := os.MkdirAll(filepath.Join(folder, "AppData", "Local", "Temp"), 0o700); err != nil {
			t.Fatal(err)
		}
		setValue(t, p.machine, profileList+`\`+sid, "ProfileImagePath", folder)
	}
	setValue(t, p.users, mySID, "signed in", "yes")
	setPath(t, p.machine, usualPath, registry.EXPAND_SZ)
	if err := os.MkdirAll(p.programFiles, 0o700); err != nil {
		t.Fatal(err)
	}
	return installer{dir: filepath.Join(drives, "C", "ProgramData", product), powerShell: self, pc: p}
}

const madeByOthers = "perhaps somebody else has made it"

func statIsOurs(folder string) (os.FileInfo, bool, error) {
	this, err := os.Lstat(folder)
	return this, err == nil, err
}

func deleteKey(path string) {
	if key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.ENUMERATE_SUB_KEYS); err == nil {
		names, _ := key.ReadSubKeyNames(-1)
		key.Close()
		for _, name := range names {
			deleteKey(path + `\` + name)
		}
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, path)
}

func setValue(t *testing.T, h hive, path, name, value string) {
	t.Helper()
	key, _, err := registry.CreateKey(h.key, h.path+path, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	if err := key.SetStringValue(name, value); err != nil {
		t.Fatal(err)
	}
}

// world is a computer with everything that setup and its programs can leave.
type world struct {
	installer
	t         *testing.T
	state     windowsState
	stateFile string
	service   string
	updater   string // its state
	reader    string // and that of the service for the temperature
	groups    bool
	// Windows does not let go of the profile of the service before it restarts.
	holdsProfile, hasProfileTask bool
	held                         map[string]windows.Handle // see useRealFolders
}

func newWorld(t *testing.T) *world {
	w := &world{t: t}
	w.installer, _ = onPC(t, "", nil)
	_ = os.Remove(w.dir) // it is clean
	w.stateFile = filepath.Join(t.TempDir(), "state")
	t.Setenv(fakeState, w.stateFile)
	w.pc.service = func(name string) (string, error) {
		return map[string]string{agentService: w.service, updaterService: w.updater, readerService: w.reader}[name], nil
	}
	w.pc.removeUpdater = func() error { w.updater = ""; return nil }
	w.pc.reader.remove = func() error { w.reader = ""; return nil }
	w.pc.isInGroups = func() (bool, error) { return w.groups, nil }
	w.pc.runOwn = func(name string, args ...string) error { // as cmd/vps-agent does it
		if name != "vps-agent.exe" || strings.Join(args, " ") != "-no-wait -uninstall" {
			return fmt.Errorf("ran %s %q", name, args)
		}
		if w.updater != "" {
			return errors.New("the updater can bring the agent back")
		}
		w.service, w.groups = "", false
		if w.hasProfileTask = w.holdsProfile; w.holdsProfile {
			return os.RemoveAll(w.agentDir())
		}
		return errors.Join(os.RemoveAll(w.agentDir()), w.deleteProfile())
	}
	w.pc.profileGoes = func() (bool, error) { return w.hasProfileTask, nil }
	return w
}

func (w *world) deleteProfile() error {
	key := profileList + `\` + elevate.ServiceSID(agentService)
	if has, _ := w.pc.machine.has(key); has {
		deleteKey(w.pc.machine.path + key)
	}
	return os.RemoveAll(filepath.Join(w.pc.profiles, agentService))
}

// restart does what the task for the profile does, see internal/elevate.
func (w *world) restart() {
	w.holdsProfile = false
	if w.hasProfileTask && w.service == "" {
		if err := w.deleteProfile(); err != nil {
			w.t.Fatal(err)
		}
	}
	w.hasProfileTask = false
}

func (w *world) saved() windowsState {
	raw, err := os.ReadFile(w.stateFile)
	var s windowsState
	if err := errors.Join(err, json.Unmarshal(raw, &s)); err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *world) save() {
	raw, err := json.Marshal(w.state)
	if err != nil {
		w.t.Fatal(err)
	}
	write(w.t, w.stateFile, string(raw))
}

func (w *world) drive(letter string, path ...string) string {
	return filepath.Join(append([]string{w.pc.root(letter), product}, path...)...)
}

func (w *world) person(sid string) person {
	people, err := w.pc.people()
	i := slices.IndexFunc(people, func(p person) bool { return p.sid == sid })
	if err != nil || i < 0 {
		w.t.Fatalf("%s is not in %+v, %v", sid, people, err)
	}
	return people[i]
}

func (w *world) put(paths ...string) {
	for _, path := range paths {
		write(w.t, path, "x")
	}
}

// machine is one as setup makes it.
func (w *world) machine(letter, name string) {
	folder := w.drive(letter, name)
	w.put(filepath.Join(folder, "disk.vhdx"), filepath.Join(folder, "setup.iso"), filepath.Join(folder, name, "Virtual Machines", "x.vmcx"))
	write(w.t, filepath.Join(w.dir, driveFile+name), letter)
	w.state.Machines = append(w.state.Machines, fakeMachine{ID: "id-" + letter + name, Name: name, State: "Running", Path: filepath.Join(folder, name)})
}

// uninstall answers all questions with the suggestion.
func (w *world) uninstall(args ...string) (int, error, string) {
	w.t.Helper()
	s, shown := talk(w.t)
	w.screen = s
	code, err := appOn(w.installer, s).run(w.t.Context(), append([]string{"uninstall"}, args...))
	return code, err, shown()
}

// plants has every trace of section 2.2 of the design, and by which name the look reports it.
var plants = []struct {
	name, trace string
	put         func(*world)
}{
	{"a machine", "Virtual machines", func(w *world) { w.machine("V", usualName) }},
	{"a machine with another name", "Virtual machines", func(w *world) {
		w.machine("V", usualName)
		w.state.Machines[len(w.state.Machines)-1].Name = "my server"
	}},
	{"a VPS for trying out, next to the folder of setup", "Virtual machines", func(w *world) {
		w.put(filepath.Join(w.dir, "vps-test", "disk.vhdx"))
		w.state.Machines = append(w.state.Machines, fakeMachine{ID: "1", Name: "vps-test", State: "Off", Path: filepath.Join(w.dir, "vps-test", "vps-test")})
	}},
	{"a folder without a machine", "Virtual machines", func(w *world) { w.put(w.drive("V", usualName, "disk.vhdx")) }},
	{"a folder that was cut off", "Virtual machines", func(w *world) {
		if err := os.MkdirAll(w.drive("V", usualName), 0o700); err != nil {
			w.t.Fatal(err)
		}
	}},
	{"an empty home", "Virtual machines", func(w *world) {
		if err := os.MkdirAll(w.drive("V"), 0o700); err != nil {
			w.t.Fatal(err)
		}
	}},
	{"keys", "Virtual machines", func(w *world) { w.put(filepath.Join(w.dir, "keys-vps", agentKey)) }},
	{"the SSH key of this computer", "Virtual machines", func(w *world) { w.putHostKey() }},
	{"one of its locks", "Virtual machines", func(w *world) { w.put(filepath.Join(w.dir, "orders.lock")) }},
	{"what the agent has of it", "VPS Agent", func(w *world) {
		w.put(filepath.Join(w.agentDir(), "vps.json"), filepath.Join(w.agentDir(), "order.json"), filepath.Join(w.agentDir(), "answer.json"))
	}},
	{"the drive", "Virtual machines", func(w *world) { write(w.t, filepath.Join(w.dir, "drive-vps"), "C") }},
	{"files of setup", "Files", func(w *world) {
		for _, name := range []string{"setup.ps1", "hyperv.ps1", "ubuntu.img", "plan.json", "vps-setup.exe", `seed-1\tunnel.json`, `agent-2\agent.conf`} {
			w.put(filepath.Join(w.dir, name))
		}
	}},
	{"computer.json", "Entry in Apps", func(w *world) { w.put(w.computerFile()) }},
	{"the switch", "Network", func(w *world) { w.state.HasSwitch = true }},
	{"the task", "Setup after a restart", func(w *world) { w.state.Task = true }},
	{"the program", "Entry in Apps", func(w *world) { w.put(filepath.Join(w.programDir(), setupFile)) }},
	{"an old program", "Files", func(w *world) { w.put(filepath.Join(w.pc.programFiles, "vps-setup-abc.old")) }},
	{"an unpacked program", "Files", func(w *world) { w.put(filepath.Join(w.pc.programFiles, "vps-control-123", "vps-agent.exe")) }},
	{"an unpacked agent with its key", "Files", func(w *world) {
		folder, err := w.pc.newPrivateFolder(unpackedAgent)
		if err != nil {
			w.t.Fatal(err)
		}
		w.put(filepath.Join(folder, agentKey))
	}},
	{"the updater", "Updates", func(w *world) { w.updater = "stopped" }},
	{"its folder", "Entry in Apps", func(w *world) {
		w.put(filepath.Join(w.updateDir(), "previous", "files.json"), filepath.Join(w.updateDir(), updateLog))
	}},
	{"its empty folder", "Entry in Apps", func(w *world) {
		if err := os.MkdirAll(w.updateDir(), 0o700); err != nil {
			w.t.Fatal(err)
		}
	}},
	{"what it says", "Entry in Apps", func(w *world) {
		w.put(filepath.Join(w.programDir(), "update.json"), filepath.Join(w.programDir(), "update.json.new"))
	}},
	{"a program that it replaced", "Entry in Apps", func(w *world) {
		w.put(filepath.Join(w.programDir(), "vps-setup.exe-0a1b2c3d.old"), filepath.Join(w.programDir(), "vps-setup.exe.new"))
	}},
	{"the entry in Apps", "Entry in Apps", func(w *world) { setValue(w.t, w.pc.machine, appsKey, "DisplayName", product) }},
	{"the service for the temperature", "Temperature of the CPU", func(w *world) { w.reader = "running" }},
	{"its folder", "Temperature of the CPU", func(w *world) { w.put(filepath.Join(w.temperatureDir(), "IntelMSR.bin")) }},
	{"the driver for it", "Temperature of the CPU", func(w *world) { w.givePawnIO("2.2.0", true) }},
	{"the command vps", "The command vps", func(w *world) { w.addsCommand() }},
	{"its program", "The command vps", func(w *world) { w.put(w.commandPath()) }},
	{"its folder in the PATH", "The command vps", func(w *world) {
		setPath(w.t, w.pc.machine, w.commandDir()+";"+pathNow(w.t, w.pc.machine), registry.EXPAND_SZ)
	}},
	{"what an update has left of it", "The command vps", func(w *world) {
		w.put(filepath.Join(w.commandDir(), "vps.exe-0a1b2c3d.old"), filepath.Join(w.commandDir(), "vps.exe.new"))
	}},
	{"the service", "VPS Agent", func(w *world) { w.service = "running" }},
	{"the files of the agent", "VPS Agent", func(w *world) { w.put(filepath.Join(w.agentDir(), "agent.conf")) }},
	{"the groups", "VPS Agent", func(w *world) { w.groups = true }},
	{"the profile of the service", "VPS Agent", func(w *world) { w.put(filepath.Join(w.pc.profiles, agentService, "NTUSER.DAT")) }},
	{"its registry", "VPS Agent", func(w *world) {
		setValue(w.t, w.pc.machine, profileList+`\`+elevate.ServiceSID(agentService), "ProfileImagePath", "x")
	}},
	{"VPS Connect", "VPS Connect", func(w *world) { w.put(filepath.Join(w.person(mySID).roaming, "device.conf")) }},
	{"VPS Connect of another person", "VPS Connect", func(w *world) { w.put(filepath.Join(w.person(otherSID).roaming, "device.conf")) }},
	{"its start with Windows", "VPS Connect", func(w *world) { setValue(w.t, w.pc.users, mySID+`\`+runKey, runValue, "vps-connect") }},
	{"its switch in the Task Manager", "VPS Connect", func(w *world) { setValue(w.t, w.pc.users, mySID+`\`+approvedKey, runValue, "x") }},
	{"rules of the firewall", "Windows Firewall", func(w *world) {
		me := w.person(mySID)
		w.state.Rules = append(w.state.Rules, strings.ToLower(filepath.Join(me.roaming, "vps-connect.exe")), filepath.Join(shortName(w.t, me.temp), "vps-connect-1", "vps-connect.exe"),
			filepath.Join(me.temp, "vps-control-1", "vps-connect.exe"), filepath.Join(w.pc.programFiles, "vps-control-1", "vps-connect.exe"))
	}},
	{"files for a moment", "Files", func(w *world) {
		me := w.person(mySID)
		w.put(filepath.Join(me.temp, setupFile), filepath.Join(me.temp, "vps-connect-1", "windows.conf"), filepath.Join(me.temp, "vps-control-1", "setup.ps1"))
	}},
	{"the cache of the launcher", "Files", func(w *world) { w.put(filepath.Join(w.person(otherSID).cache, "1.0.0", "vps-setup-windows-amd64.exe")) }},
}

// putHostKey is what internal/hostkey leaves in the folder of setup.
func (w *world) putHostKey() {
	for _, name := range []string{"host-key", "host-key.new", "host-key.before", "tries.json", "host-key.lock", "tries.lock", "orders.lock"} {
		w.put(filepath.Join(w.dir, name))
	}
}

// foreign puts things there that look similar. They have to stay.
func (w *world) foreign() (stays func()) {
	w.t.Helper()
	me := w.person(mySID)
	files := []string{
		w.drive("V") + ` 2\vps\disk.vhdx`, filepath.Join(w.pc.root("V"), "Machines", "disk.vhdx"),
		filepath.Join(w.pc.programFiles, "VPS Controller", "x.exe"), filepath.Join(me.temp, "vps-setup.txt"), filepath.Join(filepath.Dir(me.roaming), "VPS Control 2", "device.conf"),
	}
	w.put(files...)
	machines := []fakeMachine{{ID: "f1", Name: usualName, State: "Running", Path: w.drive("V") + ` 2\vps`}, {ID: "f2", Name: "web", State: "Off", Path: filepath.Join(w.pc.root("V"), "Machines"), Disk: files[1]}}
	rule := filepath.Join(filepath.Dir(me.roaming), "VPS Control 2", "vps-connect.exe")
	w.state.Machines, w.state.Rules = append(machines, w.state.Machines...), append(w.state.Rules, rule)
	setValue(w.t, w.pc.users, mySID+`\`+runKey, "Other", "x")
	path := usualPath + `;` + filepath.Join(w.pc.programFiles, "VPS Controller", "bin") + `;"C:\100% mine;`
	setPath(w.t, w.pc.machine, path, registry.SZ)
	return func() {
		w.t.Helper()
		for _, file := range files {
			if !exists(file) {
				w.t.Errorf("%s is gone", file)
			}
		}
		s := w.saved()
		if len(s.Machines) != 2 || !slices.Equal(s.Machines, machines) || !slices.Equal(s.Rules, []string{rule}) {
			w.t.Errorf("machines %+v, rules %q", s.Machines, s.Rules)
		}
		if now := pathNow(w.t, w.pc.machine); now != path {
			w.t.Errorf("the PATH was\n%s\nand is\n%s", path, now)
		}
		if has, err := w.pc.users.hasValue(mySID+`\`+runKey, "Other"); !has || err != nil {
			w.t.Errorf("another program does not start any more: %v", err)
		}
	}
}

func TestEachTraceAlone(t *testing.T) {
	for _, p := range plants {
		t.Run(p.name, func(t *testing.T) {
			w := newWorld(t)
			stays := w.foreign()
			p.put(w)
			w.save()
			code, err, shown := w.uninstall("--check")
			if code != exitSomethingThere || err != nil || !strings.Contains(shown, p.trace+"  ") {
				t.Errorf("the look: %d, %v\n%s", code, err, shown)
			}
			if strings.Contains(shown, notOurs) {
				t.Errorf("it does not know its own files:\n%s", shown)
			}
			if code, err, shown = w.uninstall("--yes"); code != exitGone || err != nil {
				t.Errorf("%d, %v\n%s", code, err, shown)
			}
			if code, err, shown = w.uninstall("--check"); code != exitDone || err != nil {
				t.Errorf("a look afterwards: %d, %v\n%s", code, err, shown)
			}
			stays()
		})
	}
}

func TestAllTraces(t *testing.T) {
	w := newWorld(t)
	stays := w.foreign()
	for _, p := range plants {
		if p.name != "a machine with another name" && !strings.HasPrefix(p.name, "a VPS for trying out") {
			p.put(w)
		}
	}
	w.save()
	disk, err := os.Open(filepath.Join(w.dir, "ubuntu.img")) // Windows does not delete a file that is open
	if err != nil {
		t.Fatal(err)
	}
	code, err, _ := w.uninstall("--yes")
	disk.Close()
	wantError(t, err, "ubuntu.img")
	wantError(t, err, "Run this again")
	if has, _ := w.pc.machine.has(appsKey); code != exitFailed || !has || !exists(filepath.Join(w.programDir(), setupFile)) || !exists(w.computerFile()) {
		t.Errorf("%d: nobody can try again", code)
	}
	if exists(w.drive("V")) || exists(w.person(mySID).roaming) || w.service != "" {
		t.Error("one failure stopped the others")
	}
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil {
		t.Errorf("the second time: %d, %v\n%s", code, err, shown)
	}
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || !strings.Contains(shown, "There is nothing") {
		t.Errorf("the third time: %d, %v\n%s", code, err, shown)
	}
	stays()
	if has, _ := w.pc.machine.has(appsKey); has || exists(w.dir) || exists(w.programDir()) {
		t.Error("something of setup is still there")
	}
}

func filesIn(t *testing.T, folders ...string) (all []string) {
	t.Helper()
	for _, folder := range folders {
		err := filepath.WalkDir(folder, func(path string, _ os.DirEntry, err error) error { all = append(all, path); return err })
		if err != nil {
			t.Fatal(err)
		}
	}
	return all
}

func TestALookLeavesNothing(t *testing.T) {
	w := newWorld(t)
	w.save()
	root := filepath.Dir(w.pc.self)
	_ = os.Remove(filepath.Join(root, "requests"))
	t.Setenv(fakeRequests, "")
	before := filesIn(t, root, w.pc.temp)
	for _, isElevated := range []bool{true, false} {
		w.pc.isElevated = func() bool { return isElevated }
		for range 2 {
			if code, err, shown := w.uninstall("--check"); code != exitDone || err != nil {
				t.Errorf("%d, %v\n%s", code, err, shown)
			}
		}
	}
	if after := filesIn(t, root, w.pc.temp); !slices.Equal(before, after) {
		t.Errorf("before\n%s\nafter\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
	}
}

// Without administrator rights, most of it is closed. Then nobody may say that nothing is there.
func TestALookWithoutRights(t *testing.T) {
	w := newWorld(t)
	w.state.Fails = "machines"
	w.save()
	if code, err, shown := w.uninstall("--check"); code != exitFailed || err != nil || !strings.Contains(shown, "could not be seen") {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	w.service = "running"
	if code, err, shown := w.uninstall("--check"); code != exitSomethingThere || err != nil || !strings.Contains(shown, "the service vps-agent, running") {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	// And nothing is deleted under a machine that nobody can see.
	w.put(w.drive("V", usualName, "disk.vhdx"))
	if code, err, _ := w.uninstall("--yes"); code != exitFailed || err == nil || !exists(w.drive("V", usualName, "disk.vhdx")) || w.service == "" {
		t.Errorf("%d, %v", code, err)
	}
}

func TestObstacles(t *testing.T) {
	untouched := func(t *testing.T, w *world, want ...string) {
		t.Helper()
		w.put(filepath.Join(w.person(mySID).roaming, "device.conf"))
		w.save()
		code, err, _ := w.uninstall("--yes")
		for _, part := range append(want, "Nothing was deleted") {
			wantError(t, err, part)
		}
		if code != exitFailed || !exists(w.person(mySID).roaming) || !slices.Equal(w.saved().Machines, w.state.Machines) {
			t.Errorf("%d: deleted something", code)
		}
	}
	t.Run("the drive of a machine", func(t *testing.T) {
		w := newWorld(t)
		w.state.Machines = []fakeMachine{{ID: "1", Name: "my server", Path: w.drive("X", "vps", "vps")}}
		untouched(t, w, "The drive X:", "my server")
	})
	t.Run("the drive in the file", func(t *testing.T) {
		w := newWorld(t)
		write(t, filepath.Join(w.dir, "drive-vps"), "X")
		untouched(t, w, "The drive X:", "drive-vps")
	})
	t.Run("a machine of somebody else with a disk in our folder", func(t *testing.T) {
		w := newWorld(t)
		w.machine("V", usualName)
		w.state.Machines = append(w.state.Machines, fakeMachine{ID: "2", Name: "stranger", Path: w.pc.root("V"), Disk: w.drive("V", usualName, "disk.vhdx")})
		untouched(t, w, "not from VPS Control", "stranger")
	})
}

// Somebody may have turned Hyper-V off. It remembers its machines.
func TestWithoutHyperV(t *testing.T) {
	w := newWorld(t)
	w.machine("V", usualName)
	w.state.Machines = nil
	w.save()
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || exists(w.drive("V")) || !strings.Contains(shown, "it may show the old one") {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

// Everybody can make such a folder on another drive, with whatever in it.
func TestAFolderOfSomebodyElse(t *testing.T) {
	w := newWorld(t)
	w.machine("V", usualName)
	_ = os.Remove(filepath.Join(w.dir, "drive-vps"))
	w.save()
	answer := w.pc.isOurs
	w.pc.isOurs = func(folder string) (os.FileInfo, bool, error) {
		this, isOurs, err := answer(folder)
		return this, isOurs && folder != w.drive("V"), err
	}
	if code, err, shown := w.uninstall("--yes"); code != exitFailed || err == nil || !strings.Contains(err.Error(), "the virtual machine vps in "+w.drive("V", usualName)) || !exists(w.dir) {
		t.Errorf("a VPS that somebody may still use is called gone: %d, %v\n%s", code, err, shown)
	}
	// Machines with other names are not from us.
	w.state.Machines[0].Name, w.state.Machines[0].Path = "web", w.drive("V", "web")
	w.save()
	code, err, shown := w.uninstall("--yes")
	if code != exitGone || err != nil || !strings.Contains(shown, madeByOthers) || !exists(w.drive("V", usualName, "disk.vhdx")) || len(w.saved().Machines) != 1 {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

func TestUnknownFilesStay(t *testing.T) {
	w := newWorld(t)
	mine := []string{filepath.Join(w.dir, "notes.txt"), filepath.Join(w.dir, "vps-spare-key.txt"), filepath.Join(w.dir, "notes.lock"), w.drive("V", "photos", "1.jpg"), filepath.Join(w.programDir(), "notes.txt")}
	w.put(append(mine, filepath.Join(w.dir, "ubuntu.img"), filepath.Join(w.programDir(), setupFile))...)
	w.machine("V", usualName)
	w.save()
	code, err, shown := w.uninstall("--yes")
	if code != exitGone || err != nil || !strings.Contains(shown, "notes.txt") || !strings.Contains(shown, "photos") {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	for _, file := range mine {
		if !exists(file) {
			t.Errorf("%s is gone", file)
		}
	}
	if exists(filepath.Join(w.programDir(), setupFile)) || exists(w.drive("V", usualName)) {
		t.Error("something of setup is still there")
	}
}

func TestTheProgramThatRuns(t *testing.T) {
	t.Run("from the cache", func(t *testing.T) {
		w := newWorld(t)
		w.pc.self = filepath.Join(w.person(mySID).cache, "1.0.0", "vps-setup-windows-amd64.exe")
		w.put(w.pc.self, filepath.Join(w.agentDir(), "agent.conf"))
		w.save()
		if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || !exists(w.pc.self) || exists(w.agentDir()) || !strings.Contains(shown, "deletes the folder at the end") {
			t.Errorf("%d, %v\n%s", code, err, shown)
		}
	})
	for name, place := range map[string]func(*world) string{
		"from Apps":                       func(w *world) string { return filepath.Join(w.programDir(), setupFile) },
		"from the folder of setup":        func(w *world) string { return filepath.Join(w.dir, setupFile) },
		"from a download of version 1611": func(w *world) string { return filepath.Join(w.person(mySID).temp, setupFile) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.pc.self = place(w)
			w.put(w.pc.self)
			w.save()
			code, err, shown := w.uninstall("--yes")
			if code != exitGone || err != nil || exists(w.pc.self) || exists(w.dir) || exists(w.programDir()) {
				t.Errorf("%d, %v\n%s", code, err, shown)
			}
			if code, err, shown = w.uninstall("--check"); code != exitDone || err != nil || !strings.Contains(shown, "at the next restart") {
				t.Errorf("a look afterwards: %d, %v\n%s", code, err, shown)
			}
		})
	}
}

// The updater has replaced the program while somebody had it open, and now this window removes everything.
func TestProgramsThatStillRunGoAtTheRestart(t *testing.T) {
	quick(t)
	w := newWorld(t)
	program := filepath.Join(w.programDir(), setupFile)
	aside := program + "-0a1b2c3d.old"
	write(t, aside, string(programOf(t, v1)))
	runs := exec.Command(aside, "stay")
	if err := runs.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runs.Process.Kill(); _ = runs.Wait() }()
	w.put(program)
	setValue(t, w.pc.machine, appsKey, "DisplayName", product)
	w.save()
	code, err, shown := w.uninstall("--yes")
	if has, _ := w.pc.machine.has(appsKey); code != exitGone || err != nil || has || exists(w.programDir()) {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	if code, err, shown = w.uninstall("--check"); code != exitDone || err != nil || !strings.Contains(shown, "at the next restart") {
		t.Errorf("a look afterwards: %d, %v\n%s", code, err, shown)
	}
}

// Whoever can write next to a download could otherwise exchange it before it copies itself to Program Files.
func TestTheProgramCopiesWhatItHasOpen(t *testing.T) {
	w := newWorld(t)
	write(t, w.pc.self, "bad")
	w.put(w.pc.self + ".open") // as if it had been there at the start
	own, err := os.Open(w.pc.self + ".open")
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	w.pc.own = own
	if err := w.register(); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(w.programDir(), setupFile)); string(raw) != "x" {
		t.Errorf("installed %q", raw)
	}
	w.pc.own, w.pc.notOpen = nil, errors.New("somebody has it open")
	if err := w.register(); !errors.Is(err, w.pc.notOpen) {
		t.Errorf("copied it all the same: %v", err)
	}
}

// shortName is what TEMP has for somebody with a long name, such as JOHNSM~1. Some drives have no short names, and then it is
// path itself.
func shortName(t *testing.T, path string) string {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	short := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.GetShortPathName(name, &short[0], uint32(len(short))); err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(short)
}

func TestShortNames(t *testing.T) {
	long, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0) // on the drive of Windows, which has short names
	if err != nil {
		t.Fatal(err)
	}
	short := shortName(t, long)
	t.Log(short)
	t.Setenv("TMP", short)
	if p, err := newPC(); err != nil || filepath.Clean(p.temp) != long {
		t.Errorf("%s, %v", p.temp, err)
	}
	if got := realPath(short); got != long {
		t.Error(got)
	}
	const gone = `not there\vps-connect-1\vps-connect.exe`
	if got := realPath(filepath.Join(short, gone)); got != filepath.Join(long, gone) {
		t.Error(got)
	}
	if got := realPath(`?:\` + gone); got != `?:\`+gone {
		t.Error(got)
	}
}

// VPS Connect runs all the time, and Windows keeps the file of a program that runs.
func TestRunningPrograms(t *testing.T) {
	w := newWorld(t)
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(system, "waitfor.exe")) // waits for a signal that never comes
	if err != nil {
		t.Fatal(err)
	}
	start := func(path, signal string) (ended chan struct{}) {
		write(t, path, string(raw))
		cmd := exec.Command(shortName(t, path), "/t", "60", signal)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ended = make(chan struct{})
		go func() { _ = cmd.Wait(); close(ended) }()
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-ended })
		return ended
	}
	folder := w.person(otherSID).roaming
	signal := fmt.Sprintf("VpsControlTest%d", os.Getpid()) // there is one of each name on a computer, and other tests run too
	ours, similar := start(filepath.Join(folder, "vps-connect.exe"), signal+"A"), start(folder+` 2\vps-connect.exe`, signal+"B")
	w.save()
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil || exists(folder) || !strings.Contains(shown, "other is not signed in") {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	<-ours
	select {
	case <-similar:
		t.Error("ended another program")
	default:
	}
}

func TestSettingsOfWindows(t *testing.T) {
	const known = `{"hyperVWasOn":%v,"powerScheme":"mine","sleepAfter":600,"hibernateAfter":0}`
	keep, off := exchange{"Hyper-V", "1\n"}, exchange{"Hyper-V", "2\n"}
	yes, no := exchange{"Sleep", "1\n"}, exchange{"Sleep", "2\n"}
	for _, tc := range []struct {
		name, computer, feature string
		sleep                   uint32 // now
		others, isQuiet         bool
		talk                    []exchange
		wantFeature, wantSleep  string
		says                    string
	}{
		{name: "version 1611, all as before", feature: "Enabled", talk: []exchange{off, yes}, wantFeature: "DisablePending", wantSleep: "balanced sleep 900", says: "off after the next restart"},
		{name: "version 1611, keep all", feature: "Enabled", talk: []exchange{keep, no}, wantFeature: "Enabled", says: "Sleep Windows does not"},
		{name: "version 1611, before the restart", feature: "EnablePending", talk: []exchange{off, no}, wantFeature: "DisablePending"},
		{name: "somebody changed sleep since", feature: "Disabled", sleep: 300, wantFeature: "Disabled"},
		{name: "another machine needs Hyper-V", feature: "Enabled", others: true, talk: []exchange{no}, wantFeature: "Enabled", says: "Hyper-V It is a part of Windows"},
		{name: "known", computer: fmt.Sprintf(known, false), feature: "Enabled", talk: []exchange{off}, wantFeature: "DisablePending", wantSleep: "mine sleep 600"},
		{name: "it was on before", computer: fmt.Sprintf(known, true), feature: "Enabled", wantFeature: "Enabled", wantSleep: "mine sleep 600"},
		{name: "a damaged file", computer: "{", feature: "Enabled", talk: []exchange{keep, no}, wantFeature: "Enabled"},
		{name: "without questions", computer: fmt.Sprintf(known, false), feature: "Enabled", isQuiet: true, wantFeature: "Enabled", says: "Sleep Windows does not"},
		{name: "without questions, version 1611", feature: "Enabled", isQuiet: true, wantFeature: "Enabled", says: "Hyper-V It is a part"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.state.Feature = tc.feature
			if tc.others {
				w.state.Machines = []fakeMachine{{ID: "1", Name: "other", Path: `Z:\`}}
			}
			w.put(filepath.Join(w.dir, "setup.ps1"))
			if tc.computer != "" {
				write(t, w.computerFile(), tc.computer)
			}
			w.save()
			var written []string
			names := map[setting]string{sleepAfter: "sleep", hibernateAfter: "hibernate"}
			w.pc.sleep.read = func(string, setting) (uint32, error) { return tc.sleep, nil }
			w.pc.sleep.write = func(scheme string, id setting, seconds uint32) error {
				written = append(written, fmt.Sprintf("%s %s %d", scheme, names[id], seconds))
				return nil
			}
			args := []string{"uninstall", "--yes"}
			exchanges := tc.talk
			if !tc.isQuiet {
				args, exchanges = args[:1], append([]exchange{{agree, "delete\n"}}, exchanges...)
			}
			s, shown := talk(t, exchanges...)
			w.screen = s
			code, err := appOn(w.installer, s).run(t.Context(), args)
			if code != exitGone || err != nil || !strings.Contains(strings.Join(strings.Fields(shown()), " "), tc.says) {
				t.Errorf("%d, %v\n%s", code, err, shown())
			}
			if got := w.saved().Feature; got != tc.wantFeature || strings.Join(written, "|") != tc.wantSleep {
				t.Errorf("Hyper-V %s, sleep %q", got, written)
			}
		})
	}
}

func TestDeleteOneVPS(t *testing.T) {
	w := newWorld(t)
	w.machine("V", usualName)
	w.machine("V", "vps-test")
	w.service = "running"
	w.put(filepath.Join(w.dir, "keys-vps-test", windowsKey), filepath.Join(w.dir, "ubuntu.img"))
	write(t, filepath.Join(w.dir, "keys-vps", windowsKey), keyOf("this"))
	write(t, filepath.Join(w.agentDir(), agentKey), keyOf("this"))
	write(t, filepath.Join(w.person(mySID).roaming, "device.conf"), keyOf("this"))
	w.putHostKey()
	w.state.HasSwitch = true
	w.save()
	del := func(name string, more ...exchange) {
		t.Helper()
		s, shown := talk(t, append([]exchange{{agree, "delete\n"}}, more...)...)
		w.screen = s
		if code, err := appOn(w.installer, s).run(t.Context(), []string{"delete", name}); code != exitDone || err != nil {
			t.Errorf("%d, %v\n%s", code, err, shown())
		}
	}
	del("vps-test")
	if exists(w.drive("V", "vps-test")) || exists(filepath.Join(w.dir, "drive-vps-test")) || exists(filepath.Join(w.dir, "keys-vps-test")) {
		t.Error("something is still there")
	}
	if w.service == "" || !w.saved().HasSwitch || !exists(w.drive("V", usualName, "disk.vhdx")) || !exists(filepath.Join(w.dir, "keys-vps", windowsKey)) || len(w.saved().Machines) != 1 {
		t.Error("a part of the main VPS is gone")
	}
	if len(hostKeyIn(w.dir)) != 7 {
		t.Errorf("the SSH key for the main VPS is gone: %q", hostKeyIn(w.dir))
	}
	del(usualName, exchange{"last VPS", "1\n"})
	if len(hostKeyIn(w.dir)) > 0 || w.service != "" || w.saved().HasSwitch || exists(w.drive("V")) || exists(w.person(mySID).roaming) || len(w.saved().Machines) > 0 {
		t.Error("something of the main VPS is still there")
	}
	if !exists(filepath.Join(w.dir, "ubuntu.img")) {
		t.Error("deleted more than the VPS")
	}
}

// keyOf is a key file for the VPS with this name.
func keyOf(server string) string {
	return ownKeyOf("private", server)
}

func ownKeyOf(private, server string) string {
	text := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%-32s", s))) }
	return "[Interface]\nPrivateKey = " + text(private) + "\nAddress = 10.213.77.2/32\n[Peer]\nPublicKey = " + text(server) + "\nEndpoint = 192.0.2.1:51820\n"
}

// VPS Connect can have keys for VPSs on other computers, and a file may be the only copy.
func TestDeleteLeavesTheKeysOfOtherVPSs(t *testing.T) {
	const program, log = "vps-connect.exe", "vps-connect.log"
	both := map[string]string{"device.conf": keyOf("this"), "device.conf.addresses": "a", "office.conf": keyOf("other"), "office.conf.addresses": "b", program: "x", log: "x"}
	with := func(files map[string]string, name, content string) map[string]string {
		files = maps.Clone(files)
		files[name] = content
		return files
	}
	for _, tc := range []struct {
		name   string
		agent  string // its key
		files  map[string]string
		left   string
		starts bool // with Windows
		says   string
	}{
		{name: "only this one", agent: "this", files: map[string]string{"device.conf": keyOf("this"), program: "x"}},
		{name: "this one is in use", agent: "this", files: with(both, currentKey, "device.conf\n"), left: "office.conf office.conf.addresses", says: "It is the key of a VPS on another computer"},
		{name: "this one is in use, as in old versions", agent: "this", files: both, left: "office.conf office.conf.addresses"},
		{name: "the other one is in use", agent: "this", files: with(both, currentKey, "office.conf\n"), left: "current office.conf office.conf.addresses vps-connect.exe vps-connect.log", starts: true},
		{name: "a file that is no key", agent: "this", files: map[string]string{"device.conf": keyOf("this"), "notes.conf": "x"}, left: "notes.conf"},
		{name: "nobody knows which one it was", files: map[string]string{"device.conf": keyOf("this"), program: "x"}, left: "device.conf vps-connect.exe", starts: true, says: "Nothing says for which VPS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.machine("V", usualName)
			w.service = "running"
			if tc.agent != "" {
				write(t, filepath.Join(w.agentDir(), agentKey), keyOf(tc.agent))
			}
			folder := w.person(mySID).roaming
			for name, content := range tc.files {
				write(t, filepath.Join(folder, name), content)
			}
			setValue(t, w.pc.users, mySID+`\`+runKey, runValue, "vps-connect")
			w.state.Rules = []string{filepath.Join(folder, program)}
			w.save()
			code, err, shown := w.delete(usualName, exchange{"last VPS", "\n"})
			if code != exitDone || err != nil {
				t.Fatalf("%d, %v\n%s", code, err, shown)
			}
			var left []string
			entries, _ := os.ReadDir(folder)
			for _, entry := range entries {
				left = append(left, entry.Name())
			}
			if got := strings.Join(left, " "); got != tc.left || !strings.Contains(strings.Join(strings.Fields(shown), " "), tc.says) {
				t.Errorf("left %s\n%s", got, shown)
			}
			starts, err := w.pc.users.hasValue(mySID+`\`+runKey, runValue)
			if starts != tc.starts || err != nil || len(w.saved().Rules) > 0 != tc.starts || w.service != "" {
				t.Errorf("starts %v, %v, rules %q", starts, err, w.saved().Rules)
			}
			// The keys that stay are no reason to say that something is left of the VPS.
			_, err, _ = w.delete(usualName)
			wantError(t, err, "There is no VPS on this computer")
			// Only this takes everything, and it says so first.
			code, err, shown = w.uninstall("--yes")
			if code != exitGone || err != nil || exists(folder) || !strings.Contains(strings.Join(strings.Fields(shown), " "), allKeysGo) {
				t.Errorf("%d, %v\n%s", code, err, shown)
			}
		})
	}
}

// When VPS Connect cannot go, the agent stays: only its key says which one of the keys is for this VPS.
func TestDeleteAgainAfterAFailure(t *testing.T) {
	quick(t)
	w := newWorld(t)
	w.machine("V", usualName)
	write(t, filepath.Join(w.agentDir(), agentKey), keyOf("this"))
	folder := w.person(mySID).roaming
	write(t, filepath.Join(folder, "device.conf"), keyOf("this"))
	write(t, filepath.Join(folder, "office.conf"), keyOf("other"))
	w.save()
	isOpen, err := os.Open(filepath.Join(folder, "device.conf"))
	if err != nil {
		t.Fatal(err)
	}
	code, err, _ := w.delete(usualName)
	isOpen.Close()
	wantError(t, err, "Run delete vps again")
	if code != exitFailed || !exists(filepath.Join(w.agentDir(), agentKey)) {
		t.Errorf("%d: nobody knows the key any more", code)
	}
	if code, err, _ = w.delete(usualName, exchange{"last VPS", "\n"}); code != exitDone || err != nil || exists(filepath.Join(folder, "device.conf")) || !exists(filepath.Join(folder, "office.conf")) || exists(w.agentDir()) {
		t.Errorf("the second time: %d, %v", code, err)
	}
}

// The whole way once with the real setup.ps1 and the fake Hyper-V.
func TestUninstallWithTheRealScript(t *testing.T) {
	w, calls, vms, rule := withRealScript(t)
	foreign := "vps 2 Running " + w.drive("V") + " 2\\vps\nother 3 Off D:\\Machines"
	write(t, vms, "renamed 1 Running "+w.drive("V", "vps", "vps")+"\n"+foreign+"\n")
	w.put(w.drive("V", "vps", "disk.vhdx"), w.drive("V")+` 2\vps\disk.vhdx`)
	write(t, filepath.Join(w.dir, "drive-vps"), "V")
	code, err, shown := w.uninstall("--check")
	if code != exitSomethingThere || err != nil || !strings.Contains(shown, "renamed, running, 4 vCPU, 2.0 GB of memory") || exists(calls) {
		t.Errorf("the look: %d, %v\n%s", code, err, shown)
	}
	if code, err, shown = w.uninstall("--yes"); code != exitGone || err != nil {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	did, _ := os.ReadFile(calls)
	if want := "unregister task VPS Setup\nremove rule for " + rule + "\noff renamed\nremove renamed\nremove switch LAN\n"; string(did) != want {
		t.Errorf("did\n%s", did)
	}
	left, _ := os.ReadFile(vms)
	if strings.TrimSpace(strings.ReplaceAll(string(left), "\r", "")) != foreign || !exists(w.drive("V")+` 2\vps\disk.vhdx`) || exists(w.drive("V")) {
		t.Errorf("left\n%s", left)
	}
	if code, err, shown = w.uninstall("--check"); code != exitDone || err != nil {
		t.Errorf("a look afterwards: %d, %v\n%s", code, err, shown)
	}
}

func withRealScript(t *testing.T) (w *world, calls, vms, rule string) {
	t.Helper()
	const data = "../../internal/setup/"
	w = newWorld(t)
	guard := ""
	w.powerShell, guard = fakewindows.Script(t, data+"setup.ps1", data+"testdata/Hyper-V/Hyper-V.psm1")
	script, err := os.ReadFile(guard)
	if err != nil {
		t.Fatal(err)
	}
	w.script = script
	calls, vms, rule = filepath.Join(t.TempDir(), "calls"), filepath.Join(t.TempDir(), "vms"), filepath.Join(w.person(mySID).roaming, "vps-connect.exe")
	for name, value := range map[string]string{"FAKE_CALLS": calls, "FAKE_VMS": vms, "FAKE_TASK": "yes", "FAKE_REMEMBERS": "yes", "FAKE_RULES": ";" + rule,
		"FAKE_PC": `{"edition":"Professional","feature":"Enabled","service":true,"user":"ME"}`, "SystemDrive": "C:"} {
		t.Setenv(name, value)
	}
	return w, calls, vms, rule
}

// The switch stays for as long as another VPS of ours uses it, and that is no failure.
func TestDeleteWithTheRealScript(t *testing.T) {
	w, calls, vms, _ := withRealScript(t)
	t.Setenv("FAKE_CABLED", "web")
	write(t, vms, "vps 1 Off "+w.drive("V", "vps", "vps")+"\nweb 2 Off "+w.drive("V", "web", "web")+"\n")
	w.put(w.drive("V", "vps", "disk.vhdx"), w.drive("V", "web", "disk.vhdx"))
	for _, name := range []string{"vps", "web"} {
		write(t, filepath.Join(w.dir, "drive-"+name), "V")
	}
	code, err, shown := w.delete(usualName)
	did, _ := os.ReadFile(calls)
	if code != exitDone || err != nil || strings.Contains(string(did), "switch") || !strings.Contains(shown, "The switch LAN of Hyper-V. Another virtual machine uses it") {
		t.Errorf("%d, %v\n%s\n%s", code, err, shown, did)
	}
	// With the last one, it goes with everything else.
	if code, err, shown = w.delete("web", exchange{"last VPS", "2\n"}, exchange{"Hyper-V", "1\n"}); code != exitGone || err != nil {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
	if did, _ = os.ReadFile(calls); !strings.Contains(string(did), "remove switch LAN\n") {
		t.Errorf("did\n%s", did)
	}
}

func TestRegister(t *testing.T) {
	w := newWorld(t)
	w.save()
	w.put(w.pc.self)
	if err := w.register(); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(w.programDir(), setupFile)
	if got, err := w.pc.machine.value(appsKey, "UninstallString"); err != nil || got != `"`+program+`" uninstall` || !exists(program) {
		t.Errorf("%s, %v", got, err)
	}
	if !w.isHere() {
		t.Error("it is not here")
	}
	if code, err, shown := w.uninstall("--yes"); code != exitGone || err != nil {
		t.Errorf("%d, %v\n%s", code, err, shown)
	}
}

// These only read, and work without administrator rights.
func TestWindowsAnswers(t *testing.T) {
	if state, err := serviceState("RpcSs"); state != "running" || err != nil { // a part of Windows
		t.Errorf("%q, %v", state, err)
	}
	if state, err := serviceState("no-such-service-of-anybody"); state != "" || err != nil {
		t.Errorf("%q, %v", state, err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	if isMember, err := isInGroup(windows.WinBuiltinPerfMonitoringUsersSid, system); isMember || err != nil {
		t.Errorf("%v, %v", isMember, err)
	}
	interactive, err := windows.CreateWellKnownSid(windows.WinInteractiveSid)
	if err != nil {
		t.Fatal(err)
	}
	if isMember, err := isInGroup(windows.WinBuiltinUsersSid, interactive); !isMember || err != nil { // since Windows XP
		t.Errorf("%v, %v", isMember, err)
	}
	if goes, err := isDeletedAtRestart(`C:\no such file`); goes || err != nil {
		t.Errorf("%v, %v", goes, err)
	}
	scheme, err := windowsSleep.scheme()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []setting{sleepAfter, hibernateAfter} {
		if _, err := windowsSleep.read(strings.Trim(scheme, "{}"), id); err != nil {
			t.Errorf("%s %s: %v", scheme, id, err)
		}
	}
	people, err := peopleIn(hive{key: registry.LOCAL_MACHINE})
	if err != nil || len(people) == 0 {
		t.Errorf("%+v, %v", people, err)
	}
}

func TestIsToDelete(t *testing.T) {
	const moved = `C:\Program Files\vps-setup-abc.old`
	for name, tc := range map[string]struct {
		list []string
		want bool
	}{
		"nothing":                {nil, false},
		"older Windows":          {[]string{`\??\C:\x`, "", `\??\` + moved, ""}, true},
		"newer Windows":          {[]string{`*1\??\C:\x`, `*1!\??\C:\y`, `*1\??\` + moved, ""}, true},
		"last, and cut off":      {[]string{`*1\??\c:\PROGRAM FILES\vps-setup-abc.old`}, true},
		"gets another name":      {[]string{`*1\??\` + moved, `*1!\??\C:\y`}, false},
		"another gets this name": {[]string{`*1\??\C:\x`, `*1!\??\` + moved}, false},
	} {
		if got := isToDelete(tc.list, moved); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
