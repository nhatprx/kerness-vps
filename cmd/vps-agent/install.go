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
	"vps-control/internal/tunnel"
)

type options struct {
	vm            string
	cpu, memoryGB int // 0 leaves the choice to defaultLimits
}

// elevate starts this program again with the administrator prompt.
func elevate() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(self)
	if err != nil {
		return err
	}
	args, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(os.Args[1:]))
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, args, nil, windows.SW_SHOWNORMAL)
}

func programDir() (string, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return filepath.Join(files, "VPS Agent"), err
}

// install also updates an existing installation, and then keeps its key and limits unless new ones are given.
func install(o options) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	source := filepath.Dir(self)
	dir, err := programDir()
	if err != nil {
		return err
	}
	if strings.EqualFold(source, dir) {
		return errors.New("đây là bản đã cài. Hãy mở vps-agent.exe trong thư mục vừa chép sang")
	}
	newKey := filepath.Join(source, keyFile)
	key, err := os.ReadFile(newKey)
	if errors.Is(err, fs.ErrNotExist) {
		key, err = os.ReadFile(filepath.Join(dir, keyFile))
	}
	if err != nil {
		return fmt.Errorf("không có file %s cạnh chương trình này: %w", keyFile, err)
	}
	if _, err := tunnel.ParseClient(string(key)); err != nil {
		return err
	}

	fmt.Println("Đang cài VPS Agent…")
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	if err := stopService(manager); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { // Program Files: only administrators can write here
		return err
	}
	program, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	exe := filepath.Join(dir, "vps-agent.exe")
	if err := errors.Join(os.WriteFile(exe, program, 0o755), os.WriteFile(filepath.Join(dir, scriptFile), agent.Script, 0o644)); err != nil {
		return err
	}
	settings, err := chooseSettings(dir, o)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, settingsFile), raw, 0o644); err != nil {
		return err
	}

	service, err := registerService(manager, exe)
	if err != nil {
		return err
	}
	defer service.Close()
	sid, _, _, err := windows.LookupSID("", account)
	if err != nil {
		return fmt.Errorf("tìm tài khoản của dịch vụ: %w", err)
	}
	if err := changeGroups(procNetLocalGroupAddMembers, sid, windows.ERROR_MEMBER_IN_ALIAS); err != nil {
		return fmt.Errorf("cấp quyền cho dịch vụ: %w", err)
	}
	// The service may read its key file, and note new addresses of the VPS in a file of their own. Nobody else but administrators can open them.
	if err := writePrivate(filepath.Join(dir, keyFile), key, sid, "FR"); err != nil {
		return err
	}
	if err := writePrivate(tunnel.AddressesFile(filepath.Join(dir, keyFile)), nil, sid, "FRFW"); err != nil {
		return err
	}
	if err := writePrivate(filepath.Join(dir, logFile), nil, sid, "FRFW"); err != nil {
		return err
	}
	if err := service.Start(); err != nil {
		return fmt.Errorf("khởi động dịch vụ: %w", err)
	}
	if err := waitForConnection(filepath.Join(dir, logFile)); err != nil {
		return err
	}
	vm, err := hyperV(dir, settings.VMName)
	if err != nil {
		return err
	}
	if err := joinHomeNetwork(vm, manager, service, filepath.Join(dir, logFile)); err != nil {
		// The agent itself works, so this is no reason to fail.
		fmt.Println("\nChưa đưa được VPS ra mạng nhà, VPS vẫn dùng mạng cũ:", err)
	}
	_ = os.Remove(newKey) // the installed copy is the only one needed
	fmt.Printf("\nXong. Dashboard được phép cấp cho máy ảo %s tối đa %d vCPU và %d GB RAM.\nMở trang Host trên dashboard để chỉnh.\n",
		settings.VMName, settings.LimitCPU, settings.LimitMemoryGB)
	return nil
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
	fmt.Println("Đang đưa VPS ra mạng nhà. Mạng của máy này có thể ngắt vài giây…")
	undo, err := vm.JoinHomeNetwork(context.Background())
	if err != nil || undo == nil {
		return err
	}
	if err := reconnect(); err != nil {
		return errors.Join(err, undo(), reconnect())
	}
	return nil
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
		return s, fmt.Errorf("hãy chọn máy ảo bằng cách chạy: vps-agent.exe -vm TÊN. Hyper-V đang có: %s", strings.Join(names, ", "))
	}
	vm.VMName = s.VMName
	status, _, err := vm.Status(ctx)
	if err != nil {
		return s, err
	}
	// Windows keeps a quarter of its memory, at least 8 GB, and 4 threads.
	hostGB := int((status.HostMemory + 1<<29) >> 30)
	for _, limit := range []struct {
		value              *int
		asked, most, usual int
	}{
		{&s.LimitCPU, o.cpu, status.HostCPU, max(1, status.HostCPU-4)},
		{&s.LimitMemoryGB, o.memoryGB, hostGB, max(1, hostGB-max(8, hostGB/4))},
	} {
		switch {
		case limit.asked < 0 || limit.asked > limit.most:
			return s, fmt.Errorf("giới hạn phải từ 1 đến %d", limit.most)
		case limit.asked > 0:
			*limit.value = limit.asked
		case *limit.value == 0:
			*limit.value = limit.usual
		}
	}
	return s, nil
}

func registerService(manager *mgr.Mgr, exe string) (*mgr.Service, error) {
	service, err := manager.OpenService(serviceName)
	if err != nil {
		service, err = manager.CreateService(serviceName, exe, mgr.Config{
			DisplayName: "VPS Agent", Description: "Cho phép VPS Control đổi CPU và RAM của máy ảo.",
			StartType: mgr.StartAutomatic, ServiceStartName: account,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("đăng ký dịch vụ: %w", err)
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
	return errors.New("dịch vụ cũ không chịu dừng, có thể đang khởi động lại VPS. Hãy thử lại sau vài phút")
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
	fmt.Println("Đang kết nối tới VPS…")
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
	return fmt.Errorf("đã cài, nhưng dịch vụ chưa làm việc được. Nó vẫn tiếp tục thử. Log ở %s:\n%s", path, text)
}

func uninstall() error {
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
	dir, err := programDir()
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	fmt.Println("Đã gỡ VPS Agent. Máy ảo giữ nguyên cấu hình hiện tại.")
	return nil
}
