//go:build windows

// Command vps-agent runs on the Windows machine that hosts the VPS. Opened by hand it installs itself as a
// Windows service; the service lets the dashboard change how much CPU and memory the VPS may use.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"vps-control/internal/agent"
	"vps-control/internal/elevate"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

const (
	serviceName = "vps-agent"
	account     = `NT SERVICE\` + serviceName // made by Windows for this service only; has no password

	keyFile      = "agent.conf"
	settingsFile = "agent.json"
	scriptFile   = "hyperv.ps1"
	logFile      = "agent.log"
)

type options struct {
	vm                string
	cpu, memoryGB     int // 0 leaves the choice to chooseSettings
	uninstall, noWait bool
}

func readOptions(args []string) (options, error) {
	var o options
	flags := flag.NewFlagSet("vps-agent", flag.ContinueOnError)
	flags.StringVar(&o.vm, "vm", "", "name of the virtual machine, only needed when Hyper-V has several")
	flags.IntVar(&o.cpu, "max-cpu", 0, "most vCPUs that the dashboard may set")
	flags.IntVar(&o.memoryGB, "max-memory", 0, "most GB of memory that the dashboard may set")
	flags.BoolVar(&o.uninstall, "uninstall", false, "remove the agent from this PC")
	flags.BoolVar(&o.noWait, "no-wait", false, "close at the end, for the installer")
	if err := flags.Parse(args); err != nil {
		return o, err // it has said why
	}
	if flags.NArg() > 0 { // uninstall without a hyphen would install
		err := fmt.Errorf("%q is not an option", flags.Arg(0))
		fmt.Fprintln(flags.Output(), err)
		return o, err
	}
	return o, nil
}

func main() {
	log.SetFlags(log.Ldate | log.Ltime)
	if service, err := svc.IsWindowsService(); err != nil {
		log.Fatal(err)
	} else if service {
		runService()
		return
	}
	o, err := readOptions(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		os.Exit(2)
	}
	noWait = o.noWait

	if elevate.IsNeeded() {
		if err := elevate.Again(); err != nil {
			finish(terminal.Open(product), fmt.Errorf("This needs administrator rights. Open it again, and press Yes when Windows asks (%w)", err))
		}
		return
	}
	screen := terminal.Open(product)
	if o.uninstall {
		finish(screen, uninstall(screen))
	}
	if !noWait {
		screen.Card(product, "", terminal.Row{Text: "Lets the dashboard show this PC, and change the CPU and memory of the VPS."})
	}
	finish(screen, install(screen, o))
}

const product = "VPS Agent"

var noWait bool

// finish keeps the window open: it belongs to a double click, and would close before anyone can read it.
func finish(screen *terminal.Screen, err error) {
	code := 0
	if err != nil {
		screen.Fail("VPS Agent stopped", err)
		code = 1
	}
	if !noWait {
		screen.Wait("Press Enter to close.")
	}
	screen.Close()
	os.Exit(code)
}

type service struct {
	agent *agent.Agent
	key   *tunnel.KeyFile
}

// Execute is called by Windows and returns when the service has stopped.
func (s service) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	stopped := make(chan struct{})
	go func() { defer close(stopped); s.agent.Run(ctx, s.key) }()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- running
	for r := range requests {
		switch r.Cmd {
		case svc.Interrogate:
			status <- r.CurrentStatus
		case svc.Stop, svc.Shutdown:
			status <- svc.Status{State: svc.StopPending}
			stop()
			<-stopped
			return false, 0
		}
	}
	return false, 0
}

func runService() {
	dir, err := ownDir()
	if err != nil {
		log.Fatal(err)
	}
	if f, err := os.OpenFile(filepath.Join(dir, logFile), os.O_APPEND|os.O_WRONLY, 0); err == nil {
		log.SetOutput(f)
	}
	settings, key, err := load(dir)
	if err != nil {
		log.Fatal(err)
	}
	vm, err := hyperV(dir, settings.VMName)
	if err != nil {
		log.Fatal(err)
	}
	if err := svc.Run(serviceName, service{agent.New(settings, vm, newSensors()), key}); err != nil {
		log.Fatal(err)
	}
}

func load(dir string) (agent.Settings, *tunnel.KeyFile, error) {
	var settings agent.Settings
	raw, err := os.ReadFile(filepath.Join(dir, settingsFile))
	if err != nil {
		return settings, nil, err
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return settings, nil, err
	}
	key, err := tunnel.OpenKeyFile(filepath.Join(dir, keyFile))
	return settings, key, err
}

func ownDir() (string, error) {
	self, err := os.Executable()
	return filepath.Dir(self), err
}

func hyperV(dir, vmName string) (agent.HyperV, error) {
	system, err := windows.GetSystemDirectory()
	return agent.HyperV{
		PowerShell: filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"),
		Script:     filepath.Join(dir, scriptFile), VMName: vmName,
	}, err
}
