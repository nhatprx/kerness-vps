package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"vps-control/internal/host"
)

const fakeMachine = `{"Name":"vps's $(1)","Id":1,"State":"Running","ProcessorCount":4,"DynamicMemoryEnabled":false,"MemoryStartup":17179869184,
"MemoryMinimum":536870912,"MemoryMaximum":1099511627776,"MemoryAssigned":17179869184,"StopFails":false,"StartFailures":0,
"Switch":"Default Switch","HasLan":false,"Cable":"Up"}`

// fakeHyperV runs the real script with PowerShell against testdata/Hyper-V.
func fakeHyperV(t *testing.T, machine string) (vm HyperV, calls func() []string) {
	t.Helper()
	shell, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("needs PowerShell; see README")
	}
	modules, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "vm.json")
	if err := os.WriteFile(file, []byte(machine), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PSModulePath", modules)
	t.Setenv("FAKE_VM", file)
	return HyperV{PowerShell: shell, Script: "hyperv.ps1", VMName: "vps's $(1)"}, func() []string {
		raw, _ := os.ReadFile(file + ".log")
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

func TestHyperVRestart(t *testing.T) {
	vm, calls := fakeHyperV(t, strings.Replace(fakeMachine, `"StartFailures":0`, `"StartFailures":2`, 1))
	ctx := t.Context()
	if names, err := vm.VMs(ctx); err != nil || !reflect.DeepEqual(names, []string{vm.VMName, "other"}) {
		t.Errorf("machines %q, %v", names, err)
	}
	// Fixed memory is a range of one value.
	want := host.Status{VMName: vm.VMName, CPU: 4, MinGB: 16, MaxGB: 16, MemoryAssigned: 16 << 30, HostCPU: 20, HostMemory: 32 << 30}
	if got, running, err := vm.Status(ctx); err != nil || !running || got != want {
		t.Errorf("status %+v, %v, %v", got, running, err)
	}
	if err := vm.Configure(ctx, host.Config{CPU: 8, MinGB: 2, MaxGB: 16}, false); err == nil {
		t.Error("a change that needs a restart worked without one")
	}
	if err := vm.Configure(ctx, host.Config{CPU: 8, MinGB: 2, MaxGB: 16}, true); err != nil {
		t.Fatal(err)
	}
	if err := vm.Configure(ctx, host.Config{CPU: 8, MinGB: 1, MaxGB: 24}, false); err != nil {
		t.Fatal(err)
	}
	if got, want := calls(), []string{"stop", "cpu 8 nested False", "memory 2 4 16", "autostart Start", "start", "memory 1 0 24"}; !reflect.DeepEqual(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	if got, _, err := vm.Status(ctx); err != nil || got.CPU != 8 || !got.DynamicMemory || got.MinGB != 1 || got.MaxGB != 24 {
		t.Errorf("status %+v, %v", got, err)
	}
}

func TestHyperVFailures(t *testing.T) {
	vm, calls := fakeHyperV(t, fakeMachine)
	ctx := t.Context()
	// The change fails while the machine is off. It must be started again anyway.
	if err := vm.Configure(ctx, host.Config{CPU: 21, MinGB: 2, MaxGB: 16}, true); err == nil || !strings.Contains(err.Error(), "too many processors") {
		t.Errorf("error: %v", err)
	}
	if got := calls(); !reflect.DeepEqual(got, []string{"stop", "start"}) {
		t.Errorf("calls %q", got)
	}
	vm.VMName = "*"
	if _, _, err := vm.Status(ctx); err == nil {
		t.Error("a wildcard matched a machine")
	}

	vm, calls = fakeHyperV(t, strings.Replace(fakeMachine, `"StopFails":false`, `"StopFails":true`, 1))
	if err := vm.Configure(ctx, host.Config{CPU: 8, MinGB: 2, MaxGB: 16}, true); err == nil {
		t.Error("a machine that does not shut down was changed")
	}
	if got := calls(); !reflect.DeepEqual(got, []string{""}) {
		t.Errorf("calls %q", got)
	}
}

func TestJoinHomeNetwork(t *testing.T) {
	vm, calls := fakeHyperV(t, fakeMachine)
	undo, err := vm.JoinHomeNetwork(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if again, err := vm.JoinHomeNetwork(t.Context()); err != nil || again != nil { // is there already
		t.Error("moved twice", err)
	}
	if err := undo(); err != nil {
		t.Error(err)
	}
	if got, want := calls(), []string{"new switch LAN on Ethernet shared True", "connect LAN", "connect Default Switch"}; !reflect.DeepEqual(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}

	vm, calls = fakeHyperV(t, strings.Replace(fakeMachine, `"Cable":"Up"`, `"Cable":"Disconnected"`, 1))
	if _, err := vm.JoinHomeNetwork(t.Context()); err == nil || calls()[0] != "" {
		t.Errorf("without a cable: %v, calls %q", err, calls())
	}
}
