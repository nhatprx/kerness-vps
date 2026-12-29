//go:build windows

// Command vps-agent runs on the Windows machine that hosts the VPS. Opened by hand it installs itself as a
// Windows service; the service lets the dashboard change how much CPU and memory the VPS may use.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"vps-control/internal/agent"
	"vps-control/internal/elevate"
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

func main() {
	log.SetFlags(log.Ldate | log.Ltime)
	if service, err := svc.IsWindowsService(); err != nil {
		log.Fatal(err)
	} else if service {
		runService()
		return
	}
	var o options
	flag.StringVar(&o.vm, "vm", "", "tên máy ảo, chỉ cần khi Hyper-V có nhiều máy ảo")
	flag.IntVar(&o.cpu, "max-cpu", 0, "số vCPU tối đa mà dashboard được phép đặt")
	flag.IntVar(&o.memoryGB, "max-memory", 0, "số GB RAM tối đa mà dashboard được phép đặt")
	uninstalling := flag.Bool("uninstall", false, "gỡ agent khỏi máy này")
	flag.BoolVar(&noWait, "no-wait", false, "đóng ngay khi xong, dành cho bộ cài")
	flag.Parse()

	if elevate.IsNeeded() {
		if err := elevate.Again(); err != nil {
			finish(fmt.Errorf("cần quyền quản trị viên để cài: %w", err))
		}
		return
	}
	if *uninstalling {
		finish(uninstall())
	}
	finish(install(o))
}

var noWait bool

// finish keeps the window open: it belongs to a double click, and would close before anyone can read it.
func finish(err error) {
	code := 0
	if err != nil {
		fmt.Println("\nLỗi:", err)
		code = 1
	}
	if !noWait {
		fmt.Print("\nNhấn Enter để đóng.")
		fmt.Scanln()
	}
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
