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
	"vps-control/internal/terminal"
)

const (
	usualName = "vps"
	// usualMAC lets the settings in the modem survive a new installation. A second VPS gets another one.
	usualMAC = "00155D010401"

	gigabyte    = 1 << 30
	leastMemory = 8 // GB
)

// version is set by deploy/release.sh.
var version string

//go:embed payload
var payload embed.FS

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// plan is what the owner decided. It outlives the restart of Windows in a file that only administrators can read.
type plan struct {
	Name string `json:"name"` // of the virtual machine
	setup.Server
	Drive string `json:"drive"` // the letter
}

// isTrial says that this VPS is only for trying out: the programs on Windows stay with the main one.
func (p plan) isTrial() bool { return p.Name != usualName }

type installer struct {
	screen     *terminal.Screen
	dir        string // private to administrators
	powerShell string
}

type options struct {
	name           string
	resume, remove bool
}

func readOptions(args []string) (options, error) {
	var o options
	flags := flag.NewFlagSet("vps-setup", flag.ContinueOnError)
	flags.StringVar(&o.name, "name", usualName, "name of the virtual machine; with another name it is only a VPS for trying out")
	flags.BoolVar(&o.resume, "resume", false, "continue after Windows has restarted")
	flags.BoolVar(&o.remove, "remove", false, "remove the VPS called -name, all of its data and the programs on Windows")
	if err := flags.Parse(args); err != nil {
		return o, err // it has said why
	}
	if flags.NArg() > 0 { // -remove vps-test would mean the main one
		err := fmt.Errorf("%q is not an option. The name of a VPS goes after -name", flags.Arg(0))
		fmt.Fprintln(flags.Output(), err)
		return o, err
	}
	return o, nil
}

func main() {
	o, err := readOptions(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		os.Exit(2)
	}
	if elevate.IsNeeded() { // started with a double click
		err := elevate.Again()
		if err == nil {
			return // the other window goes on
		}
		end(terminal.Open(product), fmt.Errorf("Setup needs administrator rights. Open it again, and press Yes when Windows asks (%w)", err))
	}
	screen := terminal.Open(product)
	end(screen, run(screen, o))
}

const product = "VPS Control"

func end(screen *terminal.Screen, err error) {
	code := 0
	if err != nil {
		screen.Fail("Setup stopped", err)
		code = 1
	}
	screen.Wait("Press Enter to close.")
	screen.Close()
	os.Exit(code)
}

// removeCommand is what to type into PowerShell, as administrator, to start over.
func removeCommand(name string) string {
	self, err := os.Executable()
	if err != nil {
		self = "vps-setup.exe"
	}
	return fmt.Sprintf(`  & "%s" -remove -name %s`, self, name)
}

func run(screen *terminal.Screen, o options) error {
	if err := checkName(o.name); err != nil {
		return err
	}
	in, err := newInstaller(screen)
	if err != nil {
		return err
	}
	if o.remove {
		return in.remove(context.Background(), plan{Name: o.name})
	}
	return in.run(context.Background(), o.name, o.resume)
}

func checkName(name string) error {
	if !validName.MatchString(name) {
		return errors.New("The name can only have small letters, digits and hyphens")
	}
	// The folder of the VPS would be the keys of another one, see key and driveFile.
	if strings.HasPrefix(name, "keys-") || strings.HasPrefix(name, "drive-") {
		return errors.New("The name cannot begin with keys- or drive-")
	}
	return nil
}

func (in installer) run(ctx context.Context, name string, resume bool) error {
	screen := in.screen
	screen.Card(product, version, terminal.Row{Text: "Your own server, on this PC."})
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
	facts, drives, exists, err := in.look(ctx, p)
	if err != nil {
		return err
	}
	if exists {
		_ = os.Remove(saved)
		return in.manage(ctx, p)
	}
	if err := facts.fits(p); err != nil {
		return err
	}
	if p.Server.Name == "" {
		if p.Server.Name, err = in.askName(); err != nil {
			return err
		}
	}
	drive, err := in.chooseDrive(drives, p)
	if err != nil {
		return err
	}
	p.Drive = drive.Letter
	if p.RootHash == "" {
		passwords, err := in.askPasswords(&p)
		if err != nil {
			return err
		}
		screen.Card("Ready", "", terminal.Row{Name: "Name", Text: p.Server.Name}, terminal.Row{Name: "Drive", Text: drive.Letter + ":  " + drive.String()},
			terminal.Row{Name: "Passwords", Text: passwords})
		screen.Wait("Press Enter to install, or close this window to stop.")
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
	return in.install(ctx, p, facts, drive)
}

const usualServer = "vps"

func (in installer) askName() (string, error) {
	in.screen.Say("Name your server", "It is shown in the dashboard. Small letters, digits and hyphens. Press Enter for "+usualServer+".")
	for {
		name, err := in.screen.Ask("Name")
		if err != nil {
			return "", err
		}
		if name == "" {
			return usualServer, nil
		}
		if err := setup.CheckName(name); err == nil {
			return name, nil
		} else {
			in.screen.Warn(err.Error())
		}
	}
}

// askPasswords also returns what to say about them.
func (in installer) askPasswords(p *plan) (summary string, err error) {
	in.screen.Say("Password of the dashboard", "For signing in with your browser. Write it down: nobody can show it to you again.")
	dashboard, err := in.screen.NewPassword(config.MinPasswordLength, setup.MaxRootPassword, "")
	if err != nil {
		return "", err
	}
	in.screen.Say("Password of root", "For signing in at the window of the VPS in Hyper-V Manager, if the dashboard ever fails. It does not work over the network.")
	root, err := in.screen.NewPassword(config.MinPasswordLength, setup.MaxRootPassword, "Press Enter to use the same one.")
	if err != nil {
		return "", err
	}
	summary = "one for the dashboard, one for root"
	if root == "" {
		root, summary = dashboard, "the same one for the dashboard and for root"
	}
	p.PasswordHash = config.HashPassword(dashboard)
	p.RootHash, err = setup.HashRoot(root)
	return summary, err
}

// look finds out what this PC is, and whether it has this VPS already.
func (in installer) look(ctx context.Context, p plan) (f facts, drives []drive, exists bool, err error) {
	const checking = "Check this PC"
	steps := in.screen.Steps(checking)
	defer steps.End()
	err = steps.Run(checking, func(step *terminal.Step) (err error) {
		if f, err = in.check(ctx); err != nil {
			return err
		}
		step.Result(fmt.Sprintf("%d threads, %d GB memory", f.Threads, f.memoryGB()))
		if f.HyperV {
			step.Detail("Waiting for Hyper-V")
			// From here on the task has done its work, whatever happens next.
			if err := errors.Join(in.do(ctx, request{Action: "ready"}, nil), in.forget(ctx)); err != nil {
				return err
			}
			if exists, err = in.exists(ctx, p.Name); err != nil || exists {
				return err
			}
			if err := in.do(ctx, request{Action: "shared"}, &f.IsShared); err != nil {
				return err
			}
		}
		step.Detail("Looking at the drives")
		return in.do(ctx, request{Action: "drives"}, &drives)
	})
	return f, drives, exists, err
}

// manage is for a computer that has this VPS already.
func (in installer) manage(ctx context.Context, p plan) error {
	goOn := terminal.Option{Name: "Update", Detail: "the programs on Windows. The VPS stays as it is"}
	if _, err := os.Stat(in.key(p, windowsKey)); err == nil {
		goOn = terminal.Option{Name: "Continue", Detail: "the installation that did not get to its end"}
	}
	in.screen.Say("This PC has a VPS already", "What do you want to do? Use the arrows, then Enter.")
	chosen, err := in.screen.Choose([]terminal.Option{goOn, {Name: "Remove", Detail: "the VPS with all of its data, and everything that setup installed"}, {Name: "Nothing", Detail: "close this window"}})
	switch {
	case err != nil || chosen == 2:
		return err
	case chosen == 1:
		return in.remove(ctx, p)
	}
	return in.again(ctx, p)
}

// again finishes an installation that broke off, or updates.
func (in installer) again(ctx context.Context, p plan) error {
	if _, err := os.Stat(in.key(p, windowsKey)); err == nil {
		if err := in.do(ctx, request{Action: "start", Name: p.Name}, nil); err != nil {
			return err
		}
		steps := in.screen.Steps(stepInside, lastStep(p))
		defer steps.End()
		return in.finish(ctx, p, steps)
	}
	return in.update(ctx, p)
}

func newInstaller(screen *terminal.Screen) (installer, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return installer{}, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return installer{}, err
	}
	in := installer{screen, filepath.Join(files, "VPS Control"), filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")}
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
	strange := fmt.Errorf("This setup did not make the folder %s. Rename or delete it, then try again", path)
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
	Cables         int    `json:"cables"`
	OtherUser      bool   `json:"otherUser"`
	IsShared       bool   `json:"-"` // a cable, by a switch of Hyper-V. Known only once that runs
}

func (f facts) memoryGB() int { return int((f.Memory + gigabyte/2) / gigabyte) }

func (in installer) check(ctx context.Context) (facts, error) {
	var f facts
	if err := in.do(ctx, request{Action: "facts"}, &f); err != nil {
		return f, err
	}
	switch {
	case strings.HasPrefix(f.Edition, "Core"):
		return f, errors.New("Windows Home has no Hyper-V. This needs Windows Pro")
	case f.OtherUser:
		return f, errors.New("The person who uses this PC now is not an administrator. Sign in to Windows as an administrator, then try again")
	case !f.Virtualization:
		return f, errors.New("Virtualization is off. Turn on Intel VT-x or AMD-V (SVM) in the BIOS, then try again")
	case f.memoryGB() < leastMemory:
		return f, fmt.Errorf("This PC needs at least %d GB of memory", leastMemory)
	}
	return f, nil
}

// fits is asked only before a new VPS is made.
func (f facts) fits(p plan) error {
	if f.Cables == 0 && !p.isTrial() {
		// Over Wi-Fi most access points refuse a second computer, and Hyper-V's own network changes with every restart.
		return errors.New("This PC has no network cable. Connect it to your router with one, then try again")
	}
	if f.Cables > 1 && !f.IsShared && !p.isTrial() { // hyperv.ps1 cannot know which one to take
		return fmt.Errorf("This PC has %d network cables connected, and setup cannot know which one leads to your router. Unplug the others until setup is done, then try again", f.Cables)
	}
	return nil
}

func (in installer) enableHyperV(ctx context.Context) error {
	const enabling = "Turn on Hyper-V"
	steps := in.screen.Steps(enabling)
	defer steps.End()
	err := steps.Run(enabling, func(step *terminal.Step) error {
		step.Detail("This is a part of Windows. It takes a few minutes")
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
		return in.do(ctx, request{Action: "resume", Program: program}, nil)
	})
	steps.End()
	if err != nil {
		return err
	}
	in.screen.Say("Windows has to restart once", "Save your work first. After you sign in again, this setup goes on by itself.")
	in.screen.Wait("Press Enter to restart now.")
	if err := exec.Command("shutdown.exe", "/r", "/t", "3").Run(); err != nil {
		return err
	}
	time.Sleep(time.Minute)
	return nil
}
