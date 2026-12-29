//go:build windows

package main

import (
	"bufio"
	"bytes"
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

	"vps-control/internal/agent"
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
	return filepath.Join(in.dir, "keys-"+p.Name, file)
}

func pipeOf(p plan) string { return `\\.\pipe\vps-setup-` + p.Name }

const (
	stepDownload = "Download Ubuntu"
	stepCreate   = "Create the VPS"
	stepInside   = "Install the software in the VPS"
	stepWindows  = "Set up this PC"
	stepTry      = "Try the connection"
)

func lastStep(p plan) string {
	if p.isTrial() {
		return stepTry
	}
	return stepWindows
}

// install makes the virtual machine. finish does the rest.
func (in installer) install(ctx context.Context, p plan, f facts, d drive) error {
	// There is no virtual machine with this name, so what is there comes from a try that failed.
	folder := filepath.Join(in.homeOn(d), p.Name)
	if err := setup.ClearFailedTry(p.Name, in.folder(p), folder, in.key(p, "")); err != nil {
		return err
	}
	if err := in.settle(p, d); err != nil {
		return err
	}
	// S-1-5-83-0 stands for the virtual machines themselves.
	if err := errors.Join(privateDir(folder, "(A;OICI;GRGWGX;;;S-1-5-83-0)"), os.Mkdir(in.key(p, ""), 0o700)); err != nil {
		return err
	}
	steps := in.screen.Steps(stepDownload, stepCreate, stepInside, lastStep(p))
	defer steps.End()
	image := filepath.Join(in.dir, "ubuntu.img")
	if err := steps.Run(stepDownload, func(step *terminal.Step) error { return setup.Download(ctx, image, step.Transfer) }); err != nil {
		return err
	}
	if err := steps.Run(stepCreate, func(step *terminal.Step) error { return in.create(ctx, p, f, d, image, step) }); err != nil {
		return err
	}
	return in.finish(ctx, p, steps)
}

func (in installer) create(ctx context.Context, p plan, f facts, d drive, image string, step *terminal.Step) error {
	folder, disk := in.folder(p), filepath.Join(in.folder(p), "ubuntu.vhd")
	if err := writeDisk(image, disk, step.Progress); err != nil {
		return err
	}
	step.Detail("Making the virtual machine")
	programs, err := programsForVPS()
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
		_ = in.do(ctx, request{Action: "remove", Name: p.Name, Folder: folder}, nil) // err says more
		return err
	}
	if err := in.do(ctx, r, nil); err != nil {
		return undo(err)
	}
	if !p.isTrial() {
		step.Detail("Connecting it to your home network. This PC may be offline for a few seconds")
		vm := agent.HyperV{PowerShell: in.powerShell, Script: filepath.Join(in.dir, "hyperv.ps1"), VMName: p.Name}
		if err := os.WriteFile(vm.Script, agent.Script, 0o600); err != nil {
			return undo(err)
		}
		if _, err := vm.JoinHomeNetwork(ctx); err != nil {
			return undo(fmt.Errorf("Could not connect the VPS to your home network: %w", err))
		}
	}
	err = errors.Join(
		os.WriteFile(in.key(p, agentKey), []byte(seed.Agent.String()), 0o600),
		os.WriteFile(in.key(p, windowsKey), []byte(seed.Windows.String()), 0o600))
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
		Action: "create", Name: p.Name, Folder: in.folder(p), Image: disk, CD: in.cd(p), Pipe: pipeOf(p), MAC: usualMAC, AutoStart: "Start",
		CPU: cpu, MinGB: 2, StartupGB: min(4, memory/2), MaxGB: maxGB,
		DiskGB: int(d.Free / gigabyte * 4 / 5),
	}
	if p.isTrial() { // leaves enough for the main one
		r.CPU, r.StartupGB, r.MaxGB, r.DiskGB, r.AutoStart = 2, 2, 4, 40, "Nothing"
	}
	return r
}

func (in installer) cd(p plan) string { return filepath.Join(in.folder(p), "setup.iso") }

// finish may run again after it failed, and then goes on where it stopped.
func (in installer) finish(ctx context.Context, p plan, steps *terminal.Steps) error {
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
		return err
	}
	windowsClient, err := in.client(p, windowsKey, address)
	if err != nil {
		return err
	}
	if p.isTrial() {
		if err := steps.Run(stepTry, func(*terminal.Step) error { return tryOut(ctx, in.key(p, "trial.conf"), windowsClient) }); err != nil {
			return err
		}
		steps.End()
		in.screen.Success("Setup works on this PC", terminal.Row{Text: "The dashboard of " + p.Name + " answers."})
		in.screen.Say("To delete this trial VPS, use PowerShell as administrator", removeCommand(p.Name))
		return os.RemoveAll(in.key(p, ""))
	}

	agentClient, err := in.client(p, agentKey, address)
	if err != nil {
		return err
	}
	err = steps.Run(stepWindows, func(step *terminal.Step) error {
		if err := in.do(ctx, request{Action: "awake"}, nil); err != nil {
			step.Warn("Windows can still go to sleep, and then the VPS stops too: " + err.Error())
		}
		if err := registerInWindows(); err != nil {
			step.Warn(notRegistered + err.Error())
		}
		// One failing is no reason to leave out the other.
		return errors.Join(in.runAgent(p, agentClient.String(), step), openConnect(ctx, windowsClient.String(), step))
	})
	if err != nil {
		return fmt.Errorf("%w\n\nThe VPS itself is ready, and its keys are safe. Open this setup again to go on", err)
	}
	steps.End()
	in.screen.Success("Your VPS is ready",
		terminal.Row{Name: "Dashboard", Text: "http://" + tunnel.LocalHost},
		terminal.Row{Name: "Mac or phone", Text: "On the page Devices, press Add device."},
		terminal.Row{Name: "From outside", Text: fmt.Sprintf("In your router, reserve %s for the VPS and forward UDP port %d to it.", address, tunnel.Port)},
		terminal.Row{Name: "To remove it", Text: "In Windows, open Settings, Apps, VPS Control."})
	return os.RemoveAll(in.key(p, ""))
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
	ip, err := follow(pipeOf(p), wait, step)
	if wasReady && (err != nil || ip == before) {
		return before, nil
	}
	if err != nil {
		return ip, fmt.Errorf("%w\n\nOpen this setup again to go on. To start over, first delete this VPS in PowerShell as administrator:\n%s", err, removeCommand(p.Name))
	}
	return ip, errors.Join(os.WriteFile(file+".new", []byte(ip.String()), 0o600), os.Rename(file+".new", file))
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

func programsForVPS() (map[string][]byte, error) {
	files := map[string][]byte{}
	units, err := fs.Glob(payload, "payload/*.service")
	if err != nil {
		return nil, err
	}
	for _, name := range append([]string{"payload/vps-control", "payload/install.sh"}, units...) {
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
	defer serial.Close()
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

// runAgent runs the agent's own installer. Without a key it updates the agent that is there.
func (in installer) runAgent(p plan, key string, step *terminal.Step) error {
	dir, err := os.MkdirTemp(in.dir, setup.AgentFolder)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	program, err := unpack("vps-agent.exe", dir)
	if err != nil {
		return err
	}
	if key != "" {
		if err := os.WriteFile(filepath.Join(dir, "agent.conf"), []byte(key), 0o600); err != nil {
			return err
		}
	}
	return quietly(exec.Command(program, "-no-wait", "-vm", p.Name), step)
}

// quietly runs one of our own programs without its window: what it does is the detail of the step.
func quietly(cmd *exec.Cmd, step *terminal.Step) error {
	var problems bytes.Buffer
	cmd.Stderr = &problems
	progress, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	for lines := bufio.NewScanner(progress); lines.Scan(); {
		if text := strings.TrimSpace(lines.Text()); text != "" {
			step.Detail(text)
		}
	}
	err = cmd.Wait()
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

func unpack(name, dir string) (string, error) {
	raw, err := payload.ReadFile("payload/" + name)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, raw, 0o700)
}

// openConnect installs vps-connect for the user at the screen. Going through Explorer sheds the administrator rights.
func openConnect(ctx context.Context, key string, step *terminal.Step) error {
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
		if err := os.WriteFile(filepath.Join(dir, "windows.conf"), []byte(key), 0o600); err != nil {
			return err
		}
	}
	_ = exec.Command("explorer.exe", program).Run() // reports failure even when it worked
	installed, err := connectDir()
	if err != nil {
		return err
	}
	installed = filepath.Join(installed, "vps-connect.exe")
	client := http.Client{Timeout: 2 * time.Second}
	for deadline := time.Now().Add(connectWithin); time.Now().Before(deadline); time.Sleep(time.Second) {
		if !sameFile(program, installed) { // an older one may still be answering
			continue
		}
		if res, err := client.Get("http://" + tunnel.LocalHost); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				time.Sleep(3 * time.Second) // until it has opened the browser and let go of its files
				return nil
			}
		}
	}
	return errors.New("The VPS runs, but this PC could not connect to it yet")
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

// tryOut proves that a trial VPS works, without touching the programs that belong to the main one.
func tryOut(ctx context.Context, path string, client tunnel.Client) error {
	if err := os.WriteFile(path, []byte(client.String()), 0o600); err != nil {
		return err
	}
	key, err := tunnel.OpenKeyFile(path)
	if err != nil {
		return err
	}
	conn, err := key.Connect(ctx)
	if err != nil {
		return err
	}
	conn.Close()
	return nil
}

func agentDir() (string, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return filepath.Join(files, "VPS Agent"), err
}

func (in installer) update(ctx context.Context, p plan) error {
	if p.isTrial() {
		return fmt.Errorf("There is a VPS called %s already. You can delete it in PowerShell as administrator:\n%s", p.Name, removeCommand(p.Name))
	}
	dir, err := agentDir()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, agentKey)); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("There is a virtual machine called %s already, but this PC has no key for it. To start over, delete it in PowerShell as administrator:\n%s", p.Name, removeCommand(p.Name))
	}
	const updating = "Update the programs on this PC"
	steps := in.screen.Steps(updating)
	defer steps.End()
	err = steps.Run(updating, func(step *terminal.Step) error {
		if err := registerInWindows(); err != nil {
			step.Warn(notRegistered + err.Error())
		}
		return errors.Join(in.runAgent(p, "", step), openConnect(ctx, "", step))
	})
	steps.End()
	if err != nil {
		return err
	}
	in.screen.Success("Everything is up to date", terminal.Row{Name: "Dashboard", Text: "http://" + tunnel.LocalHost},
		terminal.Row{Name: "The VPS", Text: "It has an Update button of its own, on the page Settings."})
	return nil
}
