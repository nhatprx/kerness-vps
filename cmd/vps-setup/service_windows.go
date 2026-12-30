package main

import (
	"context"
	"errors"
)

// runService is for the service that updates the programs on this PC. This version does not register it yet.
func (in installer) runService(context.Context, bool) error {
	return errors.New("This version has no service of its own yet. To bring the programs on this PC up to date, use the command update")
}
