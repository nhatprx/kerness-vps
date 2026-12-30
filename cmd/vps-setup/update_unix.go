//go:build !windows

package main

import (
	"context"
	"os"
	"time"

	"vps-control/internal/hostupdate"
)

func (g guest) updateStatus() (*hostupdate.Status, error) { return nil, errNone }
func (g guest) startUpdater(context.Context) error        { return errNone }

func (h host) updateStatus() (*hostupdate.Status, error) { return hostupdate.ReadStatus(h.updates) }

// startUpdater does what VPS Agent does when the VPS asks for an update: the system watches this file.
func (h host) startUpdater(context.Context) error {
	now := time.Now()
	return os.Chtimes(h.trigger, now, now)
}
