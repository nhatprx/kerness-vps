// Command vps-agent runs on the computer that hosts the VPS. It lets the dashboard change how much CPU and memory the VPS
// may use. What is special about a system is in the files with its name.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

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

// agents are one for each VPS on this computer. They share this program, and know nothing of each other.
type agents []oneAgent

type oneAgent struct {
	*agent.Agent
	key *tunnel.KeyFile
}

func (list agents) run(ctx context.Context) {
	var running sync.WaitGroup
	for _, a := range list {
		running.Go(func() { a.Run(ctx, a.key) })
	}
	running.Wait()
}

// openAgents leaves out one that cannot be opened: the other VPSs still need theirs.
func openAgents(root string) (list agents, err error) {
	for _, dir := range foldersIn(root) {
		a, key, e := openAgent(root, dir)
		if e != nil {
			log.Printf("What is in %s cannot be used: %v", dir, e)
			err = errors.Join(err, e)
			continue
		}
		list = append(list, oneAgent{a, key})
	}
	if len(list) > 0 {
		return list, nil
	}
	return nil, err
}

// foldersIn has a folder for each VPS. That of the main one is root itself.
func foldersIn(root string) (dirs []string) {
	others, _ := filepath.Glob(filepath.Join(root, agent.OthersFolder, "*", keyFile)) // the pattern is fine
	if _, err := os.Stat(filepath.Join(root, keyFile)); err == nil || len(others) == 0 {
		dirs = append(dirs, root)
	}
	for _, key := range others {
		dirs = append(dirs, filepath.Dir(key))
	}
	return dirs
}

// openAgent is the agent for one VPS, with what its installation has left in dir. root also has what all of them need.
func openAgent(root, dir string) (*agent.Agent, *tunnel.KeyFile, error) {
	settings, key, err := load(dir)
	if err != nil {
		return nil, nil, err
	}
	vm, err := newMachine(root, settings)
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
