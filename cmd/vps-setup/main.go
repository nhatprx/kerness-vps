//go:build windows

// Command vps-setup turns a Windows computer into the home of a VPS: Hyper-V, Ubuntu, the dashboard and the
// programs on Windows. Running it again updates those programs.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"vps-control/internal/agent"
	"vps-control/internal/config"
	"vps-control/internal/elevate"
	"vps-control/internal/setup"
)

const (
	usualName = "vps"
	// usualMAC lets the settings in the modem survive a new installation. A second VPS gets another one.
	usualMAC = "00155D010401"

	gigabyte    = 1 << 30
	leastMemory = 8 // GB
	leastDisk   = 60
)

//go:embed payload
var payload embed.FS

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// plan is what the owner decided. It outlives the restart of Windows in a file that only administrators can read.
type plan struct {
	Name         string `json:"name"`
	PasswordHash string `json:"passwordHash"`
}

// isTrial says that this VPS is only for trying out: the programs on Windows stay with the main one.
func (p plan) isTrial() bool { return p.Name != usualName }

type installer struct {
	dir        string // private to administrators
	powerShell string
}

func main() {
	name := flag.String("name", usualName, "tên máy ảo; tên khác thì chỉ tạo VPS để thử")
	resume := flag.Bool("resume", false, "tiếp tục sau khi Windows khởi động lại")
	remove := flag.Bool("remove", false, "xóa VPS có tên ở -name và mọi dữ liệu của nó")
	flag.Parse()
	if elevate.IsNeeded() { // started with a double click
		err := elevate.Again()
		if err == nil {
			return // the other window goes on
		}
		fmt.Println("\nLỗi: cần quyền quản trị viên. Hãy mở lại chương trình và bấm Yes khi Windows hỏi:", err)
		wait("Nhấn Enter để đóng.")
		os.Exit(1)
	}
	if err := run(*name, *resume, *remove); err != nil {
		fmt.Println("\nLỗi:", err)
		wait("Nhấn Enter để đóng.")
		os.Exit(1)
	}
	wait("Nhấn Enter để đóng.")
}

// removeCommand is what to type to start over.
func removeCommand(name string) string {
	self, err := os.Executable()
	if err != nil {
		self = "vps-setup.exe"
	}
	return fmt.Sprintf(`& "%s" -remove -name %s   (trong PowerShell quyền quản trị viên)`, self, name)
}

func wait(message string) {
	fmt.Print("\n" + message)
	fmt.Scanln()
}

func run(name string, resume, remove bool) error {
	if !validName.MatchString(name) {
		return errors.New("tên chỉ gồm chữ thường không dấu, số và dấu gạch ngang")
	}
	in, err := newInstaller()
	if err != nil {
		return err
	}
	ctx := context.Background()
	if remove {
		return in.remove(ctx, name)
	}
	fmt.Println("VPS Control\n===========")
	p := plan{Name: name}
	saved := filepath.Join(in.dir, "plan.json")
	if resume {
		raw, err := os.ReadFile(saved)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
	}
	facts, err := in.check(ctx)
	if err != nil {
		return err
	}
	if facts.HyperV {
		// From here on the task has done its work, whatever happens next.
		if err := errors.Join(in.do(ctx, request{Action: "ready"}, nil), in.forget(ctx)); err != nil {
			return err
		}
		exists, err := in.exists(ctx, p.Name)
		if err != nil {
			return err
		}
		if exists {
			_ = os.Remove(saved)
			return in.again(ctx, p)
		}
	}
	if err := facts.roomFor(p); err != nil {
		return err
	}
	if p.PasswordHash == "" {
		fmt.Println("\nĐặt mật khẩu để vào dashboard. Hãy ghi lại, vì không có cách xem lại.")
		password, err := config.AskPassword(false)
		if err != nil {
			return err
		}
		p.PasswordHash = config.HashPassword(password)
	}
	if !facts.HyperV {
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(saved, raw, 0o600); err != nil {
			return err
		}
		return in.enableHyperV(ctx)
	}
	_ = os.Remove(saved)
	return in.install(ctx, p, facts)
}

// again is for a computer that has this VPS already: finish an installation that broke off, or update.
func (in installer) again(ctx context.Context, p plan) error {
	if _, err := os.Stat(in.key(p, windowsKey)); err == nil {
		fmt.Println("\nLần cài trước chưa xong. Đang làm tiếp…")
		if err := in.do(ctx, request{Action: "start", Name: p.Name}, nil); err != nil {
			return err
		}
		return in.finish(ctx, p)
	}
	return in.update(ctx, p)
}

func newInstaller() (installer, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return installer{}, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return installer{}, err
	}
	in := installer{filepath.Join(files, "VPS Control"), filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")}
	if err := privateDir(in.dir, ""); err != nil {
		return in, err
	}
	return in, os.WriteFile(in.script(), setup.Script, 0o600)
}

func (in installer) script() string { return filepath.Join(in.dir, "setup.ps1") }

// privateDir gives a directory, and all that comes into it, to administrators and Windows itself only.
// more adds to who may use it.
func privateDir(path, more string) error {
	acl, err := windows.SecurityDescriptorFromString("O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)" + more)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: acl}
	attributes.Length = uint32(sizeOfAttributes)
	if err := windows.CreateDirectory(name, &attributes); !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	// Everybody may create folders here, so one that somebody else has prepared is not to be trusted.
	strange := fmt.Errorf("thư mục %s không phải do bộ cài này tạo. Hãy đổi tên hoặc xóa nó rồi chạy lại", path)
	handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.WRITE_DAC|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return errors.Join(strange, err)
	}
	defer windows.CloseHandle(handle)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	existing, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := existing.Owner()
	if err != nil {
		return err
	}
	isLink := info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	isFolder := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if isLink || !isFolder || !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return strange
	}
	dacl, _, err := acl.DACL()
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

type request struct {
	Action    string `json:"action"`
	Name      string `json:"name,omitempty"`
	Program   string `json:"program,omitempty"`
	Folder    string `json:"folder,omitempty"`
	Image     string `json:"image,omitempty"`
	CD        string `json:"cd,omitempty"`
	Pipe      string `json:"pipe,omitempty"`
	MAC       string `json:"mac,omitempty"`
	CPU       int    `json:"cpu,omitempty"`
	StartupGB int    `json:"startupGB,omitempty"`
	MinGB     int    `json:"minGB,omitempty"`
	MaxGB     int    `json:"maxGB,omitempty"`
	DiskGB    int    `json:"diskGB,omitempty"`
	AutoStart string `json:"autoStart,omitempty"` // Start or Nothing
}

func (in installer) do(ctx context.Context, r request, into any) error {
	return agent.RunScript(ctx, in.powerShell, in.script(), r, into)
}

func (in installer) exists(ctx context.Context, name string) (found bool, err error) {
	return found, in.do(ctx, request{Action: "exists", Name: name}, &found)
}

func (in installer) forget(ctx context.Context) error {
	return in.do(ctx, request{Action: "forget"}, nil)
}

type facts struct {
	Edition        string `json:"edition"`
	Memory         int64  `json:"memory"`
	Threads        int    `json:"threads"`
	Virtualization bool   `json:"virtualization"`
	HyperV         bool   `json:"hyperV"`
	FreeDisk       int64  `json:"freeDisk"`
	Cables         int    `json:"cables"`
	OtherUser      bool   `json:"otherUser"`
}

func (f facts) memoryGB() int { return int((f.Memory + gigabyte/2) / gigabyte) }

func (in installer) check(ctx context.Context) (facts, error) {
	fmt.Println("Đang kiểm tra máy…")
	var f facts
	if err := in.do(ctx, request{Action: "facts"}, &f); err != nil {
		return f, err
	}
	switch {
	case strings.HasPrefix(f.Edition, "Core"):
		return f, errors.New("bản Windows Home không có Hyper-V. Cần Windows Pro")
	case f.OtherUser:
		return f, errors.New("người đang dùng máy không phải quản trị viên. Hãy đăng nhập Windows bằng tài khoản quản trị viên rồi chạy lại")
	case !f.Virtualization:
		return f, errors.New("ảo hóa đang tắt trong BIOS. Hãy bật Intel VT-x hoặc AMD-V (SVM) trong BIOS rồi chạy lại")
	case f.memoryGB() < leastMemory:
		return f, fmt.Errorf("máy cần ít nhất %d GB RAM", leastMemory)
	}
	return f, nil
}

// roomFor is asked only before a new VPS is made.
func (f facts) roomFor(p plan) error {
	switch {
	case f.FreeDisk < leastDisk*gigabyte:
		return fmt.Errorf("ổ đĩa Windows cần còn trống ít nhất %d GB", leastDisk)
	case f.Cables == 0 && !p.isTrial():
		// Over Wi-Fi most access points refuse a second computer, and Hyper-V's own network changes with every restart.
		return errors.New("máy này chưa cắm dây mạng. Hãy cắm dây từ modem vào máy rồi chạy lại")
	}
	return nil
}

func (in installer) enableHyperV(ctx context.Context) error {
	fmt.Println("\nĐang bật Hyper-V, mất vài phút…")
	// A copy, since the downloaded file may be gone after the restart, and other programs could change it there.
	self, err := os.Executable()
	if err != nil {
		return err
	}
	program := filepath.Join(in.dir, "vps-setup.exe")
	if !strings.EqualFold(self, program) {
		raw, err := os.ReadFile(self)
		if err != nil {
			return err
		}
		if err := os.WriteFile(program, raw, 0o700); err != nil {
			return err
		}
	}
	if err := in.do(ctx, request{Action: "enable"}, nil); err != nil {
		return err
	}
	if err := in.do(ctx, request{Action: "resume", Program: program}, nil); err != nil {
		return err
	}
	wait("Windows cần khởi động lại một lần. Hãy lưu việc đang làm, rồi nhấn Enter.\nSau khi bạn đăng nhập lại, bộ cài tự chạy tiếp. ")
	if err := exec.Command("shutdown.exe", "/r", "/t", "3").Run(); err != nil {
		return err
	}
	time.Sleep(time.Minute)
	return nil
}

func (in installer) remove(ctx context.Context, name string) error {
	fmt.Printf("Sắp xóa hẳn VPS %q và MỌI dữ liệu bên trong. Gõ lại tên để đồng ý: ", name)
	var typed string
	fmt.Scanln(&typed)
	if typed != name {
		return errors.New("tên không khớp, không xóa gì")
	}
	p := plan{Name: name}
	if err := in.do(ctx, request{Action: "remove", Name: name, Folder: in.folder(p)}, nil); err != nil {
		return err
	}
	if err := errors.Join(os.RemoveAll(in.folder(p)), os.RemoveAll(in.key(p, ""))); err != nil {
		return err
	}
	if !p.isTrial() {
		if err := removeAgent(); err != nil {
			return err
		}
	}
	fmt.Println("Đã xóa.")
	return nil
}
