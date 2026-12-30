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
	wire "vps-control/internal/host"
	"vps-control/internal/hostkey"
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

func (p plan) isMain() bool { return p.Name == usualName }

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

func (in installer) now() (n wire.Now, hasVPS bool) {
	hasEntry, _ := in.pc.machine.has(appsKey)
	return wire.ReadNow(filepath.Join(in.agentDir(), wire.NowFile)), hasEntry || exists(in.dir) || exists(in.agentDir())
}

func (in installer) others() (list []wire.Now) {
	for _, name := range in.othersWithAgent() {
		n := wire.ReadNow(filepath.Join(in.agentFolder(name), wire.NowFile))
		n.Name = name // the file is still empty right after the installation
		list = append(list, n)
	}
	return list
}

func (in installer) hasConnect() bool {
	folder, err := connectDir()
	return err == nil && exists(filepath.Join(folder, "vps-connect.exe"))
}

func (in installer) status() []terminal.Row {
	installed, err := in.pc.machine.value(appsKey, "DisplayVersion")
	if err != nil || installed == "" {
		installed = "not known"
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
		{Name: "Installed", Text: "version " + installed + unfinishedText(in)},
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
		if key, err = in.readKeyFile(keyFile); err != nil {
			return true, err
		}
		if _, err := tunnel.ParseClient(string(key)); err != nil {
			return true, err
		}
	}
	const connecting = "Connect this PC to the VPS"
	steps := in.screen.Steps(connecting)
	defer steps.End()
	return true, steps.Run(connecting, func(step *terminal.Step) error { return in.pc.openConnect(ctx, string(key), firstKey, step) })
}

// removeCommand is what to type into PowerShell to start over.
func (in installer) removeCommand(name string) string {
	return fmt.Sprintf(`  & "%s" delete %s`, in.pc.self, name)
}

// prepare makes the folder of setup. Only what installs something calls this, and only when nothing speaks against it any
// more: by this folder, isHere knows that an installation has begun.
func (in installer) prepare() error { return in.pc.ownDir(in.dir) }

// prepareHome is for the folder on another drive that the last try has used. When it is gone, it stays gone.
func (in installer) prepareHome(p plan) error {
	if home := in.home(p); home != in.dir && exists(home) {
		return in.pc.ownDir(home)
	}
	return nil
}

var errNoPort = errors.New("--port is for Linux and macOS. On Windows the VPS has an address of its own in your network")

func (in installer) add(ctx context.Context, o options, atStop func(putBack func())) error {
	if o.port != 0 {
		return errNoPort
	}
	return in.run(ctx, o.name, false, atStop)
}

func (in installer) resume(ctx context.Context, o options, atStop func(putBack func())) error {
	if o.port != 0 {
		return errNoPort
	}
	return in.run(ctx, cmp.Or(in.unfinished(), usualName), true, atStop)
}

var setupParts = []string{"Computer", "Drive", "Name", "Password", "Spare key", "Ready", "Install"}

func (in installer) run(ctx context.Context, name string, resume bool, atStop func(putBack func())) error {
	unlock, err := in.hold()
	if err != nil {
		return err
	}
	defer func() { unlock() }()
	if exists(in.dir) { // nobody shall answer all questions before he hears that the folder is not ours
		if err := in.prepare(); err != nil {
			return err
		}
	}
	spare := in.newSpareKey(name)
	atStop(func() { spare.cancel() })
	open := func() error { return in.open("http://" + tunnel.LocalHost) }
	// During the questions, nobody holds the computer: they can wait for hours.
	hold := func() (err error) {
		if unlock, err = in.hold(); err != nil {
			unlock = func() {}
		}
		return err
	}
	return spare.end(in.screen, inSetup(in.screen, setupParts, open, func(at func(int)) (*ready, error) {
		return in.setUp(ctx, at, spare, name, resume, func() { unlock() }, hold)
	}))
}

// setUp begins with the computer held. letGo and hold are for the time of the questions.
func (in installer) setUp(ctx context.Context, at func(int), spare *spareKey, name string, resume bool, letGo func(), hold func() error) (*ready, error) {
	const install = 6
	p, hasPlan := plan{Name: name}, false
	var err error
	if resume {
		if p, hasPlan, err = in.savedPlan(); err != nil {
			return nil, err
		}
	}
	facts, drives, isMade, err := in.look(ctx, p)
	if err != nil {
		return nil, err
	}
	if isMade && hasPlan && exists(in.key(p, "")) && !exists(in.key(p, addressFile)) {
		// It was cut off while the machine was made, so nobody has ever used it. See also setup.ClearFailedTry.
		if err := in.do(ctx, request{Action: "remove", Name: p.Name, Folders: in.homes()}, nil); err != nil {
			return nil, fmt.Errorf("Could not take away what the last try has left: %w", err)
		}
		if facts, drives, isMade, err = in.look(ctx, p); err != nil {
			return nil, err
		}
	}
	if isMade {
		if other := in.unfinished(); other == "" || other == p.Name {
			_ = os.Remove(in.planFile())
		}
		at(install)
		return in.goOn(ctx, p)
	}
	if resume && !hasPlan && exists(in.key(p, windowsKey)) && !facts.HyperV { // so nobody knows whether the machine is there
		err := in.screen.Confirm(terminal.Page{Title: "Hyper-V is off", Text: "Without it, the VPS cannot run. Setup turns it on again. After the restart it goes on where it stopped."}, "turn it on")
		if err != nil {
			return nil, err
		}
		at(install)
		return nil, in.enableHyperV(ctx)
	}
	if resume && !hasPlan && exists(in.key(p, windowsKey)) { // the machine was deleted by hand, or a removal was cut off
		err := in.screen.Confirm(terminal.Page{Title: "The virtual machine of the last try is gone", Text: "So the installation begins again. If you gave the machine another name in Hyper-V Manager, press Esc and give it its old name back."}, "begin again")
		if err != nil {
			return nil, err
		}
	} else if resume && !hasPlan { // somebody has removed it, and the task was still there
		return nil, cmp.Or(errors.Join(in.forget(ctx), in.markFinished(p.Name)), errors.New("There is no installation to go on with. The command add makes a VPS"))
	}
	letGo()
	if err := errors.Join(facts.fits(), in.fitsNext(ctx, p, facts)); err != nil {
		return nil, err
	}
	if !p.isMain() {
		p.Server.Name = p.Name
	}
	drives, err = fitting(drives, p)
	if err != nil {
		return nil, err
	}
	chosen := max(0, slices.IndexFunc(drives, func(d drive) bool { return d.Letter == p.Drive }))
	isComplete := drives[chosen].Letter == p.Drive && p.Server.Name != "" && p.RootHash != "" && spare.has(p.HostKey)
	err = askAll(func(i int) { at(i + 1) }, []question{
		{isAnswered: len(drives) == 1 || drives[chosen].Letter == p.Drive, ask: func(canGoBack bool) (err error) {
			i, err := askDrive(spare.window, p, drives, chosen, canGoBack)
			if err == nil {
				chosen = i
			}
			return err
		}},
		{isAnswered: p.Server.Name != "", ask: func(canGoBack bool) error { return askName(spare.window, &p.Server, canGoBack) }},
		{isAnswered: p.RootHash != "", ask: func(canGoBack bool) error { return askPasswords(spare.window, &p.Server, canGoBack) }},
		{isAnswered: spare.has(p.HostKey), ask: func(canGoBack bool) error {
			err := spare.ask(p.Server.Name, canGoBack)
			p.HostKey = spare.public
			return err
		}},
		{isAnswered: isComplete, ask: func(canGoBack bool) error {
			return spare.window.Confirm(readyToInstall(canGoBack), "install", in.summary(p, facts, drives[chosen], spare.saved)...)
		}},
	})
	if err != nil {
		return nil, err
	}
	p.Drive = drives[chosen].Letter
	at(install)
	if !spare.has(p.HostKey) {
		return nil, errKeyIsGone
	}
	if err := hold(); err != nil {
		return nil, err
	}
	if err := in.mayStillMake(ctx, p, facts); err != nil {
		return nil, err
	}
	if p.isMain() { // another one does not touch the programs
		done, err := in.takeOver()
		if err != nil {
			return nil, err
		}
		defer done()
	}
	if err := in.begin(ctx, p, facts); err != nil {
		return nil, err
	}
	spare.keep()
	if !facts.HyperV {
		return nil, in.enableHyperV(ctx)
	}
	return in.install(ctx, p, facts, drives[chosen])
}

func (in installer) summary(p plan, f facts, d drive, spare string) []terminal.Row {
	r := in.machine(p, f, d, "")
	rows := []terminal.Row{
		{Name: "Name", Text: p.Server.Name},
		{Name: "Drive", Text: fmt.Sprintf("%s:  up to %d GB, %d vCPU, %d to %d GB of memory", d.Letter, r.DiskGB, r.CPU, r.MinGB, r.MaxGB)},
		{Name: "Dashboard", Text: "http://" + tunnel.LocalHost},
	}
	if spare != "" {
		rows = append(rows, terminal.Row{Name: "Spare key", Text: spare})
	}
	rows = append(rows, terminal.Row{Name: "With the computer", Text: "stays off until you type " + commandName + " start" + in.former(p.Name).words()})
	if !f.HyperV {
		rows = append(rows, terminal.Row{Name: "Also", Text: "Windows has to restart once, to turn on Hyper-V"})
	}
	return rows
}

func (in installer) newSpareKey(name string) *spareKey {
	wasThere, hadKeys := exists(in.dir), exists(in.sshDir(name))
	return &spareKey{
		window: windowOf(in.screen), plugIn: "plug it in, then press Enter here", example: exampleFolder, fileName: spareNameFor(name),
		open: func() (hostkey.Store, error) { return in.keys(in.former(name)) }, notPlace: notOnThisPC,
		isBegun: func(public string) bool {
			p, _, _ := in.savedPlan()
			return p.HostKey == public || exists(in.key(plan{Name: name}, "")) || in.hasAgent(name)
		},
		tidy: func() error {
			if name != usualName && !hadKeys {
				if err := in.deleteOurs(in.sshDir(name)); err != nil {
					return err
				}
			}
			if wasThere {
				return nil
			}
			in.letGo() // or nobody can delete the folder
			return cmp.Or(in.removeHome(in.dir), in.pc.machine.forgetFolders(func(_, folder string) bool { return in.isGone(folder) }))
		},
	}
}

// mayStillMake looks again after the questions, which can have waited for hours. There is one mark and one plan for all VPSs.
func (in installer) mayStillMake(ctx context.Context, p plan, f facts) error {
	if other := in.unfinished(); other != "" && other != p.Name {
		return fmt.Errorf("The installation of %s %s. Use the command add first: it goes on with that one, or removes it", other, notDone)
	}
	if !f.HyperV {
		return nil
	}
	if isMade, err := in.exists(ctx, p.Name); err != nil || isMade {
		return cmp.Or(err, hasAlready(p))
	}
	return in.fitsNext(ctx, p, f)
}

// fitsNext is about the memory for a VPS next to others.
func (in installer) fitsNext(ctx context.Context, p plan, f facts) error {
	if p.isMain() {
		return nil
	}
	all, err := in.list(ctx)
	if err != nil {
		return err
	}
	others := 0
	for _, v := range all {
		if v.ID != "" {
			others++
		}
	}
	return fitsAnother(f.memoryGB(), others)
}

// begin comes before the first change of Windows. Whatever stops the installation after this, it can go on, and Windows
// has it in the list of installed apps, so that it can be removed too.
func (in installer) begin(ctx context.Context, p plan, f facts) error {
	if err := in.prepare(); err != nil {
		return err
	}
	if !p.isMain() { // the entry is there already. The mark is first: without it, the plan would look like one of the main VPS
		if err := in.markUnfinished(p.Name); err != nil {
			return err
		}
		return in.savePlan(p)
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
	return in.markUnfinished(p.Name)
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
	name := cmp.Or(in.unfinished(), usualName)
	if errors.Is(err, fs.ErrNotExist) {
		return plan{Name: name}, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if json.Unmarshal(raw, &p) != nil || p.Name != name { // damaged
		p = plan{Name: name}
	}
	return p, true, nil
}

const newFile = ".new" // the end of a file that is not complete yet

// replaceFile leaves the old file or the new one, also when the power goes. Only administrators can read it. It writes into no
// file that is there already, because that keeps its owner and its rights.
func replaceFile(path string, content []byte) error {
	if err := removeFile(path + newFile); err != nil {
		return err
	}
	file, err := os.OpenFile(path+newFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(path+newFile, path)
}

// look finds out what this PC is, and whether it has this VPS already.
func (in installer) look(ctx context.Context, p plan) (f facts, drives []drive, exists bool, err error) {
	const system, power, hyperV, cable, disks = "Windows", "Processor and memory", "Hyper-V", "Network cable", "Drives"
	steps := in.screen.Work(terminal.Page{Title: "Is this computer ready?", Text: "Nothing is changed yet."}, system, power, hyperV, cable, disks)
	defer steps.End()
	err = steps.Run(system, func(step *terminal.Step) (err error) {
		f, err = in.check(ctx)
		step.Result("fits")
		return err
	})
	if err != nil {
		return f, nil, false, err
	}
	say := func(name, text string) {
		_ = steps.Run(name, func(step *terminal.Step) error { step.Result(text); return nil })
	}
	say(power, fmt.Sprintf("%d threads, %d GB", f.Threads, f.memoryGB()))
	err = steps.Run(hyperV, func(step *terminal.Step) (err error) {
		if !f.HyperV {
			step.Result("is off now")
			return nil
		}
		step.Detail("waiting for it")
		// From here on the task has done its work, whatever happens next.
		if err := errors.Join(in.do(ctx, request{Action: "ready"}, nil), in.forget(ctx)); err != nil {
			return err
		}
		step.Result("is on")
		if exists, err = in.exists(ctx, p.Name); err != nil || exists {
			return err
		}
		return in.do(ctx, request{Action: "shared"}, &f.IsShared)
	})
	if err != nil || exists {
		return f, nil, exists, err
	}
	say(cable, map[bool]string{true: "connected", false: "not connected"}[f.Cables > 0])
	return f, drives, false, steps.Run(disks, func(step *terminal.Step) error {
		err := in.do(ctx, request{Action: "drives"}, &drives)
		step.Result(fmt.Sprintf("%d found", len(drives)))
		return err
	})
}

// unfinishedValue is next to our entry in the list of apps, because everybody can read it there. It is 1 for the main VPS,
// which is all that 1.0.0 knows, and the name of any other one.
const unfinishedValue = "Unfinished"

func (in installer) unfinished() string {
	if isMarked, _ := in.pc.machine.hasValue(appsKey, unfinishedValue); isMarked {
		if name, err := in.pc.machine.value(appsKey, unfinishedValue); err == nil && checkName(name) == nil {
			return name
		}
		return usualName
	}
	isThere := func(path string) bool {
		_, err := os.Lstat(path) // versions before 1.0.0 left only these, and without administrator rights nobody can see them
		return err == nil
	}
	if isThere(in.planFile()) || isThere(in.key(plan{Name: usualName}, windowsKey)) {
		return usualName
	}
	return ""
}

func (in installer) markUnfinished(name string) error {
	key, err := in.pc.machine.open(appsKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if name != usualName {
		return key.SetStringValue(unfinishedValue, name)
	}
	return key.SetDWordValue(unfinishedValue, 1)
}

// markFinished leaves the mark of another VPS alone.
func (in installer) markFinished(name string) error {
	if other := in.unfinished(); other != "" && other != name {
		return nil
	}
	return in.pc.machine.deleteValue(appsKey, unfinishedValue)
}

// goOn is for a computer that has the VPS already.
func (in installer) goOn(ctx context.Context, p plan) (*ready, error) {
	if !exists(in.key(p, windowsKey)) {
		return nil, cmp.Or(in.markFinished(p.Name), hasAlready(p))
	}
	if err := in.prepareHome(p); err != nil {
		return nil, err
	}
	if p.isMain() {
		done, err := in.takeOver()
		if err != nil {
			return nil, err
		}
		defer done()
	}
	if err := in.do(ctx, request{Action: "start", Name: p.Name}, nil); err != nil {
		return nil, err
	}
	steps := in.screen.Work(installPage(p.Name), finishing(p)...)
	defer steps.End()
	return in.finish(ctx, p, steps)
}

func hasAlready(p plan) error {
	if !p.isMain() {
		return fmt.Errorf("Hyper-V has a virtual machine called %s already. Choose another name", p.Name)
	}
	return errors.New("This PC has a VPS already. To bring its programs up to date, use the command update. To make one more VPS, use add with a name for it, such as add web")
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
	in := installer{screen, filepath.Join(files, product), filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), setup.Script, real}
	own := folders{machine: real.machine, held: map[string]windows.Handle{}}
	in.pc.ownDir, in.pc.isOurs, in.pc.letGo = own.own, own.isOurs, own.letGo
	return in, err
}

// letGo is for app.do.
func (in installer) letGo() { in.pc.letGo() }

// privateDir gives a directory, and all that comes into it, to administrators and Windows itself only. It is for a folder in
// one that only they can change, see folders for the others. more adds to who may use it.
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
	handle, is, err := openItem(path, windows.WRITE_DAC, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	if err != nil {
		return errors.Join(notMadeHere(path), err)
	}
	defer windows.CloseHandle(handle)
	if !is.isFolder || !is.owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return notMadeHere(path)
	}
	dacl, _, err := acl.DACL()
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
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
	AutoStart string   `json:"autoStart,omitempty"` // staysOff or startsWithWindows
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
	steps := in.screen.Work(terminal.Page{Title: "Preparing Windows", Text: "Hyper-V is a part of Windows. It runs the VPS."}, enabling)
	defer steps.End()
	err := steps.Run(enabling, func(step *terminal.Step) error {
		step.Detail("it takes a few minutes")
		// A copy, since the downloaded file may be gone after the restart, and other programs could change it there.
		program, err := in.placeSetup()
		if err != nil {
			return err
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
	err = in.screen.Confirm(terminal.Page{Title: "Windows has to restart once", Careful: true,
		Text: "Save your work first. After you sign in again, this setup goes on by itself. If it does not, type this into a terminal:\n  " + inTerminal}, "restart now")
	if errors.Is(err, terminal.ErrBack) {
		return errors.New("Windows has not restarted yet. Restart it when you are ready. After you sign in again, this setup goes on by itself")
	}
	if err != nil {
		return err
	}
	if err := in.pc.restart(); err != nil {
		return err
	}
	time.Sleep(time.Minute)
	return nil
}
