//go:build windows

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"vps-control/internal/agent"
	"vps-control/internal/config"
	"vps-control/internal/release"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

const (
	// usualMAC lets the settings in the modem survive a new installation.
	usualMAC = "00155D010401"

	// inTerminal works everywhere. Without .cmd, PowerShell refuses to run it on most PCs.
	inTerminal = "npx.cmd @nhatprx/vps-controller"

	gigabyte    = 1 << 30
	leastMemory = 8 // GB
)

// plan is what the owner decided. It outlives the restart of Windows in a file that only administrators can read.
type plan struct {
	Name string `json:"name"` // of the virtual machine
	setup.Server
	Drive string `json:"drive"` // the letter
}

type installer struct {
	screen     *terminal.Screen
	dir        string // private to administrators
	powerShell string
	script     []byte // setup.ps1. Tests put a guard around it
	pc         pc
}

func newMachine(screen *terminal.Screen) machine {
	in, err := newInstaller(screen)
	if err != nil { // Windows always knows its own folders
		panic(err)
	}
	return in
}

// isHere works without administrator rights, which the folder of setup needs to be opened.
func (in installer) isHere() bool {
	hasEntry, _ := in.pc.machine.has(appsKey)
	return hasEntry || exists(in.dir) || exists(in.agentDir()) || in.hasConnect()
}

func (in installer) needsRights() bool { return true }

func (in installer) hasConnect() bool {
	folder, err := connectDir()
	return err == nil && exists(filepath.Join(folder, "vps-connect.exe"))
}

func (in installer) status() []terminal.Row {
	installed, err := in.pc.machine.value(appsKey, "DisplayVersion")
	if err != nil || installed == "" {
		installed = "not known"
	}
	if in.isUnfinished() {
		installed += ", but the installation did not get to its end"
	}
	service, err := in.pc.service(agentService)
	if err != nil {
		service = err.Error()
	}
	connect := "not installed for you"
	if in.hasConnect() {
		connect = "installed"
	}
	return []terminal.Row{
		{Name: "Installed", Text: "version " + installed},
		{Name: "VPS Agent", Text: cmp.Or(service, "not installed")},
		{Name: "VPS Connect", Text: connect},
	}
}

// open goes through Explorer, which has no administrator rights to pass on to the browser.
func (in installer) open(address string) error {
	cmd := exec.Command("explorer.exe", address)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // it reports failure even when it worked
	return nil
}

// connect has nothing to do unless this program has administrator rights, which VPS Connect must not get.
func (in installer) connect(ctx context.Context, keyFile string) (isDone bool, err error) {
	if !in.pc.isElevated() {
		return false, nil
	}
	var key []byte
	if keyFile != "" {
		if key, err = os.ReadFile(keyFile); err != nil {
			return true, err
		}
		if _, err := tunnel.ParseClient(string(key)); err != nil {
			return true, err
		}
	}
	const connecting = "Connect this PC to the VPS"
	steps := in.screen.Steps(connecting)
	defer steps.End()
	return true, steps.Run(connecting, func(step *terminal.Step) error { return openConnect(ctx, string(key), step) })
}

// removeCommand is what to type into PowerShell to start over.
func (in installer) removeCommand() string { return fmt.Sprintf(`  & "%s" delete`, in.pc.self) }

// prepare makes the folder of setup. Only what installs something calls this, and only when nothing speaks against it any
// more: by this folder, isHere knows that an installation has begun.
func (in installer) prepare() error { return in.pc.privateDir(in.dir, "") }

func (in installer) add(ctx context.Context, o options) error {
	if o.port != 0 {
		return errors.New("--port is for Linux and macOS. On Windows the VPS has an address of its own in your network")
	}
	return in.run(ctx, false)
}

func (in installer) resume(ctx context.Context) error { return in.run(ctx, true) }

func (in installer) run(ctx context.Context, resume bool) error {
	if exists(in.dir) { // nobody shall answer all questions before he hears that the folder is not ours
		if err := in.prepare(); err != nil {
			return err
		}
	}
	screen := in.screen
	screen.Card(product, release.Version, terminal.Row{Text: "Your own server, on this PC."})
	p, hasPlan := plan{Name: usualName}, false
	if resume {
		var err error
		if p, hasPlan, err = in.savedPlan(); err != nil {
			return err
		}
	}
	facts, drives, isMade, err := in.look(ctx, p)
	if err != nil {
		return err
	}
	if isMade && hasPlan && exists(in.key(p, "")) && !exists(in.key(p, addressFile)) {
		// It was cut off while the machine was made, so nobody has ever used it. See also setup.ClearFailedTry.
		if err := in.do(ctx, request{Action: "remove", Name: p.Name, Folders: in.homes()}, nil); err != nil {
			return fmt.Errorf("Could not take away what the last try has left: %w", err)
		}
		if facts, drives, isMade, err = in.look(ctx, p); err != nil {
			return err
		}
	}
	if isMade {
		_ = os.Remove(in.planFile())
		return in.goOn(ctx, p)
	}
	if resume && !hasPlan && exists(in.key(p, windowsKey)) && !facts.HyperV { // so nobody knows whether the machine is there
		screen.Say("Hyper-V is off", "Without it, the VPS cannot run. Setup turns it on again. After the restart it goes on where it stopped.")
		return in.enableHyperV(ctx)
	}
	if resume && !hasPlan && exists(in.key(p, windowsKey)) { // the machine was deleted by hand, or a removal was cut off
		screen.Say("The virtual machine of the last try is gone", "So the installation begins again. If you gave the machine another name in Hyper-V Manager, close this window and give it its old name back.")
	} else if resume && !hasPlan { // somebody has removed it, and the task was still there
		return cmp.Or(errors.Join(in.forget(ctx), in.markFinished()), errors.New("There is no installation to go on with. The command add makes a VPS"))
	}
	if err := facts.fits(); err != nil {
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
	done, err := in.takeOver()
	if err != nil {
		return err
	}
	defer done()
	if err := in.begin(ctx, p, facts); err != nil {
		return err
	}
	if !facts.HyperV {
		return in.enableHyperV(ctx)
	}
	return in.install(ctx, p, facts, drive)
}

// begin comes before the first change of Windows. Whatever stops the installation after this, it can go on, and Windows
// has it in the list of installed apps, so that it can be removed too.
func (in installer) begin(ctx context.Context, p plan, f facts) error {
	if err := in.prepare(); err != nil {
		return err
	}
	if err := in.recordComputer(ctx, f); err != nil {
		return err
	}
	if err := in.savePlan(p); err != nil {
		return err
	}
	if err := in.register(); err != nil {
		return fmt.Errorf("Could not put VPS Control into the list of installed apps: %w", err)
	}
	return in.markUnfinished()
}

// The plan stays until there is a virtual machine. From then on, its keys say that something is still to do.
func (in installer) planFile() string { return filepath.Join(in.dir, "plan.json") }

func (in installer) savePlan(p plan) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return replaceFile(in.planFile(), raw)
}

// savedPlan leaves everything open that is not in the file, and then somebody is asked again.
func (in installer) savedPlan() (p plan, isThere bool, err error) {
	raw, err := os.ReadFile(in.planFile())
	if errors.Is(err, fs.ErrNotExist) {
		return plan{Name: usualName}, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if json.Unmarshal(raw, &p) != nil || p.Name != usualName { // damaged
		p = plan{Name: usualName}
	}
	return p, true, nil
}

const newFile = ".new" // the end of a file that is not complete yet

// replaceFile leaves the old file or the new one, also when the power goes. Only administrators can read it.
func replaceFile(path string, content []byte) error {
	file, err := os.OpenFile(path+newFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(path+newFile, path)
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

// unfinished is a value next to our entry in the list of apps, because everybody can read it there.
const unfinished = "Unfinished"

func (in installer) isUnfinished() bool {
	isMarked, _ := in.pc.machine.hasValue(appsKey, unfinished)
	return isMarked || slices.ContainsFunc([]string{in.planFile(), in.key(plan{Name: usualName}, windowsKey)}, func(path string) bool {
		_, err := os.Lstat(path) // versions before 1.0.0 left only these, and without administrator rights nobody can see them
		return err == nil
	})
}

func (in installer) markUnfinished() error {
	key, err := in.pc.machine.open(appsKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetDWordValue(unfinished, 1)
}

func (in installer) markFinished() error { return in.pc.machine.deleteValue(appsKey, unfinished) }

// goOn is for a computer that has the VPS already.
func (in installer) goOn(ctx context.Context, p plan) error {
	if !exists(in.key(p, windowsKey)) {
		return cmp.Or(in.markFinished(), errors.New("This PC has a VPS already, and cannot have several yet. To bring its programs up to date, use the command update"))
	}
	done, err := in.takeOver()
	if err != nil {
		return err
	}
	defer done()
	if err := in.do(ctx, request{Action: "start", Name: p.Name}, nil); err != nil {
		return err
	}
	steps := in.screen.Steps(stepInside, stepWindows)
	defer steps.End()
	return in.finish(ctx, p, steps)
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
	real, err := newPC()
	return installer{screen, filepath.Join(files, product), filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), setup.Script, real}, err
}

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
	handle, isOurs, err := openFolder(path, windows.WRITE_DAC)
	if err != nil {
		return errors.Join(strange, err)
	}
	defer windows.CloseHandle(handle)
	if !isOurs {
		return strange
	}
	dacl, _, err := acl.DACL()
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// openFolder also says whether the folder is a real one that administrators made.
func openFolder(path string, access uint32) (handle windows.Handle, isOurs bool, err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false, err
	}
	handle, err = windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES|access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, false, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer func() {
		if err != nil {
			windows.CloseHandle(handle)
		}
	}()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return 0, false, err
	}
	security, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return 0, false, err
	}
	owner, _, err := security.Owner()
	if err != nil {
		return 0, false, err
	}
	isLink := info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	isFolder := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	return handle, !isLink && isFolder && owner.IsWellKnown(windows.WinBuiltinAdministratorsSid), nil
}

// isOurs is false for a folder that somebody else has prepared. this is the folder that the answer is about, because there
// can be another one at that path a moment later.
func isOurs(path string) (this os.FileInfo, isOurs bool, err error) {
	handle, isOurs, err := openFolder(path, 0)
	if err != nil {
		return nil, false, err
	}
	folder := os.NewFile(uintptr(handle), path)
	defer folder.Close()
	this, err = folder.Stat()
	return this, isOurs && err == nil, err
}

type request struct {
	Action    string   `json:"action"`
	Name      string   `json:"name,omitempty"`
	ID        string   `json:"id,omitempty"`
	Folders   []string `json:"folders,omitempty"`  // everything below them is ours
	Programs  []string `json:"programs,omitempty"` // of rules of the firewall
	Program   string   `json:"program,omitempty"`
	Folder    string   `json:"folder,omitempty"`
	Image     string   `json:"image,omitempty"`
	CD        string   `json:"cd,omitempty"`
	Pipe      string   `json:"pipe,omitempty"`
	MAC       string   `json:"mac,omitempty"`
	CPU       int      `json:"cpu,omitempty"`
	StartupGB int      `json:"startupGB,omitempty"`
	MinGB     int      `json:"minGB,omitempty"`
	MaxGB     int      `json:"maxGB,omitempty"`
	DiskGB    int      `json:"diskGB,omitempty"`
	AutoStart string   `json:"autoStart,omitempty"` // Start or Nothing
}

// do runs the script from a new folder each time. So nothing stays behind, and with administrator rights it never runs a
// file that somebody could write without them.
func (in installer) do(ctx context.Context, r request, into any) error {
	dir, err := in.pc.newFolder()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "setup.ps1")
	if err := os.WriteFile(script, in.script, 0o600); err != nil {
		return err
	}
	return agent.RunScript(ctx, in.powerShell, script, r, into)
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
	Feature        string `json:"feature"` // the state of Hyper-V, such as EnablePending before the restart
	Virtualization bool   `json:"virtualization"`
	HyperV         bool   `json:"hyperV"`
	Cables         int    `json:"cables"`
	OtherUser      bool   `json:"otherUser"`
	IsArm          bool   `json:"arm"`
	IsShared       bool   `json:"-"` // a cable, by a switch of Hyper-V. Known only once that runs
}

func (f facts) memoryGB() int { return int((f.Memory + gigabyte/2) / gigabyte) }

func (in installer) check(ctx context.Context) (facts, error) {
	var f facts
	if err := in.do(ctx, request{Action: "facts"}, &f); err != nil {
		return f, err
	}
	switch {
	case f.IsArm: // this program starts there as well, because Windows translates it
		return f, errors.New("This PC has an ARM processor. Its Hyper-V cannot run this VPS, which needs one from Intel or AMD")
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
func (f facts) fits() error {
	if f.Cables == 0 {
		// Over Wi-Fi most access points refuse a second computer, and Hyper-V's own network changes with every restart.
		return errors.New("This PC has no network cable. Connect it to your router with one, then try again")
	}
	if f.Cables > 1 && !f.IsShared { // hyperv.ps1 cannot know which one to take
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
	in.screen.Say("Windows has to restart once", "Save your work first. After you sign in again, this setup goes on by itself. If it does not, type this into a terminal:\n  "+inTerminal)
	in.screen.Wait("Press Enter to restart now.")
	if err := in.pc.restart(); err != nil {
		return err
	}
	time.Sleep(time.Minute)
	return nil
}
