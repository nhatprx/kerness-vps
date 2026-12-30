//go:build !windows

package main

import "vps-control/internal/agent"

// setUpdater gives the agent what starts an update of the programs on this computer. There is none yet.
func setUpdater(*agent.Agent) {}
