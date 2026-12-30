// Command vps-agent runs on the computer that hosts the VPS. It lets the dashboard change how much CPU and memory the VPS
// may use. What is special about a system is in the files with its name.
package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"vps-control/internal/agent"
	"vps-control/internal/release"
	"vps-control/internal/tunnel"
)

const (
	keyFile      = "agent.conf"
	settingsFile = "agent.json"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" { // an installer asks, see internal/hostupdate
		fmt.Println(cmp.Or(release.Version, "development"))
		return
	}
	log.SetFlags(log.Ldate | log.Ltime)
	isService, err := runService(os.Args[1:]) // when the system has started it
	if err != nil {
		log.Fatal(err)
	}
	if !isService {
		os.Exit(installPrograms(os.Args[1:]))
	}
}

// openAgent is the agent with what its installation has left in dir.
func openAgent(dir string) (*agent.Agent, *tunnel.KeyFile, error) {
	settings, key, err := load(dir)
	if err != nil {
		return nil, nil, err
	}
	vm, err := newMachine(dir, settings)
	if err != nil {
		return nil, nil, err
	}
	a := agent.New(settings, vm, newSensors())
	setUpdater(a)
	a.Files, a.NowFile = ordersFolder(dir), nowFile(dir)
	return a, key, nil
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
