package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"vps-control/internal/fakewindows"
	"vps-control/internal/host"
)

const fakeMachine = `{"Name":"máy chủ's $(1)","Id":1,"State":"Running","ProcessorCount":4,"DynamicMemoryEnabled":false,"MemoryStartup":17179869184,
"MemoryMinimum":536870912,"MemoryMaximum":1099511627776,"MemoryAssigned":17179869184,"HostFree":17179869184,"StopFails":"","StartFailures":0,
"Switch":"Default Switch","HasLan":false,"ConnectFails":false,"Cables":["Up"]}`

// fakeHyperV runs the real script with PowerShell against testdata/Hyper-V. changes are pairs of old and new text in fakeMachine.
func fakeHyperV(t *testing.T, changes ...string) (vm HyperV, calls func() []string) {
	t.Helper()
	shell, script := fakewindows.Script(t, "hyperv.ps1", "testdata/Hyper-V/Hyper-V.psm1")
	file := filepath.Join(t.TempDir(), "vm.json")
	if err := os.WriteFile(file, []byte(strings.NewReplacer(changes...).Replace(fakeMachine)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_VM", file)
	return HyperV{PowerShell: shell, Script: script, VMName: "máy chủ's $(1)"}, func() []string {
		raw, _ := os.ReadFile(file + ".log")
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

func TestHyperVRestart(t *testing.T) {
	vm, calls := fakeHyperV(t, `"StartFailures":0`, `"StartFailures":2`)
	ctx := t.Context()
	if names, err := vm.VMs(ctx); err != nil || !reflect.DeepEqual(names, []string{vm.VMName, "other"}) {
		t.Errorf("machines %q, %v", names, err)
	}
	// Fixed memory is a range of one value.
	want := host.Status{VMName: vm.VMName, CPU: 4, MinGB: 16, MaxGB: 16, MemoryAssigned: 16 << 30, HostCPU: 20, HostMemory: 32 << 30}
	if got, running, err := vm.Status(ctx); err != nil || !running || !reflect.DeepEqual(got, want) {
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

// Whatever happens during a change, the machine must run afterwards: nobody can reach the dashboard to start it.
func TestHyperVFailures(t *testing.T) {
	ctx := t.Context()
	for _, c := range []struct {
		name    string
		changes []string
		config  host.Config
		err     string
		calls   []string
	}{
		{"processors", nil, host.Config{CPU: 21, MinGB: 2, MaxGB: 16}, "too many processors",
			[]string{"stop", "cpu 4 nested ", "memory 0 16 0", "start"}},
		{"too much memory to start", nil, host.Config{CPU: 8, MinGB: 20, MaxGB: 24}, "not enough memory",
			[]string{"stop", "cpu 8 nested False", "memory 20 20 24", "autostart Start", "cpu 4 nested ", "memory 0 16 0", "start"}},
		{"too much memory, from a range", []string{`"DynamicMemoryEnabled":false`, `"DynamicMemoryEnabled":true`}, host.Config{CPU: 8, MinGB: 20, MaxGB: 24}, "not enough memory",
			[]string{"stop", "cpu 8 nested False", "memory 20 20 24", "autostart Start", "cpu 4 nested ", "memory 0.5 16 1024", "start"}},
		{"stops with an error", []string{`"StopFails":""`, `"StopFails":"off"`}, host.Config{CPU: 8, MinGB: 2, MaxGB: 16}, "lost the connection",
			[]string{"stop", "cpu 4 nested ", "memory 0 16 0", "start"}},
		{"does not stop", []string{`"StopFails":""`, `"StopFails":"on"`}, host.Config{CPU: 8, MinGB: 2, MaxGB: 16}, "does not answer", []string{""}},
	} {
		t.Run(c.name, func(t *testing.T) {
			vm, calls := fakeHyperV(t, c.changes...)
			before, _, err := vm.Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := vm.Configure(ctx, c.config, true); err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("error: %v", err)
			}
			if got := calls(); !reflect.DeepEqual(got, c.calls) {
				t.Errorf("calls %q, want %q", got, c.calls)
			}
			if after, running, err := vm.Status(ctx); err != nil || !running || !reflect.DeepEqual(after, before) {
				t.Errorf("was %+v, is %+v, %v, %v", before, after, running, err)
			}
		})
	}
}

func TestHyperVRequests(t *testing.T) {
	vm, calls := fakeHyperV(t)
	for _, name := range []string{"*", "", "other*", "missing"} {
		vm.VMName = name
		if _, _, err := vm.Status(t.Context()); err == nil {
			t.Errorf("%q matched a machine", name)
		}
	}
	for _, action := range []string{"", "Status", "remove"} {
		if err := vm.run(t.Context(), scriptRequest{Action: action}, nil); err == nil || !strings.Contains(err.Error(), "unknown action") {
			t.Errorf("%q: %v", action, err)
		}
	}
	if got := calls(); !reflect.DeepEqual(got, []string{""}) {
		t.Errorf("calls %q", got)
	}
}

func TestJoinHomeNetwork(t *testing.T) {
	const newSwitch = "new switch LAN on Ethernet shared True note Made by VPS Control"
	vm, calls := fakeHyperV(t)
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
	if got, want := calls(), []string{newSwitch, "connect LAN", "connect Default Switch"}; !reflect.DeepEqual(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}

	for name, c := range map[string]struct {
		changes []string
		works   bool
		calls   []string
	}{
		"no cable":             {[]string{`"Up"`, `"Disconnected"`}, false, []string{""}},
		"no adapter":           {[]string{`"Up"`, ``}, false, []string{""}},
		"two cables":           {[]string{`"Up"`, `"Up","Up"`}, false, []string{""}},
		"a switch of somebody": {[]string{`"HasLan":false`, `"HasLan":true`, `"Up"`, `"Disconnected"`}, true, []string{"connect LAN"}},
		"on no switch yet":     {[]string{`"Default Switch"`, `null`}, true, []string{newSwitch, "connect LAN"}},
		"fails midway":         {[]string{`"ConnectFails":false`, `"ConnectFails":true`}, false, []string{newSwitch}},
	} {
		t.Run(name, func(t *testing.T) {
			vm, calls := fakeHyperV(t, c.changes...)
			if _, err := vm.JoinHomeNetwork(t.Context()); (err == nil) != c.works {
				t.Error(err)
			}
			if got := calls(); !reflect.DeepEqual(got, c.calls) {
				t.Errorf("calls %q, want %q", got, c.calls)
			}
		})
	}
}
