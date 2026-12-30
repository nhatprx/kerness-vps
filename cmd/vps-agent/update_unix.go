//go:build !windows

package main

import (
	"context"
	"log"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"vps-control/internal/agent"
	"vps-control/internal/host"
	"vps-control/internal/hostupdate"
)

// updater touches a file that the system watches. The service that this starts reads nothing of it, see internal/hostupdate.
type updater struct {
	trigger, folder string

	mu        sync.Mutex
	lastError string // is only worth one line in the log
}

// setUpdater gives the agent what starts an update of the programs on this computer.
func setUpdater(a *agent.Agent) { a.Updater = &updater{trigger: triggerFile, folder: updatesFolder} }

func (u *updater) Start(context.Context) error {
	now := time.Now()
	return os.Chtimes(u.trigger, now, now)
}

func (u *updater) Status() (last *host.UpdateStatus, isReady bool) {
	isReady = unix.Access(u.trigger, unix.W_OK) == nil
	s, err := hostupdate.ReadStatus(u.folder)
	u.mu.Lock()
	defer u.mu.Unlock()
	if err != nil {
		if text := err.Error(); text != u.lastError {
			u.lastError = text
			log.Printf("Could not read how the last update of the programs went: %s", text)
		}
		return nil, isReady
	}
	u.lastError = ""
	if s == nil {
		return nil, isReady
	}
	return &host.UpdateStatus{Stage: string(s.Stage), Version: s.Version, From: s.From, Error: s.Error, At: s.At}, isReady
}
