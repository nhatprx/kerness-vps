package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Of several switches to the outside, the machine gets one that has a cable.
func TestJoinHomeNetworkWithACable(t *testing.T) {
	shell, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("needs PowerShell; see CONTRIBUTING.md")
	}
	modules, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PSModulePath", modules)
	for _, c := range []struct{ name, dock, board, want string }{
		{"the second one", "Disconnected", "Up", "connect Board\n"},
		{"the first one", "Up", "Disconnected", "connect Dock\n"},
		{"both", "Up", "Up", "connect Dock\n"},
		{"none", "Disconnected", "Disconnected", "connect Dock\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "vm.json")
			machine := `{"Name":"vps","Id":1,"State":"Off","Switch":"Default Switch","HasLan":false,"Switches":[
				{"Name":"Dock","SwitchType":"External","NetAdapterInterfaceDescription":"USB Ethernet"},
				{"Name":"Board","SwitchType":"External","NetAdapterInterfaceDescription":"Intel Ethernet"}],"Adapters":[
				{"Name":"Ethernet 2","InterfaceDescription":"USB Ethernet","Status":"` + c.dock + `","MediaType":"802.3"},
				{"Name":"Ethernet","InterfaceDescription":"Intel Ethernet","Status":"` + c.board + `","MediaType":"802.3"}]}`
			if err := os.WriteFile(file, []byte(machine), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("FAKE_VM", file)
			vm := HyperV{PowerShell: shell, Script: "hyperv.ps1", VMName: "vps"}
			if _, err := vm.JoinHomeNetwork(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(file + ".log"); string(got) != c.want {
				t.Errorf("%q, want %q", got, c.want)
			}
		})
	}
}
