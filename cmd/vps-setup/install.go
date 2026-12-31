//go:build windows

package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"vps-control/internal/agent"
	"vps-control/internal/hostupdate"
	"vps-control/internal/release"
	"vps-control/internal/setup"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

const (
	sizeOfAttributes = unsafe.Sizeof(windows.SecurityAttributes{})

	setupWithin   = time.Hour // inside the VPS; mostly downloads
	connectWithin = 2 * time.Minute
)

// announcedWithin is enough for a VPS that is ready: it says where it is every few seconds, once it has started.
var announcedWithin = time.Minute // tests do not wait that long

// Files that an installation keeps until it is complete, so that it can be continued. Without these keys
// nobody gets into the VPS.
const (
	windowsKey  = "windows.conf"
	agentKey    = "agent.conf"
	addressFile = setup.AddressFile
)

func (in installer) folder(p plan) string { return filepath.Join(in.home(p), p.Name) }

// key is apart from the folder of the virtual machine, which Hyper-V's machines can read.
func (in installer) key(p plan, file string) string {
	return filepath.Join(in.dir, keysFolder+p.Name, file)
}

const keysFolder = "keys-"

func pipeOf(p plan) string { return `\\.\pipe\vps-setup-` + p.Name }

const (
	stepDownload = "Download Ubuntu"
	stepCreate   = "Create the virtual machine"
	stepInside   = "Install the software"
	stepWindows  = "Set up Windows"
	stepCommand  = "Add the command vps"
	stepConnect  = "Connect this computer"
)

// finishing are the steps of finish.
func finishing(p plan) []string {
	if p.isMain() {
		return []string{stepInside, stepWindows, stepCommand, stepConnect}
	}
	return []string{stepInside, stepWindows, stepConnect}
}

// install makes the virtual machine. finish does the rest.
func (in installer) install(ctx context.Context, p plan, f facts, d drive) (*ready, error) {
	// There is no virtual machine with this name, so what is there comes from a try that failed.
	folder := filepath.Join(in.homeOn(d), p.Name)
	if err := errors.Join(in.prepareHome(p), in.pc.ownDir(in.homeOn(d))); err != nil { // or it could delete something behind a link
		return nil, err
	}
	if err := setup.ClearFailedTry(p.Name, in.folder(p), folder, in.key(p, "")); err != nil {
		return nil, err
	}
	if err := in.settle(p, d); err != nil {
		return nil, err
	}
	// S-1-5-83-0 stands for the virtual machines themselves.
	if err := errors.Join(in.pc.privateDir(folder, "(A;OICI;GRGWGX;;;S-1-5-83-0)"), os.Mkdir(in.key(p, ""), 0o700)); err != nil {
		return nil, err
	}
	steps := in.screen.Work(installPage(p.Server.Name), append([]string{stepDownload, stepCreate}, finishing(p)...)...)
	defer steps.End()
	image := filepath.Join(in.dir, "ubuntu.img")
	if err := steps.Run(stepDownload, func(step *terminal.Step) error { return setup.Download(ctx, image, step.Transfer) }); err != nil {
		return nil, err
	}
	if err := steps.Run(stepCreate, func(step *terminal.Step) error { return in.create(ctx, p, f, d, image, step) }); err != nil {
		return nil, err
	}
	if err := removeFile(in.planFile()); err != nil { // from here on, the keys say what is still to do
		return nil, err
	}
	return in.finish(ctx, p, steps)
}

func (in installer) create(ctx context.Context, p plan, f facts, d drive, image string, step *terminal.Step) error {
	folder, disk := in.folder(p), filepath.Join(in.folder(p), "ubuntu.vhd")
	if err := writeDisk(image, disk, step.Progress); err != nil {
		return err
	}
	step.Detail("Making the virtual machine")
	programs, err := in.pc.programsForVPS()
	if err != nil {
		return err
	}
	seed, err := setup.NewSeed(in.dir, p.Server, programs)
	if err != nil {
		return err
	}
	if err := os.WriteFile(in.cd(p), seed.CD, 0o600); err != nil {
		return err
	}
	r := in.machine(p, f, d, disk)
	undo := func(err error) error {
		_ = in.do(ctx, request{Action: "remove", Name: p.Name, Folders: []string{folder}}, nil) // err says more
		return err
	}
	if err := in.do(ctx, r, nil); err != nil {
		return undo(err)
	}
	step.Detail("Connecting it to your home network. This PC may be offline for a few seconds")
	scripts, err := in.pc.newFolder()
	if err != nil {
		return undo(err)
	}
	defer os.RemoveAll(scripts)
	vm := agent.HyperV{PowerShell: in.powerShell, Script: filepath.Join(scripts, "hyperv.ps1"), VMName: p.Name}
	if err := os.WriteFile(vm.Script, agent.Script, 0o600); err != nil {
		return undo(err)
	}
	if _, err := vm.JoinHomeNetwork(ctx); err != nil {
		return undo(fmt.Errorf("Could not connect the VPS to your home network: %w", err))
	}
	err = errors.Join(replaceFile(in.key(p, agentKey), []byte(seed.Agent.String())), replaceFile(in.key(p, windowsKey), []byte(seed.Windows.String())), in.recordKey(p.Name, seed.Windows))
	if err != nil {
		return undo(err)
	}
	if err := in.do(ctx, request{Action: "start", Name: p.Name}, nil); err != nil {
		return undo(err)
	}
	if err := os.Remove(disk); err != nil {
		step.Warn("Could not delete a temporary file: " + err.Error())
	}
	step.Result(fmt.Sprintf("on drive %s:, up to %d GB", d.Letter, r.DiskGB))
	return nil
}

// machine is what the VPS gets of this PC.
func (in installer) machine(p plan, f facts, d drive, disk string) request {
	memory := f.memoryGB()
	cpu, maxGB := agent.Share(f.Threads, memory)
	r := request{
		Action: "create", Name: p.Name, Folder: in.folder(p), Image: disk, CD: in.cd(p), Pipe: pipeOf(p), MAC: usualMAC, AutoStart: staysOff,
		// Windows gives more only after the VPS has used up what it has, and that can be too late for a build that begins.
		CPU: cpu, MinGB: min(4, max(2, memory/4)), StartupGB: min(4, memory/2), MaxGB: maxGB,
		DiskGB: p.mostDisk(d.Free),
	}
	if !p.isMain() { // without a MAC address, setup.ps1 makes a new one
		r.MAC, r.CPU, r.StartupGB, r.MaxGB = "", anotherCPU, anotherMemory, anotherMemory
	}
	return r
}

func (in installer) cd(p plan) string { return filepath.Join(in.folder(p), "setup.iso") }

// finish may run again after it failed, and then goes on where it stopped.
func (in installer) finish(ctx context.Context, p plan, steps *terminal.Steps) (*ready, error) {
	var address netip.Addr
	err := steps.Run(stepInside, func(step *terminal.Step) (err error) {
		step.Detail("Starting. All of this takes 5 to 15 minutes")
		if address, err = in.address(p, step); err != nil {
			return err
		}
		step.Result("at " + address.String())
		if _, err := os.Stat(in.cd(p)); err == nil {
			// The CD has the private key of the VPS.
			if err := errors.Join(in.do(ctx, request{Action: "eject", Name: p.Name}, nil), os.Remove(in.cd(p))); err != nil {
				step.Warn("Could not take out the installation CD: " + err.Error())
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	windowsClient, err := in.client(p, windowsKey, address)
	if err != nil {
		return nil, err
	}
	agentClient, err := in.client(p, agentKey, address)
	if err != nil {
		return nil, err
	}
	err = steps.Run(stepWindows, func(step *terminal.Step) error {
		return in.setUpPrograms(ctx, p, agentClient, step)
	})
	// One failing is no reason to leave out the others.
	keyName := firstKey
	if p.isMain() { // these are about the programs and the main VPS
		_ = steps.Run(stepCommand, func(step *terminal.Step) error { in.lastSteps(ctx, step.Warn); return nil })
	} else {
		keyName = p.Name + ".conf"
	}
	noteSetupSpare(in, in.former(p.Name))
	err = errors.Join(err, steps.Run(stepConnect, func(step *terminal.Step) error { return in.pc.openConnect(ctx, windowsClient.String(), keyName, step) }))
	if err != nil {
		return nil, fmt.Errorf("%w\n\nThe VPS itself is ready, and its keys are safe. Open this setup again to go on", err)
	}
	steps.End()
	// The key of Windows goes first: without it, nothing is unfinished any more, also when the power goes right now.
	if err := errors.Join(removeFile(in.key(p, windowsKey)), os.RemoveAll(in.key(p, "")), in.markFinished(p.Name)); err != nil {
		return nil, err
	}
	rows := []terminal.Row{{Name: "Dashboard", Text: "http://" + tunnel.LocalHost + shownNow(in.typed(), in.former(p.Name))}}
	from := terminal.Row{Name: "From outside", Text: fmt.Sprintf("In your router, reserve %s for the VPS and forward UDP port %d to it.", address, tunnel.Port)}
	if !p.isMain() {
		from.Text = fmt.Sprintf("In your router, reserve %s for it, and forward another UDP port than %d to port %[2]d of that address. Then write your address with that port on its page Devices.", address, tunnel.Port)
	}
	return &ready{name: cmp.Or(p.Server.Name, p.Name), hasDashboard: true, rows: append(append(rows, useIt(in.typed(), in.former(p.Name))...), from)}, nil
}

// setUpPrograms is for what the VPS needs on Windows. Another one than the main VPS uses the programs that are there.
func (in installer) setUpPrograms(ctx context.Context, p plan, key tunnel.Client, step *terminal.Step) error {
	if !p.isMain() {
		return in.runAgent(p, key.String(), step, "-another", "-max-cpu", fmt.Sprint(anotherCPU), "-max-memory", fmt.Sprint(anotherMemory))
	}
	if err := in.do(ctx, request{Action: "awake"}, nil); err != nil {
		step.Warn("Windows can still go to sleep, and then the VPS stops too: " + err.Error())
	}
	if err := in.register(); err != nil {
		step.Warn(notRegistered + err.Error())
	}
	if err := in.runAgent(p, key.String(), step); err != nil {
		return err
	}
	if err := in.addUpdater(); err != nil {
		step.Warn("The dashboard cannot update the programs on this PC. To do it here, use the command update: " + err.Error())
	}
	return nil
}

// address waits until the VPS is ready. If an earlier try got that far, the router may have given the VPS another address
// since, so this only believes the old one when the VPS says nothing.
func (in installer) address(p plan, step *terminal.Step) (netip.Addr, error) {
	file := in.key(p, addressFile)
	raw, _ := os.ReadFile(file)
	before, err := netip.ParseAddr(string(raw)) // a power cut can leave an empty file
	wasReady, wait := err == nil, setupWithin
	if wasReady {
		wait = announcedWithin
	}
	ip, err := in.pc.follow(pipeOf(p), wait, step)
	if wasReady && (err != nil || ip == before) {
		return before, nil
	}
	if err != nil {
		return ip, fmt.Errorf("%w\n\nOpen this setup again to go on. To start over, first delete this VPS in PowerShell:\n%s", err, in.removeCommand(p.Name))
	}
	return ip, replaceFile(file, []byte(ip.String()))
}

func (in installer) client(p plan, file string, address netip.Addr) (tunnel.Client, error) {
	raw, err := os.ReadFile(in.key(p, file))
	if err != nil {
		return tunnel.Client{}, err
	}
	client, err := tunnel.ParseClient(string(raw))
	return client.At(address), err
}

func writeDisk(image, disk string, progress func(done, total int64)) error {
	in, err := os.Open(image)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(disk)
	if err != nil {
		return err
	}
	return errors.Join(setup.WriteVHD(in, out, progress), out.Close())
}

// agentPool is not in a build without that folder.
const agentPool = "payload/agent-pool.tar"

func programsForVPS() (map[string][]byte, error) {
	files := map[string][]byte{}
	units, err := fs.Glob(payload, "payload/*.service")
	if err != nil {
		return nil, err
	}
	names := append([]string{"payload/vps-control", "payload/vps-sites", "payload/install.sh"}, units...)
	if _, err := fs.Stat(payload, agentPool); err == nil {
		names = append(names, agentPool)
	}
	for _, name := range names {
		raw, err := payload.ReadFile(name)
		if err != nil {
			return nil, err
		}
		files[path.Base(name)] = raw
	}
	return files, nil
}

// follow shows what the VPS reports over its serial port, which Hyper-V offers as a named pipe.
func follow(pipe string, wait time.Duration, step *terminal.Step) (netip.Addr, error) {
	var serial *os.File
	var err error
	for range 60 {
		if serial, err = os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		return netip.Addr{}, fmt.Errorf("Could not listen to the VPS: %w", err)
	}
	// Close waits for a read that begins at the same moment, and that one ends with the next line of the VPS, or never.
	defer func() { go serial.Close() }()
	type result struct {
		ip  netip.Addr
		err error
	}
	done := make(chan result, 1)
	go func() {
		ip, err := setup.Follow(serial, step.Detail)
		done <- result{ip, err}
	}()
	select {
	case r := <-done:
		return r.ip, r.err
	case <-time.After(wait):
		return netip.Addr{}, fmt.Errorf("The VPS is still not ready after %.0f minutes", wait.Minutes())
	}
}

const unpackedAgent = "agent-"

// removeUnpacked deletes the vps-agent that an installation has unpacked before it was cut off. Nobody installs at the same time.
func (in installer) removeUnpacked() error {
	folders, _ := filepath.Glob(filepath.Join(literal(in.pc.programFiles), temporary+unpackedAgent+"*"))
	return patiently(func() (err error) { // one that was ended only just now can still hold its file
		for _, folder := range folders {
			err = errors.Join(err, os.RemoveAll(folder)) // only administrators can change something there
		}
		return err
	})
}

// installed is the version of what only administrators can change here. Each part can be newer than the others, when an
// installation failed in the middle.
func (in installer) installed(ctx context.Context) string {
	if version := hostupdate.Proven(in.updateDir()); version != "" {
		return version // of what works. The programs are those of an update that is not finished, or can be
	}
	version := hostupdate.VersionOf(ctx, filepath.Join(in.programDir(), setupFile))
	if version == "" { // it is broken, or gone
		version, _ = in.pc.machine.value(appsKey, "DisplayVersion")
	}
	if agent := in.agentVersion(ctx); !release.Valid(version) || release.IsNewer(agent, version) {
		return agent
	}
	return version
}

func (in installer) agentVersion(ctx context.Context) string {
	return hostupdate.VersionOf(ctx, filepath.Join(in.agentDir(), agentProgram))
}

// runAgent runs the agent's own installer. Without a key it updates the agent that is there. more are options for it.
func (in installer) runAgent(p plan, key string, step *terminal.Step, more ...string) error {
	_ = in.removeUnpacked()                           // it only takes up room
	dir, err := in.pc.newPrivateFolder(unpackedAgent) // the key of the agent is in it
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	program, err := in.pc.agentProgram(dir)
	if err != nil {
		return err
	}
	if key != "" {
		if err := os.WriteFile(filepath.Join(dir, "agent.conf"), []byte(key), 0o600); err != nil {
			return err
		}
	}
	if release.Version != "" && release.IsNewer(in.agentVersion(context.Background()), release.Version) {
		more = append(more, "-older") // it compares too. But mayInstall has asked already, and knows about an update that is not finished
	}
	return quietly(exec.Command(program, append([]string{"-no-wait", "-vm", p.Name}, more...)...), step)
}

// quietly runs one of our own programs without its window: what it does is the detail of the step.
func quietly(cmd *exec.Cmd, step *terminal.Step) error {
	var problems bytes.Buffer
	cmd.Stdout, cmd.Stderr = &details{step: step}, &problems
	cmd.WaitDelay = endsWithin // what it leaves running can hold its output
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) { // only without another error
		err = nil
	}
	text := strings.TrimSpace(problems.String())
	switch {
	case err != nil && text != "":
		return errors.New(text)
	case err != nil:
		return fmt.Errorf("Could not install VPS Agent: %w", err)
	case text != "":
		step.Warn(text)
	}
	return nil
}

// details shows each line as the detail of a step.
type details struct {
	step *terminal.Step
	rest []byte
}

func (d *details) Write(more []byte) (int, error) {
	d.rest = append(d.rest, more...)
	for {
		line, rest, isWhole := bytes.Cut(d.rest, []byte("\n"))
		if !isWhole {
			return len(more), nil
		}
		if text := strings.TrimSpace(string(line)); text != "" {
			d.step.Detail(text)
		}
		d.rest = rest
	}
}

// openConnect installs vps-connect for the user at the screen, and lets it use this key, which it keeps under this name.
// Without a key, it goes on with the one that it has. Going through Explorer sheds the administrator rights.
func openConnect(ctx context.Context, key, name string, step *terminal.Step) error {
	step.Detail("Installing VPS Connect, which opens the dashboard")
	dir, err := os.MkdirTemp("", "vps-connect-") // in the user's own profile
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	program, err := unpack("vps-connect.exe", dir)
	if err != nil {
		return err
	}
	if key != "" {
		if err := errors.Join(os.WriteFile(filepath.Join(dir, "windows.conf"), []byte(key), 0o600), os.WriteFile(filepath.Join(dir, nameFile), []byte(name), 0o600)); err != nil {
			return err
		}
	}
	answer := filepath.Join(dir, staysFile)
	if err := os.WriteFile(answer, nil, 0o600); err != nil {
		return err
	}
	_ = exec.Command("explorer.exe", program).Run() // reports failure even when it worked
	installed, err := connectDir()
	if err != nil {
		return err
	}
	installed = filepath.Join(installed, "vps-connect.exe")
	client := http.Client{Timeout: 2 * time.Second}
	for deadline := time.Now().Add(connectWithin); time.Now().Before(deadline); time.Sleep(time.Second) {
		stays := versionIn(answer)
		// An older one may still be answering, or this one for the VPS from before.
		if stays == "" && !sameFile(program, installed) || key != "" && !isUsing(filepath.Dir(installed), []byte(key)) {
			continue
		}
		if res, err := client.Get("http://" + tunnel.LocalHost); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				time.Sleep(3 * time.Second) // until it has opened the browser and let go of its files
				if stays != "" {
					step.Warn(fmt.Sprintf("VPS Connect stays at version %s, which is newer than the one in this program, %s", stays, release.Version))
				}
				return nil
			}
		}
	}
	return errors.New("The VPS runs, but this PC could not connect to it yet")
}

// staysFile is where vps-connect answers that the installed version is newer than itself, and stays. A person can use it for a
// VPS on another computer, and it updates itself, so it can be ahead of the programs here.
const staysFile = "newer-version-stays"

// nameFile tells vps-connect how to call the key, so that those of several VPSs do not have the same name.
const nameFile = "key-name"

func versionIn(file string) string {
	raw, _ := os.ReadFile(file)
	if version := string(raw); release.Valid(version) {
		return version
	}
	return ""
}

// connectDir is where vps-connect puts itself, for the person who runs setup.
func connectDir() (string, error) {
	base, err := os.UserConfigDir()
	return filepath.Join(base, "VPS Control"), err
}

func sameFile(a, b string) bool {
	one, err1 := os.ReadFile(a)
	other, err2 := os.ReadFile(b)
	return err1 == nil && err2 == nil && bytes.Equal(one, other)
}

const notRegistered = "VPS Control is not in the list of apps of Windows. To remove it, use the command uninstall: "

// programDir has the copy of this program that Windows starts to remove everything. Everybody can read it there, and only
// administrators can change it.
func (in installer) programDir() string { return filepath.Join(in.pc.programFiles, product) }

// placeSetup makes sure that this program is there.
func (in installer) placeSetup() (program string, err error) {
	program = filepath.Join(in.programDir(), setupFile)
	if strings.EqualFold(in.pc.self, program) {
		return program, nil
	}
	if err := os.MkdirAll(in.programDir(), 0o755); err != nil {
		return "", err
	}
	return program, in.pc.copySelf(program) // the updater can run there right now
}

// register puts VPS Control into the list of installed apps.
func (in installer) register() error {
	program, err := in.placeSetup()
	if err != nil {
		return err
	}
	key, _, err := registry.CreateKey(in.pc.machine.key, in.pc.machine.path+appsKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return errors.Join(
		in.recordKeyOfAgent(),
		key.SetStringValue("DisplayName", product),
		key.SetStringValue("DisplayVersion", release.Version),
		key.SetStringValue("DisplayIcon", program),
		key.SetStringValue("InstallLocation", in.programDir()),
		key.SetStringValue("UninstallString", `"`+program+`" uninstall`),
		key.SetDWordValue("NoModify", 1),
		key.SetDWordValue("NoRepair", 1))
}

// agentDir is where vps-agent puts itself.
func (in installer) agentDir() string { return filepath.Join(in.pc.programFiles, "VPS Agent") }

// agentFolder has what the agent needs for one VPS, and what it says about it. That of the main one also has the program.
func (in installer) agentFolder(name string) string {
	if name == usualName {
		return in.agentDir()
	}
	return filepath.Join(in.agentDir(), agent.OthersFolder, name)
}

// hasAgent says whether the agent on this PC has a key for the VPS with this name.
func (in installer) hasAgent(name string) bool {
	return exists(filepath.Join(in.agentFolder(name), agentKey))
}

// othersWithAgent are the VPSs next to the main one.
func (in installer) othersWithAgent() (names []string) {
	entries, _ := os.ReadDir(filepath.Join(in.agentDir(), agent.OthersFolder))
	for _, entry := range entries {
		if checkName(entry.Name()) == nil && in.hasAgent(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	return names
}

var errNothingToUpdate = errors.New("There is no VPS on this PC, so there is nothing to update. The command add makes one")

func (in installer) update(ctx context.Context) error {
	p := plan{Name: usualName}
	facts, _, hasMain, err := in.look(ctx, p)
	switch {
	case err != nil:
		return err
	case !facts.HyperV || !hasMain && len(in.othersWithAgent()) == 0:
		return errNothingToUpdate
	}
	if hasMain {
		err = in.canReplace(p)
	}
	if err != nil {
		return err
	}
	done, err := in.takeOver()
	if err != nil {
		return err
	}
	defer done()
	err = in.replacePrograms(func(step *terminal.Step) error {
		// One failing is no reason to leave out the others. The agent for example fails while the VPS is off.
		var more []string
		if !hasMain { // there are no settings of it that could be new
			more = []string{"-update"}
		}
		err := errors.Join(in.runAgent(p, "", step, more...), in.register(), in.addUpdater())
		in.lastSteps(ctx, step.Warn)
		return errors.Join(err, in.pc.openConnect(ctx, "", "", step))
	})
	if err != nil {
		return err
	}
	in.screen.Success("Everything is up to date", terminal.Row{Name: "Dashboard", Text: "http://" + tunnel.LocalHost},
		terminal.Row{Name: "The VPS", Text: "It has an Update button of its own, on the page Settings."})
	return nil
}

// installPrograms is what the updater runs, out of the version that it has downloaded. It leaves VPS Connect out, which is in
// the folder of a person and updates itself. When it fails, the updater puts everything back, so it stops at once then.
func (in installer) installPrograms(ctx context.Context) error {
	p := plan{Name: usualName}
	if err := in.canReplace(p); err != nil && (in.unfinished() == usualName || len(in.othersWithAgent()) == 0) { // the main one can be deleted
		return err
	}
	return in.replacePrograms(func(step *terminal.Step) error {
		// The agent first. It is certain that it works when it has reached the VPS.
		if err := in.runAgent(p, "", step, "-update"); err != nil {
			return err
		}
		if err := in.register(); err != nil {
			return err
		}
		if err := in.addUpdater(); err != nil {
			return err
		}
		if state, err := in.pc.service(agentService); err != nil || state != "running" { // the updater looks too, and goes back then
			return errors.Join(errAgentIsOff, err)
		}
		in.lastSteps(ctx, step.Warn)
		return nil
	})
}

// canReplace is for an installation that got to its end.
func (in installer) canReplace(p plan) error {
	if in.unfinished() == p.Name { // another VPS that is only half there has nothing to do with the programs
		return errors.New("The installation did not get to its end. The command add goes on with it")
	}
	if _, err := os.Stat(filepath.Join(in.agentDir(), agentKey)); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("There is a virtual machine called %s already, but this PC has no key for it. To start over, delete it in PowerShell:\n%s", p.Name, in.removeCommand(p.Name))
	}
	return nil
}

// replacePrograms needs nothing out of the folder of setup. So it also works when others can change something there.
func (in installer) replacePrograms(replace func(*terminal.Step) error) error {
	const updating = "Update the programs on this PC"
	steps := in.screen.Steps(updating)
	defer steps.End()
	return steps.Run(updating, replace)
}
