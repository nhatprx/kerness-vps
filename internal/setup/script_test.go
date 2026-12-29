package setup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/agent"
)

func TestScript(t *testing.T) {
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("needs PowerShell; see README")
	}
	modules, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	calls, vms := filepath.Join(dir, "calls"), filepath.Join(dir, "vms")
	t.Setenv("PSModulePath", modules+string(os.PathListSeparator)+os.Getenv("PSModulePath"))
	t.Setenv("FAKE_CALLS", calls)
	t.Setenv("FAKE_VMS", vms)
	do := func(machines string, request map[string]any, into any) (string, error) {
		t.Helper()
		os.WriteFile(vms, []byte(machines), 0o600)
		os.WriteFile(calls, nil, 0o600)
		err := agent.RunScript(t.Context(), pwsh, "setup.ps1", request, into)
		raw, _ := os.ReadFile(calls)
		return string(raw), err
	}
	create := map[string]any{"action": "create", "name": "vps", "folder": dir, "image": "u.vhd", "cd": "setup.iso", "pipe": `\\.\pipe\x`,
		"mac": "00155D010401", "cpu": 16, "minGB": 2, "startupGB": 4, "maxGB": 24, "diskGB": 300, "autoStart": "Start"}

	got, err := do("other 00155D999999 /x\n", create, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"convert u.vhd Dynamic", "resize 300", "new vps generation 2 memory 4 on Standardswitch", "cpu 16", "memory 2 to 24",
		"set Start ShutDown Disabled", "firmware On MicrosoftUEFICertificateAuthority", "mac 00155D010401\n", "cd setup.iso", "the-disk", `com1 \\.\pipe\x`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if got, err := do("old 00155D010401 /x\n", create, nil); err != nil || strings.Contains(got, "mac 00155D010401\n") || !strings.Contains(got, "mac 00155D") {
		t.Errorf("a second machine with the same MAC: %v\n%s", err, got)
	}
	if got, err := do("vps 00155D010401 /x\n", create, nil); err == nil || got != "" {
		t.Errorf("replaced a machine: %v\n%s", err, got)
	}

	var exists bool
	if _, err := do("vps 1 /x\n", map[string]any{"action": "exists", "name": "v*"}, &exists); err != nil || exists {
		t.Errorf("a pattern matched: %v %v", exists, err)
	}
	remove := map[string]any{"action": "remove", "name": "vps", "folder": dir}
	if got, err := do("vps 1 /somewhere/else\n", remove, nil); err == nil || got != "" {
		t.Errorf("removed a machine of somebody else: %v\n%s", err, got)
	}
	if got, err := do("vps 1 "+dir+"/vps\n", remove, nil); err != nil || got != "off vps\nremove vps\n" {
		t.Errorf("%v\n%s", err, got)
	}
}
