//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"vps-control/internal/agent"
	"vps-control/internal/tunnel"
)

// The page Host must accept what the VPS has already, also after an update of an agent that saved a lower limit.
func TestLimitsOnASmallPC(t *testing.T) {
	const script = `$request = $env:VPS_AGENT_REQUEST | ConvertFrom-Json
if ($request.action -eq 'list') { '{"result":["vps"]}' } else { '{"result":{"cpu":%d,"minGB":2,"maxGB":%d,"hostCPU":%d,"hostMemory":%d}}' }
`
	for _, tc := range []struct {
		name                        string
		threads, hostGB, cpu, vpsGB int // what the PC and the VPS have
		savedCPU, savedGB           int
		o                           options
		wantCPU, wantGB             int
	}{
		{name: "new", threads: 4, hostGB: 8, cpu: 2, vpsGB: 4, wantCPU: 2, wantGB: 4},
		{name: "a limit that was too low", threads: 4, hostGB: 8, cpu: 2, vpsGB: 4, savedCPU: 1, savedGB: 1, wantCPU: 2, wantGB: 4},
		{name: "10 GB", threads: 8, hostGB: 10, cpu: 4, vpsGB: 4, savedCPU: 4, savedGB: 2, wantCPU: 4, wantGB: 4},
		{name: "a limit that the owner chose", threads: 20, hostGB: 32, cpu: 16, vpsGB: 24, savedCPU: 3, savedGB: 5, wantCPU: 3, wantGB: 5},
		{name: "low, but enough for the VPS", threads: 20, hostGB: 32, cpu: 1, vpsGB: 2, savedCPU: 1, savedGB: 2, wantCPU: 1, wantGB: 2},
		{name: "asked for", threads: 20, hostGB: 32, cpu: 2, vpsGB: 4, savedCPU: 3, savedGB: 5, o: options{cpu: 1, memoryGB: 1}, wantCPU: 1, wantGB: 1},
		{name: "never more than the PC has", threads: 1, hostGB: 3, wantCPU: 1, wantGB: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{scriptFile: fmt.Sprintf(script, tc.cpu, tc.vpsGB, tc.threads, tc.hostGB<<30)}
			if tc.savedCPU > 0 {
				files[settingsFile] = fmt.Sprintf(`{"vmName":"vps","limitCPU":%d,"limitMemoryGB":%d}`, tc.savedCPU, tc.savedGB)
			}
			for name, text := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := chooseSettings(dir, tc.o)
			if want := (agent.Settings{VMName: "vps", LimitCPU: tc.wantCPU, LimitMemoryGB: tc.wantGB}); err != nil || got != want {
				t.Errorf("%+v, %v; want %+v", got, err, want)
			}
		})
	}
}

func TestUpdateKeepsLearnedAddresses(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyFile)
	if got := learnedAddresses(path, []byte("a key")); got != nil {
		t.Errorf("before the first installation: %q", got)
	}
	if err := os.WriteFile(path, []byte("a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := learnedAddresses(path, []byte("a key")); len(got) != 0 {
		t.Errorf("before the first connection: %q", got)
	}
	const learned = "home.example.com:51820, 192.0.2.77:51820\n"
	if err := os.WriteFile(tunnel.AddressesFile(path), []byte(learned), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := learnedAddresses(path, []byte("a key")); string(got) != learned {
		t.Errorf("an update: %q", got)
	}
	if got := learnedAddresses(path, []byte("a new key")); got != nil {
		t.Errorf("a new key: %q", got)
	}
}
