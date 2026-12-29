package elevate

import "testing"

func TestServiceSID(t *testing.T) {
	// The second one is of Windows itself, see "sc showsid TrustedInstaller".
	for name, want := range map[string]string{
		"vps-agent":        "S-1-5-80-2302027706-3541586860-1366139215-3895919285-3486629940",
		"TrustedInstaller": "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464",
	} {
		if got := ServiceSID(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
