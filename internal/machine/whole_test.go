//go:build !windows

package machine

import (
	"os"
	"path/filepath"
	"testing"

	"vps-control/internal/host"
)

func TestTheComputerItself(t *testing.T) {
	before := dashboardEvents
	t.Cleanup(func() { dashboardEvents = before })
	dashboardEvents = filepath.Join(t.TempDir(), "cgroup.events")
	w := Whole{Name: "home"}
	for text, want := range map[string]bool{"": false, "populated 0\nfrozen 0\n": false, "populated 1\nfrozen 0\n": true} {
		if err := os.WriteFile(dashboardEvents, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		s, isRunning, err := w.Status(t.Context())
		if err != nil || isRunning != want || !s.Whole || s.VMName != "home" || s.CPU < 1 || s.MemoryAssigned != s.HostMemory || s.HostMemory == 0 {
			t.Errorf("%q: %+v, %v, %v", text, s, isRunning, err)
		}
	}
	if w.Configure(t.Context(), host.Config{CPU: 1, MinGB: 1, MaxGB: 1}, true) == nil {
		t.Error("it promises another share")
	}
}
