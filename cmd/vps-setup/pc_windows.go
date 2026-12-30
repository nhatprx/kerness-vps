package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"vps-control/internal/elevate"
	"vps-control/internal/hostupdate"
	"vps-control/internal/terminal"
)

// pc is what exists only once on a computer, so tests put something else in its place.
type pc struct {
	self          string   // this program
	own           *os.File // the same, held open so that nobody exchanges it. nil for the installed copy, see newPC
	notOpen       error    // instead of own
	sid           string   // of the person who runs this
	programFiles  string
	temp          string // of the person who runs this
	profiles      string // the folder that Windows has for the accounts of services
	machine       hive
	users         hive
	isElevated    func() bool
	root          func(letter string) string
	isPresent     func(letter string) bool                                       // the drive is connected and unlocked
	privateDir    func(path, more string) error                                  // see there
	ownDir        func(path string) error                                        // folders.own
	letGo         func()                                                         // folders.letGo
	isOurs        func(folder string) (this os.FileInfo, isOurs bool, err error) // folders.isOurs
	people        func() ([]person, error)
	service       func(name string) (string, error) // its state, or "" without it
	isInGroups    func() (bool, error)              // the account of vps-agent
	runOwn        func(string, ...string) error     // one of our programs, see runUnpacked
	hasOwn        func(string) bool                 // it is in this build
	profileGoes   func() (bool, error)              // Windows deletes the profile of vps-agent at its next start
	atRestart     func(file string) error           // deletes it then
	goesAtRestart func(file string) (bool, error)
	sleep         sleepSettings
	restart       func() error // of Windows, in a moment
	connectTo     func(ctx context.Context, keyFile string) (connection, error)
	openProgram   func(path string) error // without administrator rights
	openConnect   func(ctx context.Context, key, name string, step *terminal.Step) error
	follow        func(pipe string, wait time.Duration, step *terminal.Step) (netip.Addr, error)

	programsForVPS  func() (map[string][]byte, error)
	agentProgram    func(folder string) (string, error) // unpacks vps-agent into folder, and returns its path
	restartAgent    func(context.Context) error
	registerUpdater func(program string) error // see service_windows.go
	removeUpdater   func() error
	startUpdater    func() error // see update_windows.go
	reader          readerParts  // see temperature_windows.go

	ownFile      func(name string) ([]byte, error) // one of those that deploy/build.sh puts into this program
	tellPrograms func()                            // that the PATH is another one
}

// hive is a part of the registry.
type hive struct {
	key  registry.Key
	path string // ends with \, or is empty
}

func (h hive) open(path string, access uint32) (registry.Key, error) {
	return registry.OpenKey(h.key, h.path+path, access)
}

func (h hive) has(path string) (bool, error) {
	key, err := h.open(path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, key.Close()
}

func (h hive) hasValue(path, name string) (bool, error) {
	key, err := h.open(path, registry.QUERY_VALUE)
	if err == nil {
		defer key.Close()
		_, _, err = key.GetValue(name, nil)
	}
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (h hive) deleteValue(path, name string) error {
	key, err := h.open(path, registry.SET_VALUE)
	if err == nil {
		defer key.Close()
		err = key.DeleteValue(name)
	}
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

// value is a text, or "" when there is none.
func (h hive) value(path, name string) (string, error) {
	key, err := h.open(path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer key.Close()
	text, _, err := key.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	return text, err
}

// person has an account on this PC and has signed in at least once.
type person struct {
	sid, name, home string
	// More folders. The first one is of VPS Connect, and the second one of the launcher in npm.
	roaming, cache, temp string
}

func newPerson(sid, folder string) person {
	data := filepath.Join(folder, "AppData")
	return person{sid, filepath.Base(folder), folder, filepath.Join(data, "Roaming", product), filepath.Join(data, "Local", product), filepath.Join(data, "Local", "Temp")}
}

const profileList = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`

func newPC() (pc, error) {
	self, err1 := os.Executable()
	files, err2 := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	system, err3 := windows.GetSystemWindowsDirectory()
	p := pc{
		self: longName(self), programFiles: files, temp: longName(os.TempDir()), profiles: filepath.Join(system, "ServiceProfiles"),
		machine: hive{key: registry.LOCAL_MACHINE}, users: hive{key: registry.USERS},
		isElevated: func() bool { return !elevate.IsNeeded() },
		root:       func(letter string) string { return letter + `:\` },
		privateDir: privateDir, service: serviceState, isInGroups: isAgentInGroups, atRestart: deleteAtRestart, goesAtRestart: isDeletedAtRestart, sleep: windowsSleep, connectTo: connectTo, openProgram: openInExplorer, openConnect: openConnect, follow: follow,
		restart: func() error { return exec.Command("shutdown.exe", "/r", "/t", "3").Run() },
	}
	p.isPresent = func(letter string) bool {
		root, err := windows.UTF16PtrFromString(p.root(letter))
		if err != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED { // setup takes no other, and a drive in the network can be slow
			return false
		}
		_, err = os.Stat(p.root(letter)) // fails for one that BitLocker has locked
		return err == nil
	}
	me := windows.GetCurrentProcessToken()
	user, err4 := me.GetTokenUser()
	if err4 == nil {
		p.sid = user.User.Sid.String()
	}
	p.people = func() ([]person, error) {
		people, err := peopleIn(p.machine)
		for i := range people { // somebody may have moved these folders, but only the person himself can see that
			if roaming, e := os.UserConfigDir(); e == nil && people[i].sid == p.sid {
				people[i].roaming, people[i].temp = filepath.Join(roaming, product), p.temp
			}
		}
		return people, err
	}
	p.runOwn, p.hasOwn = p.runUnpacked, isUnpackable
	p.ownFile, p.tellPrograms = ownFile, tellPrograms
	p.profileGoes = func() (bool, error) { return elevate.GoesAtRestart(agentService) }
	p.agentProgram = func(folder string) (string, error) { return unpack("vps-agent.exe", folder) }
	p.programsForVPS = programsForVPS
	p.restartAgent, p.registerUpdater, p.removeUpdater, p.startUpdater = restartAgent, registerUpdater, removeUpdater, startUpdater
	p.reader = realReader()
	// With administrator rights it copies itself to Program Files, also after a long download. Until then others must not change
	// it. In Program Files they cannot do that anyway, and there the updater has to replace it.
	if p.isElevated() && !isInside(p.self, p.programFiles) {
		p.own, p.notOpen = hostupdate.OpenSelf()
	}
	return p, errors.Join(err1, err2, err3, err4)
}

// copySelf puts a copy of this program there.
func (p pc) copySelf(to string) error {
	switch {
	case p.notOpen != nil:
		return p.notOpen
	case p.own != nil:
		return hostupdate.ReplaceWith(p.own, to)
	}
	return hostupdate.Replace(p.self, to)
}

// longName takes away the short names, which Windows itself puts into TEMP when somebody has a long name or one with a space:
// JOHNSM~1. All other paths have the long ones. Unlike realPath, it follows no link, see open.
func longName(path string) string {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	long := make([]uint16, windows.MAX_LONG_PATH)
	if size, err := windows.GetLongPathName(name, &long[0], uint32(len(long))); err != nil || int(size) >= len(long) {
		return path
	}
	return windows.UTF16ToString(long)
}

// newFolder is for a moment. With administrator rights it is where only administrators can write. Everybody can read
// it there, see reach.
func (p pc) newFolder() (string, error) {
	if p.isElevated() {
		return os.MkdirTemp(p.programFiles, temporary)
	}
	return os.MkdirTemp(p.temp, temporary)
}

// newPrivateFolder is the same for something that nobody else may read. It is not in the folder of setup: whoever had rights
// to that once can still have it open, and give himself rights to what comes into it.
func (p pc) newPrivateFolder(name string) (string, error) {
	folder := filepath.Join(p.programFiles, temporary+name+strings.ToLower(rand.Text()))
	return folder, p.privateDir(folder, "")
}

// peopleIn leaves out the accounts of Windows itself and of services.
func peopleIn(machine hive) ([]person, error) {
	list, err := machine.open(profileList, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil, err
	}
	defer list.Close()
	sids, err := list.ReadSubKeyNames(-1)
	if err != nil {
		return nil, err
	}
	var people []person
	for _, sid := range sids {
		if !strings.HasPrefix(sid, "S-1-5-21-") && !strings.HasPrefix(sid, "S-1-12-1-") { // the second kind belongs to Entra ID
			continue
		}
		folder, err := machine.value(profileList+`\`+sid, "ProfileImagePath")
		if err != nil {
			return nil, err
		}
		if folder, err = registry.ExpandString(folder); err != nil {
			return nil, err
		}
		one := newPerson(strings.TrimSuffix(sid, ".bak"), folder) // Windows keeps a damaged one under this name too
		if folder != "" && !slices.ContainsFunc(people, func(p person) bool { return strings.EqualFold(p.roaming, one.roaming) }) {
			people = append(people, one)
		}
	}
	return people, nil
}

const agentService = "vps-agent"

// serviceState needs no administrator rights, unlike the package mgr.
func serviceState(service string) (string, error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "", err
	}
	defer windows.CloseServiceHandle(manager)
	name, err := windows.UTF16PtrFromString(service)
	if err != nil {
		return "", err
	}
	handle, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return "", nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) { // such as the updater, which only administrators and the agent may look at
		return "there", nil
	}
	if err != nil {
		return "", err
	}
	defer windows.CloseServiceHandle(handle)
	var status windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(handle, &status); err != nil {
		return "", err
	}
	switch status.CurrentState {
	case windows.SERVICE_RUNNING:
		return "running", nil
	case windows.SERVICE_STOPPED:
		return "stopped", nil
	}
	return "starting or stopping", nil
}

var netLocalGroupGetMembers = windows.NewLazySystemDLL("netapi32.dll").NewProc("NetLocalGroupGetMembers")

// isAgentInGroups is about the groups that vps-agent puts its account into, see leaveGroups there.
func isAgentInGroups() (bool, error) {
	sid, err := windows.StringToSid(elevate.ServiceSID(agentService))
	if err != nil {
		return false, err
	}
	for _, id := range []windows.WELL_KNOWN_SID_TYPE{windows.WinBuiltinHyperVAdminsSid, windows.WinBuiltinPerfMonitoringUsersSid} {
		if isMember, err := isInGroup(id, sid); isMember || err != nil {
			return isMember, err
		}
	}
	return false, nil
}

func isInGroup(id windows.WELL_KNOWN_SID_TYPE, sid *windows.SID) (bool, error) {
	group, err := windows.CreateWellKnownSid(id)
	if err != nil {
		return false, err
	}
	name, _, _, err := group.LookupAccount("") // the name depends on the language of Windows
	if errors.Is(err, windows.ERROR_NONE_MAPPED) {
		return false, nil // Windows Home has no such group
	}
	if err != nil {
		return false, err
	}
	name16, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false, err
	}
	// Level 0 is a list of LOCALGROUP_MEMBERS_INFO_0, which holds nothing but a pointer to a SID.
	var list *byte
	var count, total uint32
	const everything = 0xFFFFFFFF // MAX_PREFERRED_LENGTH
	code, _, _ := netLocalGroupGetMembers.Call(0, uintptr(unsafe.Pointer(name16)), 0, uintptr(unsafe.Pointer(&list)), everything,
		uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&total)), 0)
	if code != 0 {
		return false, fmt.Errorf("Could not read the members of %s: %w", name, windows.Errno(code))
	}
	defer windows.NetApiBufferFree(list)
	return slices.ContainsFunc(unsafe.Slice((**windows.SID)(unsafe.Pointer(list)), count), func(member *windows.SID) bool { return member.Equals(sid) }), nil
}

func deleteAtRestart(file string) error {
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
}

// isDeletedAtRestart looks into the list that Windows goes through then.
func isDeletedAtRestart(file string) (bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager`, registry.QUERY_VALUE)
	if err != nil {
		return false, err
	}
	defer key.Close()
	list, _, err := key.GetStringsValue("PendingFileRenameOperations")
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return isToDelete(list, file), err
}

// isToDelete knows that the list always has a file and its new name, which is empty when the file goes. Newer versions of
// Windows write something like *1 before the path.
func isToDelete(list []string, file string) bool {
	for i := 0; i < len(list); i += 2 {
		_, path, _ := strings.Cut(list[i], `\??\`)
		if strings.EqualFold(path, file) && (i+1 == len(list) || list[i+1] == "") {
			return true
		}
	}
	return false
}

// realFolder is where path in root really is, which is how Windows names the file of a program that runs.
func realFolder(root *os.Root, path string) (string, error) {
	rel, err := filepath.Rel(root.Name(), path)
	if err != nil {
		return "", err
	}
	folder, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer folder.Close()
	name := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.GetFinalPathNameByHandle(windows.Handle(folder.Fd()), &name[0], uint32(len(name)), 0); err != nil {
		return "", err
	}
	return strings.TrimPrefix(windows.UTF16ToString(name), `\\?\`), nil
}

// endProgramsIn ends what runs out of this folder, see realFolder.
func endProgramsIn(folder string) error {
	list, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(list)
	entry := windows.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	var problems error
	for err = windows.Process32First(list, &entry); err == nil; err = windows.Process32Next(list, &entry) {
		if int(entry.ProcessID) != os.Getpid() {
			problems = errors.Join(problems, endIfIn(entry.ProcessID, folder))
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		problems = errors.Join(problems, err)
	}
	return problems
}

func endIfIn(id uint32, folder string) error {
	path := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(path))
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, id)
	if err != nil {
		return nil // has ended, or is a part of Windows
	}
	defer windows.CloseHandle(process)
	// Windows names a program by the path that started it, also when that has short names.
	if windows.QueryFullProcessImageName(process, 0, &path[0], &size) != nil || !isInside(realPath(windows.UTF16ToString(path[:size])), folder) {
		return nil
	}
	// The same process: its number is not given to another one while there is a handle.
	stop, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, id)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(stop)
	if err := windows.TerminateProcess(stop, 0); err != nil && !errors.Is(err, windows.ERROR_ACCESS_DENIED) { // it says so when the program ends just now
		return err
	}
	_, err = windows.WaitForSingleObject(process, uint32((5 * time.Second).Milliseconds()))
	return err
}
