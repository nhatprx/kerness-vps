package main

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"golang.org/x/sys/windows"

	"vps-control/internal/agent"
	"vps-control/internal/host"
	"vps-control/internal/hostupdate"
)

// setUpdater gives the agent what starts an update of the programs on this PC.
func setUpdater(a *agent.Agent) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return // then the owner updates them with the installer
	}
	a.Updater = &updater{service: "vps-updater", folder: filepath.Join(files, "VPS Control")}
}

// updater is a second service, which cmd/vps-setup registers. All that this one may do with it is to start it and to see
// how it is.
type updater struct {
	service string
	folder  string // with the status

	mu   sync.Mutex
	last *host.UpdateStatus
}

func (u *updater) open(rights uint32) (windows.Handle, error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT) // the package mgr wants all rights
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(manager)
	name, err := windows.UTF16PtrFromString(u.service)
	if err != nil {
		return 0, err
	}
	return windows.OpenService(manager, name, rights)
}

// Start passes nothing on but the word that means "look for a new version", and not only "repair".
func (u *updater) Start(context.Context) error {
	service, err := u.open(windows.SERVICE_START)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(service)
	now, err := windows.UTF16PtrFromString("now")
	if err != nil {
		return err
	}
	err = windows.StartService(service, 1, &now)
	if errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return errors.New("It is at work already")
	}
	return err
}

func (u *updater) Status() (last *host.UpdateStatus, isReady bool) {
	if service, err := u.open(windows.SERVICE_START); err == nil {
		isReady = true
		windows.CloseServiceHandle(service)
	}
	s, err := hostupdate.ReadStatus(u.folder)
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case err != nil: // perhaps it is just being replaced. That is no news
	case s == nil:
		u.last = nil
	default:
		u.last = &host.UpdateStatus{Stage: string(s.Stage), Version: s.Version, From: s.From, Error: s.Error, At: s.At}
	}
	if u.last == nil {
		return nil, isReady
	}
	copied := *u.last
	return &copied, isReady
}
