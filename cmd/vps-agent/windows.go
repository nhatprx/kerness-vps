//go:build windows

package main

import (
	"cmp"
	"context"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"vps-control/internal/agent"
	"vps-control/internal/host"
	"vps-control/internal/release"
	"vps-control/internal/tunnel"
)

const (
	serviceName = "vps-agent"
	account     = `NT SERVICE\` + serviceName // made by Windows for this service only; has no password

	scriptFile = "hyperv.ps1"
	logFile    = "agent.log"
)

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

// runService is for Windows, which starts this program without arguments. Opened by hand, it installs itself.
func runService([]string) (isService bool, err error) {
	if isService, err = svc.IsWindowsService(); err != nil || !isService {
		return isService, err
	}
	dir, err := ownDir()
	if err != nil {
		return true, err
	}
	if f, err := openLog(filepath.Join(dir, logFile)); err == nil {
		log.SetOutput(f)
	}
	log.Printf("%s %s starts", product, cmp.Or(release.Version, "development"))
	a, key, err := openAgent(dir)
	if err != nil {
		return true, err
	}
	return true, svc.Run(serviceName, service{a, key})
}

// openLog begins again when the file is long. It empties it, because the service may make no files in this folder.
func openLog(path string) (*os.File, error) {
	const longest = 1 << 20
	if info, err := os.Stat(path); err == nil && info.Size() > longest {
		_ = os.Truncate(path, 0)
	}
	return os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
}

func ownDir() (string, error) {
	self, err := os.Executable()
	return filepath.Dir(self), err
}

func newMachine(dir string, settings agent.Settings) (agent.VM, error) {
	return hyperV(dir, settings.VMName)
}

func hyperV(dir, vmName string) (agent.HyperV, error) {
	system, err := windows.GetSystemDirectory()
	return agent.HyperV{
		PowerShell: filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"),
		Script:     filepath.Join(dir, scriptFile), VMName: vmName,
	}, err
}

func ordersFolder(dir string) host.Folder { return host.Folder(dir) }

func nowFile(dir string) string { return filepath.Join(dir, host.NowFile) }
