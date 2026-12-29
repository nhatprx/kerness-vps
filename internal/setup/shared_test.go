package setup

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"vps-control/internal/agent"
)

// Two network cables are only a problem without a switch that says which one to use.
func TestSharedMeansASwitchWithACable(t *testing.T) {
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("needs PowerShell; see README")
	}
	modules, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PSModulePath", modules+string(os.PathListSeparator)+os.Getenv("PSModulePath"))
	for kind, want := range map[string]bool{"External": true, "Internal": false, "Private": false} {
		t.Setenv("FAKE_SWITCH", kind)
		got := !want
		if err := agent.RunScript(t.Context(), pwsh, "setup.ps1", map[string]any{"action": "shared"}, &got); err != nil || got != want {
			t.Errorf("%s: %v, %v", kind, got, err)
		}
	}
}
