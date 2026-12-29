//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

func programDir() (string, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return filepath.Join(files, "VPS Agent"), err
}

// install also updates an existing installation, and then keeps its key and limits unless new ones are given.
func install(screen *terminal.Screen, o options) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := programDir()
	if err != nil {
		return err
	}
	if isInstalled(self, dir) {
		return errors.New("This is the installed copy. Open vps-agent.exe in the folder that you copied to this PC")
	}
	newKey := filepath.Join(filepath.Dir(self), keyFile)
	key, err := readKey(newKey, filepath.Join(dir, keyFile))
	if err != nil {
		return err
	}

	const installing, connecting, joining = "Install VPS Agent", "Connect to the VPS", "Bring the VPS into your home network"
	steps := screen.Steps(installing, connecting, joining)
	defer steps.End()
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	var settings agent.Settings
	var service *mgr.Service
	err = steps.Run(installing, func(*terminal.Step) (err error) {
		settings, service, err = replaceService(manager, dir, self, key, o)
		return err
	})
	if err != nil {
		return err
	}
	defer service.Close()
	logPath := filepath.Join(dir, logFile)
	if err := steps.Run(connecting, func(*terminal.Step) error { return waitForConnection(logPath) }); err != nil {
		return err
	}
	vm, err := hyperV(dir, settings.VMName)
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
			terminal.Row{Text: fmt.Sprintf("The dashboard may give %s up to %d vCPU and %d GB of memory. You change that on its page Host.", settings.VMName, settings.LimitCPU, settings.LimitMemoryGB)})
	}
	return nil
}

func isInstalled(self, dir string) bool { return strings.EqualFold(filepath.Dir(self), dir) }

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

// replaceService puts the files in place and starts the service with them.
func replaceService(manager *mgr.Mgr, dir, self string, key []byte, o options) (settings agent.Settings, service *mgr.Service, err error) {
	fail := func(err error) (agent.Settings, *mgr.Service, error) { return settings, nil, err }
	if err := os.MkdirAll(dir, 0o755); err != nil { // Program Files: only administrators can write here
		return fail(err)
	}
	// Before the old service stops, because this is where a wrong option shows.
	settings, err = newSettings(dir, o)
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
	program, err := os.ReadFile(self)
	if err != nil {
		return fail(err)
	}
	exe := filepath.Join(dir, "vps-agent.exe")
	if err := errors.Join(os.WriteFile(exe, program, 0o755), os.WriteFile(filepath.Join(dir, scriptFile), agent.Script, 0o644)); err != nil {
		return fail(err)
	}
	raw, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(dir, settingsFile), raw, 0o644); err != nil {
		return fail(err)
	}

	service, err = registerService(manager, exe)
	if err != nil {
		return fail(err)
	}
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
	if err := changeGroups(procNetLocalGroupAddMembers, sid, windows.ERROR_MEMBER_IN_ALIAS); err != nil {
		return fail(fmt.Errorf("Could not give the service its rights: %w", err))
	}
	learned := learnedAddresses(filepath.Join(dir, keyFile), key)
	// The service may read its key file, and note new addresses of the VPS in a file of their own. Nobody else but administrators can open them.
	if err := writePrivate(filepath.Join(dir, keyFile), key, sid, "FR"); err != nil {
		return fail(err)
	}
	if err := writePrivate(tunnel.AddressesFile(filepath.Join(dir, keyFile)), learned, sid, "FRFW"); err != nil {
		return fail(err)
	}
	if err := writePrivate(filepath.Join(dir, logFile), nil, sid, "FRFW"); err != nil {
		return fail(err)
	}
	if err := service.Start(); err != nil {
		return fail(fmt.Errorf("Could not start the service: %w", err))
	}
	return settings, service, nil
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

// joinHomeNetwork goes back to the old network when the VPS cannot be reached on the new one.
func joinHomeNetwork(vm agent.HyperV, manager *mgr.Mgr, service *mgr.Service, logPath string) error {
	reconnect := func() error {
		if err := errors.Join(stopService(manager), os.Truncate(logPath, 0)); err != nil {
			return err
		}
		if err := service.Start(); err != nil {
			return err
		}
		return waitForConnection(logPath)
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
	work, err := os.MkdirTemp(dir, "new-")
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

func chooseSettings(dir string, o options) (agent.Settings, error) {
	var s agent.Settings
	if raw, err := os.ReadFile(filepath.Join(dir, settingsFile)); err == nil {
		if err := json.Unmarshal(raw, &s); err != nil {
			return s, err
		}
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
)

// changeGroups calls a Windows function that adds a member to, or removes one from, the groups that the service needs.
func changeGroups(call *windows.LazyProc, member *windows.SID, already windows.Errno) error {
	return errors.Join(
		changeGroup(call, windows.WinBuiltinHyperVAdminsSid, member, already),
		changeGroup(call, windows.WinBuiltinPerfMonitoringUsersSid, member, already), // to read the temperature
	)
}

func changeGroup(call *windows.LazyProc, id windows.WELL_KNOWN_SID_TYPE, member *windows.SID, already windows.Errno) error {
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
	if code != 0 && windows.Errno(code) != already {
		return windows.Errno(code)
	}
	return nil
}

// writePrivate locks the file before putting anything in it. A file that has this content already is not written again.
func writePrivate(path string, content []byte, service *windows.SID, rights string) error {
	now, err := os.ReadFile(path)
	isSame := err == nil && bytes.Equal(now, content)
	if !isSame {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			return err
		}
	}
	acl, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;%s;;;%s)", rights, service))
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

// waitForConnection follows the log until the service reached both the VPS and Hyper-V.
func waitForConnection(path string) error {
	var text string
	for range 120 { // the VPS may be getting a new address
		time.Sleep(time.Second)
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if text = string(raw); strings.Contains(text, agent.ConnectedLog) {
			return nil
		}
	}
	return fmt.Errorf("It is installed, but the service does not work yet. It keeps trying. This is its log, %s:\n%s", path, text)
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
	if err := stopService(manager); err != nil {
		return err
	}
	// The account disappears with the service, so take away its rights first.
	if sid, _, _, err := windows.LookupSID("", account); err == nil {
		if err := changeGroups(procNetLocalGroupDelMembers, sid, windows.ERROR_MEMBER_NOT_IN_ALIAS); err != nil {
			return err
		}
	}
	if service, err := manager.OpenService(serviceName); err == nil {
		defer service.Close()
		if err := service.Delete(); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	screen.Success("VPS Agent is removed", terminal.Row{Text: "The virtual machine stays as it is."})
	return nil
}
