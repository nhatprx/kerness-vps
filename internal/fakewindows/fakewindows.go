// Package fakewindows lets tests run the PowerShell scripts without touching Windows or Hyper-V.
package fakewindows

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

//go:embed guard.ps1
var guard []byte

// Script makes the test use the commands in module instead of the real ones. Running guarded runs script, but only when
// all of its commands are fake or harmless. On Windows this uses the PowerShell that is a part of it, like the programs do.
func Script(t testing.TB, script, module string) (powerShell, guarded string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		powerShell = filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	} else {
		var err error
		if powerShell, err = exec.LookPath("pwsh"); err != nil {
			t.Skip("needs PowerShell; see CONTRIBUTING.md")
		}
	}
	for name, file := range map[string]string{"FAKE_SCRIPT": script, "FAKE_MODULE": module} {
		path, err := filepath.Abs(file)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(name, path)
	}
	guarded = filepath.Join(t.TempDir(), "guard.ps1")
	if err := os.WriteFile(guarded, guard, 0o600); err != nil {
		t.Fatal(err)
	}
	return powerShell, guarded
}
