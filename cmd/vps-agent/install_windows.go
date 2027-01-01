package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"vps-control/internal/agent"
	"vps-control/internal/elevate"
	"vps-control/internal/host"
	"vps-control/internal/hostupdate"
	"vps-control/internal/release"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

const product = "VPS Agent"

type options struct {
	vm                string
	cpu, memoryGB     int // 0 leaves the choice to chooseSettings
	uninstall, noWait bool
	update            bool // by the updater, see cmd/vps-setup
	older             bool // somebody has typed that he wants this version, also when it is older
	another           bool // vm is not the main one, and the program that is there stays
}

// folder has what the agent needs for this VPS. The program is in root.
func (o options) folder(root string) string {
	if o.another {
		return filepath.Join(root, agent.OthersFolder, o.vm)
	}
	return root
}

func readOptions(args []string) (options, error) {
	var o options
	flags := flag.NewFlagSet("vps-agent", flag.ContinueOnError)
	flags.StringVar(&o.vm, "vm", "", "name of the virtual machine, only needed when Hyper-V has several")
	flags.IntVar(&o.cpu, "max-cpu", 0, "most vCPUs that the dashboard may set")
	flags.IntVar(&o.memoryGB, "max-memory", 0, "most GB of memory that the dashboard may set")
	flags.BoolVar(&o.uninstall, "uninstall", false, "remove the agent from this PC")
	flags.BoolVar(&o.noWait, "no-wait", false, "close at the end, for the installer")
	flags.BoolVar(&o.update, "update", false, "only replace the program, and leave the limits and the network of the VPS as they are")
	flags.BoolVar(&o.older, "older", false, "replace a newer version with this one")
	flags.BoolVar(&o.another, "another", false, "only add one more virtual machine to the agent that is there. Needs -vm")
	if err := flags.Parse(args); err != nil {
		return o, err // it has said why
	}
	if o.another && (o.vm == "" || !filepath.IsLocal(o.vm) || filepath.Base(o.vm) != o.vm) { // it becomes the name of a folder
		err := errors.New("-another needs the name of a virtual machine that can be the name of a folder, with -vm")
		fmt.Fprintln(flags.Output(), err)
		return o, err
	}
	if flags.NArg() > 0 { // uninstall without a hyphen would install
		err := fmt.Errorf("%q is not an option", flags.Arg(0))
		fmt.Fprintln(flags.Output(), err)
		return o, err
	}
	return o, nil
}

// installPrograms puts this program in its place and registers the service, or removes both.
func installPrograms(args []string) (code int) {
	o, err := readOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		return 2
	}
	noWait = o.noWait

	program, err := hostupdate.OpenSelf()
	if err != nil {
		return finish(terminal.Open(product), err)
	}
	defer program.Close()

	if elevate.IsNeeded() {
		if err := elevate.Again(); err != nil {
			return finish(terminal.Open(product), fmt.Errorf("This needs administrator rights. Open it again, and press Yes when Windows asks (%w)", err))
		}
		return 0
	}
	screen := terminal.Open(product)
	if o.uninstall {
		return finish(screen, uninstall(screen))
	}
	if !noWait {
		screen.Card(product, release.Version, terminal.Row{Text: "Lets the dashboard show this PC, and change the CPU and memory of the VPS."})
	}
	return finish(screen, install(screen, program, o))
}

var noWait bool

// finish keeps the window open: it belongs to a double click, and would close before anyone can read it.
func finish(screen *terminal.Screen, err error) (code int) {
	if err != nil {
		screen.Fail("VPS Agent stopped", err)
		code = 1
	}
	if !noWait {
		screen.Wait("Press Enter to close.")
	}
	screen.Close()
	return code
}

func programDir() (string, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return filepath.Join(files, "VPS Agent"), err
}

// install also updates an existing installation, and then keeps its key and limits unless new ones are given.
// program is this one, see hostupdate.OpenSelf.
func install(screen *terminal.Screen, program *os.File, o options) error {
	self := program.Name()
	root, err := programDir()
	if err != nil {
		return err
	}
	dir := o.folder(root)
	if isInstalled(self, root) {
		return errors.New("This is the installed copy. Open vps-agent.exe in the folder that you copied to this PC")
	}
	if o.another {
		if _, err := os.Stat(filepath.Join(root, "vps-agent.exe")); err != nil {
			return fmt.Errorf("VPS Agent is not on this PC yet, so nothing can be added to it: %w", err)
		}
	} else if !o.older {
		if err := mayReplace(filepath.Join(dir, "vps-agent.exe")); err != nil {
			return err
		}
	}
	newKey := filepath.Join(filepath.Dir(self), keyFile)
	var key []byte
	if isMainGone := foldersIn(root)[0] != root; !o.update || !isMainGone {
		if key, err = readKey(newKey, filepath.Join(dir, keyFile)); err != nil {
			return err
		}
	}

	const installing, connecting, joining = "Install VPS Agent", "Connect to the VPS", "Bring the VPS into your home network"
	names := []string{installing, connecting, joining}
	if o.update || o.another { // setup has brought another one into the network already
		names = names[:2]
	}
	steps := screen.Steps(names...)
	defer steps.End()
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	var settings agent.Settings
	var service *mgr.Service
	err = steps.Run(installing, func(*terminal.Step) (err error) {
		settings, service, err = replaceService(manager, root, program, key, o)
		return err
	})
	if err != nil {
		return err
	}
	defer service.Close()
	logPath, want := filepath.Join(root, logFile), agent.ConnectedLog // of any VPS: the others can be off
	if _, err := os.Stat(newKey); err == nil {
		want = agent.ConnectedTo(settings.VMName)
	}
	err = steps.Run(connecting, func(*terminal.Step) error { return waitForConnection(logPath, want) })
	if o.update {
		return withoutLog(err)
	}
	if err != nil || o.another {
		return err
	}
	vm, err := hyperV(root, settings.VMName)
	if err != nil {
		return err
	}
	_ = steps.Run(joining, func(step *terminal.Step) error {
		step.Detail("This PC may be offline for a few seconds")
		if err := joinHomeNetwork(vm, manager, service, logPath); err != nil {
			// The agent itself works, so this is no reason to fail.
			step.Warn("The VPS could not join your home network and stays on the old one: " + err.Error())
		}
		return nil
	})
	steps.End()
	_ = os.Remove(newKey) // the installed copy is the only one needed
	if !noWait {
		screen.Success("VPS Agent is installed",
			terminal.Row{Text: fmt.Sprintf("The dashboard may give %s up to %d vCPU and %d GB of memory. You change that in its Settings, under VPS resources.", settings.VMName, settings.LimitCPU, settings.LimitMemoryGB)})
	}
	return nil
}

func isInstalled(self, dir string) bool { return strings.EqualFold(filepath.Dir(self), dir) }

// mayReplace is an error when the installed program is newer than this one. One that does not answer is broken, and gets repaired.
func mayReplace(program string) error {
	if has := hostupdate.VersionOf(context.Background(), program); release.IsNewer(has, release.Version) {
		return fmt.Errorf("Version %s of VPS Agent is on this PC, and this is version %s, which is older. So nothing was changed. "+
			"An older version can have a hole that is closed by now. If you still want it, start this program with -older", has, release.Version)
	}
	return nil
}

// readKey takes the new key, or the installed one when there is no new one.
func readKey(newKey, installed string) ([]byte, error) {
	key, err := os.ReadFile(newKey)
	if errors.Is(err, fs.ErrNotExist) {
		key, err = os.ReadFile(installed)
	}
	if err != nil {
		return nil, fmt.Errorf("There is no file %s next to this program: %w", keyFile, err)
	}
	_, err = tunnel.ParseClient(string(key))
	return key, err
}

// replaceService puts the files in place and starts the service with them. Without a key, there are only other VPSs than the main
// one, and an update changes nothing of theirs.
func replaceService(manager *mgr.Mgr, root string, program *os.File, key []byte, o options) (settings agent.Settings, service *mgr.Service, err error) {
	fail := func(err error) (agent.Settings, *mgr.Service, error) { return settings, nil, err }
	dir := o.folder(root)
	if err := os.MkdirAll(dir, 0o755); err != nil { // Program Files: only administrators can write here
		return fail(err)
	}
	removeLeftovers(dir)
	// Before the old service stops, because this is where a wrong option shows.
	switch {
	case !o.update:
		settings, err = newSettings(dir, o)
	case key != nil:
		settings, err = savedSettings(dir)
	}
	if err != nil {
		return fail(err)
	}
	if old, openErr := manager.OpenService(serviceName); openErr == nil {
		defer old.Close()
		defer func() {
			if err != nil {
				_ = old.Start() // or the dashboard loses this PC until Windows starts again
			}
		}()
	}
	if err := stopService(manager); err != nil {
		return fail(err)
	}
	exe := filepath.Join(root, "vps-agent.exe")
	if !o.another {
		if err := errors.Join(hostupdate.ReplaceWith(program, exe), replaceWith(filepath.Join(root, scriptFile), agent.Script)); err != nil {
			return fail(err)
		}
	}
	if !o.update {
		raw, err := json.MarshalIndent(settings, "", "  ")
		if err != nil {
			return fail(err)
		}
		if err := replaceWith(filepath.Join(dir, settingsFile), raw); err != nil {
			return fail(err)
		}
	}

	service, err = registerService(manager, exe)
	if err != nil {
		return fail(err)
	}
	_ = elevate.KeepProfile(serviceName) // of an earlier installation. If this fails, the task sees the service, and keeps it too
	opened := service
	defer func() {
		if err != nil {
			opened.Close()
		}
	}()
	sid, _, _, err := windows.LookupSID("", account)
	if err != nil {
		return fail(fmt.Errorf("Could not find the account of the service: %w", err))
	}
	if err := changeGroup(procNetLocalGroupAddMembers, windows.WinBuiltinHyperVAdminsSid, sid, windows.ERROR_MEMBER_IN_ALIAS); err != nil {
		return fail(fmt.Errorf("Could not give the service its rights: %w", err))
	}
	// Older versions needed it for a sensor of the mainboard, which is not shown any more.
	_ = changeGroup(procNetLocalGroupDelMembers, windows.WinBuiltinPerfMonitoringUsersSid, sid)
	if key != nil {
		if err := writeFiles(dir, key, sid); err != nil {
			return fail(err)
		}
	}
	if err := writePrivate(filepath.Join(root, logFile), nil, sid, "FRFW"); err != nil {
		return fail(err)
	}
	if err := service.Start(); err != nil {
		return fail(fmt.Errorf("Could not start the service: %w", err))
	}
	return settings, service, nil
}

// writeFiles is for what the service has of one VPS. It may read its key file, and note new addresses of the VPS in a file of
// their own. Nobody else but administrators can open them.
func writeFiles(dir string, key []byte, service *windows.SID) error {
	path := filepath.Join(dir, keyFile)
	learned, letters := learnedAddresses(path, key), keptLetters(dir, key)
	if err := writePrivate(path, key, service, "FR"); err != nil {
		return err
	}
	if err := writePrivate(tunnel.AddressesFile(path), learned, service, "FRFW"); err != nil {
		return err
	}
	for _, name := range host.OwnerFiles() {
		if err := writePrivate(filepath.Join(dir, name), letters[name], service, "FRFW"); err != nil {
			return err
		}
	}
	return writeFor(filepath.Join(dir, host.NowFile), nil, everybodyReads+allow("FRFW", service))
}

const temporary = "new-" // the beginning of what is in dir only for a moment

// removeLeftovers is for what a power cut left there.
func removeLeftovers(dir string) {
	old, _ := filepath.Glob(filepath.Join(dir, temporary+"*"))
	for _, path := range old {
		_ = os.RemoveAll(path)
	}
}

// replaceWith is hostupdate.Replace for something that is not in a file yet. A power cut leaves the old or the new one.
func replaceWith(path string, content []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), temporary)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(content)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return hostupdate.Replace(file.Name(), path)
}

// learnedAddresses are where the VPS has been since the installation. The key file only has its first address, so an update
// must not lose them. A new key file has the address of today.
func learnedAddresses(keyPath string, key []byte) []byte {
	before, err := os.ReadFile(keyPath)
	if err != nil || !bytes.Equal(before, key) {
		return nil
	}
	learned, _ := os.ReadFile(tunnel.AddressesFile(keyPath)) // there is none before the first connection
	return learned
}

// keptLetters is what the VPS has told already, as long as it is the same VPS. An update must not lose it, because the VPS
// may be off now, and then nothing else on this PC knows the password for it.
func keptLetters(dir string, key []byte) map[string][]byte {
	letters := map[string][]byte{}
	before, err := os.ReadFile(filepath.Join(dir, keyFile))
	if err != nil || !bytes.Equal(before, key) {
		return letters
	}
	for _, name := range host.OwnerFiles() {
		letters[name], _ = os.ReadFile(filepath.Join(dir, name)) // there are none before version 1.0.1
	}
	return letters
}

// joinHomeNetwork goes back to the old network when the VPS cannot be reached on the new one.
func joinHomeNetwork(vm agent.HyperV, manager *mgr.Mgr, service *mgr.Service, logPath string) error {
	reconnect := func() error {
		if err := errors.Join(stopService(manager), os.Truncate(logPath, 0)); err != nil {
			return err
		}
		if err := service.Start(); err != nil {
			return err
		}
		return waitForConnection(logPath, agent.ConnectedTo(vm.VMName))
	}
	undo, err := vm.JoinHomeNetwork(context.Background())
	if err != nil || undo == nil {
		return err
	}
	if err := reconnect(); err != nil {
		return errors.Join(err, undo(), reconnect())
	}
	return nil
}

// newSettings asks Hyper-V with a script of its own, because the old service still uses the installed one.
func newSettings(dir string, o options) (agent.Settings, error) {
	work, err := os.MkdirTemp(dir, temporary)
	if err != nil {
		return agent.Settings{}, err
	}
	defer os.RemoveAll(work)
	saved, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if err == nil {
		err = os.WriteFile(filepath.Join(work, settingsFile), saved, 0o644)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return agent.Settings{}, err
	}
	if err := os.WriteFile(filepath.Join(work, scriptFile), agent.Script, 0o644); err != nil {
		return agent.Settings{}, err
	}
	return chooseSettings(work, o)
}

func savedSettings(dir string) (s agent.Settings, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	return s, err
}

func chooseSettings(dir string, o options) (agent.Settings, error) {
	s, err := savedSettings(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}
	ctx := context.Background()
	if o.vm != "" {
		s.VMName = o.vm
	}
	vm, err := hyperV(dir, s.VMName)
	if err != nil {
		return s, err
	}
	names, err := vm.VMs(ctx)
	if err != nil {
		return s, err
	}
	if s.VMName == "" && len(names) == 1 {
		s.VMName = names[0]
	}
	if !slices.Contains(names, s.VMName) {
		return s, fmt.Errorf("Choose a virtual machine with: vps-agent.exe -vm NAME. Hyper-V has these: %s", strings.Join(names, ", "))
	}
	vm.VMName = s.VMName
	status, _, err := vm.Status(ctx)
	if err != nil {
		return s, err
	}
	hostGB := int((status.HostMemory + 1<<29) >> 30)
	cpu, memoryGB := agent.Share(status.HostCPU, hostGB)
	for _, limit := range []struct {
		value                          *int
		asked, most, usual, now, least int
	}{
		{&s.LimitCPU, o.cpu, status.HostCPU, cpu, status.CPU, agent.LeastCPU},
		{&s.LimitMemoryGB, o.memoryGB, hostGB, memoryGB, int(min(status.MaxGB, float64(hostGB))), agent.LeastMemoryGB},
	} {
		switch {
		case limit.asked < 0 || limit.asked > limit.most:
			return s, fmt.Errorf("The limit must be from 1 to %d", limit.most)
		case limit.asked > 0:
			*limit.value = limit.asked
		case *limit.value == 0:
			*limit.value = min(limit.usual, limit.most)
		default:
			// Agents until December 2026 saved a limit below what setup gives the VPS on a small PC.
			*limit.value = max(*limit.value, min(limit.now, limit.least))
		}
	}
	return s, nil
}

func registerService(manager *mgr.Mgr, exe string) (*mgr.Service, error) {
	service, err := manager.OpenService(serviceName)
	if err != nil {
		service, err = manager.CreateService(serviceName, exe, mgr.Config{
			DisplayName: "VPS Agent", Description: "Lets VPS Control change the CPU and memory of the virtual machine.",
			StartType: mgr.StartAutomatic, ServiceStartName: account,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("Could not register the service: %w", err)
	}
	err = service.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 10 * time.Second}}, 24*60*60)
	return service, err
}

// removeService also works when a part of it is gone already.
func removeService(manager *mgr.Mgr, program string) error {
	if err := stopService(manager); err != nil {
		if e := endService(manager, program); e != nil {
			return errors.Join(err, e)
		}
	}
	// Known without the account, which disappears with the service. So its rights go first.
	sid, err := windows.StringToSid(elevate.ServiceSID(serviceName))
	if err != nil {
		return err
	}
	if err := leaveGroups(sid, windows.ERROR_MEMBER_NOT_IN_ALIAS, windows.ERROR_NO_SUCH_MEMBER); err != nil {
		return err
	}
	service, err := manager.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer service.Close()
	if err := service.Delete(); !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return err
	}
	return nil
}

// endService is for a service that does not stop.
func endService(manager *mgr.Mgr, program string) error {
	service, err := manager.OpenService(serviceName)
	if err != nil {
		return err
	}
	defer service.Close()
	_ = service.ResetRecoveryActions() // or Windows starts it again
	status, err := service.Query()
	if err != nil || status.ProcessId == 0 {
		return err
	}
	return endProcess(status.ProcessId, program)
}

// endProcess ends nothing but program: the number may belong to something else by now.
func endProcess(id uint32, program string) error {
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, id)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil // has ended
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	if event, _ := windows.WaitForSingleObject(process, 0); event == windows.WAIT_OBJECT_0 {
		return nil // has ended, but another program still looks at it. Windows does not tell its name any more
	}
	name := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(name))
	if err := windows.QueryFullProcessImageName(process, 0, &name[0], &size); err != nil {
		return err
	}
	if path := windows.UTF16ToString(name[:size]); !strings.EqualFold(path, program) {
		return fmt.Errorf("The service runs another program, %s", path)
	}
	if err := windows.TerminateProcess(process, 1); err != nil {
		return err
	}
	event, err := windows.WaitForSingleObject(process, uint32((10 * time.Second).Milliseconds()))
	if err == nil && event != windows.WAIT_OBJECT_0 {
		err = errors.New("The program of the service does not end")
	}
	return err
}

var tryAgainAfter = time.Second // tests do not wait that long

// patiently tries for a while: Windows lets go of files a moment after the program that used them.
func patiently(do func() error) error {
	for try := 1; ; try++ {
		err := do()
		if err == nil || try == 10 {
			return err
		}
		time.Sleep(tryAgainAfter)
	}
}

// windowsProfiles is a part of Windows, so tests replace it.
var windowsProfiles = struct {
	delete func(sid string) error
	folder func() (string, error)
	later  func(folder string) error // deletes it when Windows starts the next time
	forget func() error              // that again
}{
	func(sid string) error {
		name, err := windows.UTF16PtrFromString(sid)
		if err != nil {
			return err
		}
		if ok, _, err := procDeleteProfile.Call(uintptr(unsafe.Pointer(name)), 0, 0); ok == 0 {
			return err
		}
		return nil
	},
	func() (string, error) {
		dir, err := windows.GetSystemWindowsDirectory()
		return filepath.Join(dir, "ServiceProfiles", serviceName), err
	},
	func(folder string) error { return elevate.DeleteProfileAtRestart(serviceName, folder) },
	func() error { return elevate.KeepProfile(serviceName) },
}

// removeProfile deletes what Windows made for the account of the service: a folder like those of people, and its registry.
// Windows can keep both open until it restarts, and then they go at that time.
func removeProfile(sid string) (isLater bool, err error) {
	folder, err := windowsProfiles.folder()
	if err != nil {
		return false, err
	}
	err = patiently(func() error {
		if err := windowsProfiles.delete(sid); !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) { // that means none is there
			return err
		}
		return nil
	})
	if err == nil {
		err = os.RemoveAll(folder) // usually gone by now
	}
	if err == nil {
		return false, windowsProfiles.forget() // that an earlier removal has left it to the restart
	}
	if e := windowsProfiles.later(folder); e != nil {
		return false, fmt.Errorf("Windows still uses the profile of the service: %w", errors.Join(err, e))
	}
	return true, nil
}

func stopService(manager *mgr.Mgr) error {
	service, err := manager.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer service.Close()
	if _, err := service.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return err
	}
	for range 60 {
		status, err := service.Query()
		if err != nil || status.State == svc.Stopped {
			return err
		}
		time.Sleep(time.Second)
	}
	return errors.New("The old service does not stop. It may be restarting the VPS. Try again in a few minutes")
}

var (
	netapi32                    = windows.NewLazySystemDLL("netapi32.dll")
	procNetLocalGroupAddMembers = netapi32.NewProc("NetLocalGroupAddMembers")
	procNetLocalGroupDelMembers = netapi32.NewProc("NetLocalGroupDelMembers")
	procDeleteProfile           = windows.NewLazySystemDLL("userenv.dll").NewProc("DeleteProfileW")
)

// leaveGroups is about all groups that any version has put the service into. fine are the answers that mean that there was nothing to do.
func leaveGroups(member *windows.SID, fine ...windows.Errno) error {
	return errors.Join(
		changeGroup(procNetLocalGroupDelMembers, windows.WinBuiltinHyperVAdminsSid, member, fine...),
		changeGroup(procNetLocalGroupDelMembers, windows.WinBuiltinPerfMonitoringUsersSid, member, fine...),
	)
}

// changeGroup calls a Windows function that adds a member to a group, or removes one from it.

func changeGroup(call *windows.LazyProc, id windows.WELL_KNOWN_SID_TYPE, member *windows.SID, fine ...windows.Errno) error {
	group, err := windows.CreateWellKnownSid(id)
	if err != nil {
		return err
	}
	name, _, _, err := group.LookupAccount("") // the name depends on the language of Windows
	if err != nil {
		return err
	}
	group16, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	// Level 0 is a list of LOCALGROUP_MEMBERS_INFO_0, which holds nothing but a pointer to a SID.
	code, _, _ := call.Call(0, uintptr(unsafe.Pointer(group16)), 0, uintptr(unsafe.Pointer(&member)), 1)
	if code != 0 && !slices.Contains(fine, windows.Errno(code)) {
		return windows.Errno(code)
	}
	return nil
}

const everybodyReads = "(A;;FR;;;BU)"

func allow(rights string, who *windows.SID) string { return fmt.Sprintf("(A;;%s;;;%s)", rights, who) }

func writePrivate(path string, content []byte, service *windows.SID, rights string) error {
	return writeFor(path, content, allow(rights, service))
}

// writeFor locks the file before putting anything in it: only administrators can use it, and who is in more. A file that has this
// content already is not written again.
func writeFor(path string, content []byte, more string) error {
	now, err := os.ReadFile(path)
	isSame := err == nil && bytes.Equal(now, content)
	if !isSame {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			return err
		}
	}
	acl, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)" + more)
	if err != nil {
		return err
	}
	dacl, _, err := acl.DACL()
	if err != nil {
		return err
	}
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
	if err != nil || isSame {
		return err
	}
	return os.WriteFile(path, content, 0o600)
}

// notConnected has the log in it, which can have the address of the VPS.
type notConnected struct{ path, log string }

func (e notConnected) Error() string {
	return fmt.Sprintf("It is installed, but the service does not work yet. It keeps trying. This is its log, %s:\n%s", e.path, e.log)
}

// withoutLog is for the updater: its reason goes to the dashboard, and to a file that everybody on this PC can read.
func withoutLog(err error) error {
	if e := (notConnected{}); errors.As(err, &e) {
		return fmt.Errorf("The new VPS Agent did not reach the VPS and Hyper-V. More is in %s, for administrators", e.path)
	}
	return err
}

// waitForConnection follows the log until the service has written want into it: that it reached both a VPS and Hyper-V.
func waitForConnection(path, want string) error {
	var text string
	for range 120 { // the VPS may be getting a new address
		time.Sleep(time.Second)
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if text = string(raw); strings.Contains(text, want) {
			return nil
		}
	}
	return notConnected{path, text}
}

func uninstall(screen *terminal.Screen) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := programDir()
	if err != nil {
		return err
	}
	if isInstalled(self, dir) { // Windows does not delete a program that runs, so this would stop halfway
		return errors.New("This is the installed copy, which cannot delete itself. Copy vps-agent.exe to another folder, and run it there")
	}
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	if err := removeService(manager, filepath.Join(dir, "vps-agent.exe")); err != nil {
		return err // it still works, so it still needs its files
	}
	isLater, err := removeProfile(elevate.ServiceSID(serviceName))
	if err = errors.Join(patiently(func() error { return os.RemoveAll(dir) }), err); err != nil {
		return err
	}
	rows := []terminal.Row{{Text: "The virtual machine stays as it is."}}
	if isLater {
		rows = append(rows, terminal.Row{Text: "Windows still has the profile of the service open. It deletes it when you restart Windows."})
	}
	screen.Success("VPS Agent is removed", rows...)
	return nil
}
