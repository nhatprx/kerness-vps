//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"

	"vps-control/internal/agent"
)

var errNotYet = errors.New("This computer cannot have a VPS of its own yet")

// runService is for the units: "run" is the agent, and "machine NAME" looks after one VPS.
func runService(args []string) (isService bool, err error) {
	if len(args) == 0 || args[0] != "run" && args[0] != "machine" {
		return false, nil
	}
	return true, errNotYet
}

// installPrograms has nothing to do: here, vps-setup puts this program in its place.
func installPrograms([]string) (code int) {
	fmt.Fprintln(os.Stderr, "This program is a part of VPS Control, and vps-setup starts it. There is nothing to do by hand.")
	return 2
}

func newMachine(string, agent.Settings) (agent.VM, error) { return nil, errNotYet }
