package fakewindows

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The commands here are harmless even if the guard lets them through.
func TestGuard(t *testing.T) {
	dir := t.TempDir()
	module, script := filepath.Join(dir, "Hyper-V.psm1"), filepath.Join(dir, "script.ps1")
	if err := os.WriteFile(module, []byte("function Get-VM { 'fake machine' }\nfunction powercfg.exe { \"fake $args\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(code string) (string, error) {
		t.Helper()
		if err := os.WriteFile(script, []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
		powerShell, guarded := Script(t, script, module)
		out, err := exec.Command(powerShell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", guarded).CombinedOutput()
		return strings.ReplaceAll(string(out), "\r", ""), err
	}
	// Names that Windows has too.
	if out, err := run("function Get-Own { Get-VM }\nGet-Own\npowercfg.exe /list"); err != nil || out != "fake machine\nfake /list\n" {
		t.Errorf("%v\n%s", err, out)
	}
	for _, real := range []string{
		"Get-VMHost", "Hyper-V\\Get-VMHost", "Get-NetAdapter", "Get-Service", "hostname.exe", "hostname", "Get-Date", "& $command", "'x' | % { Get-VMHost }",
		"function Get-Own { if ($false) { Get-VMHost } }",
	} {
		if out, err := run("Get-VM\n" + real); err == nil || strings.Contains(out, "fake machine") {
			t.Errorf("%s: %v\n%s", real, err, out)
		}
	}
}
