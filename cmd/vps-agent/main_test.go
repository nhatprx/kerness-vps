package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/agent"
	"vps-control/internal/tunnel"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// key is for a VPS that nobody can reach.
func key(t *testing.T) string {
	t.Helper()
	state, err := tunnel.LoadState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SetEndpoint("vps.invalid"); err != nil {
		t.Fatal(err)
	}
	file, err := state.AddAgent()
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// One service looks after all VPSs. Version 1.0.2 only knew the main one, whose files have not moved. A VPS with damaged
// files must not keep the agent away from the others.
func TestOneAgentForEach(t *testing.T) {
	for have, want := range map[string]string{
		"vps": "vps", "vps web shop": "vps shop web", "web": "web", "vps web-broken": "vps", "vps-broken web": "web", "vps-broken": "error", "": "error",
	} {
		root := t.TempDir()
		for _, name := range strings.Fields(have) {
			name, isBroken := strings.CutSuffix(name, "-broken")
			dir := root
			if name != "vps" {
				dir = filepath.Join(root, agent.OthersFolder, name)
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, keyFile), key(t))
			if write(t, filepath.Join(dir, settingsFile), `{"vmName":"`+name+`","limitCPU":2,"limitMemoryGB":4}`); isBroken {
				write(t, filepath.Join(dir, settingsFile), "{")
			}
		}
		list, err := openAgents(root)
		got := map[bool]string{true: "error"}[err != nil]
		folders := map[string]bool{}
		for _, one := range list {
			name := filepath.Base(filepath.Dir(one.NowFile))
			if name != "web" && name != "shop" { // the main one has no folder of its own
				name = "vps"
			}
			got = strings.TrimSpace(got + " " + name)
			folders[string(one.Files)], folders[filepath.Dir(one.NowFile)] = true, true
		}
		if got != want || len(folders) < len(list) {
			t.Errorf("with %q: %q, %v, they write in %v", have, got, err, folders)
		}
	}
}
