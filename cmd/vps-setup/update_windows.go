package main

import (
	"context"
	"errors"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"

	"vps-control/internal/hostupdate"
)

func (in installer) updateStatus() (*hostupdate.Status, error) {
	return hostupdate.ReadStatus(in.programDir())
}

func (in installer) startUpdater(context.Context) error { return in.pc.startUpdater() }

// startUpdater does what VPS Agent does when the VPS asks for an update. It is no error when the service runs already.
func startUpdater() error {
	isThere, err := withService(updaterService, func(service *mgr.Service) error {
		if err := service.Start(lookNow); !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return err
		}
		return nil
	})
	if err == nil && !isThere {
		err = errors.New("There is no service " + updaterService)
	}
	return err
}
