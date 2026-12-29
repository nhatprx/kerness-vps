package setup

import "testing"

// Two network cables are only a problem without a switch that says which one to use.
func TestSharedMeansASwitchWithACable(t *testing.T) {
	s := newScripted(t)
	for kind, want := range map[string]bool{"External": true, "Internal": false, "Private": false} {
		t.Setenv("FAKE_SWITCH", kind)
		got := !want
		if _, err := s.do(request{"action": "shared"}, &got); err != nil || got != want {
			t.Errorf("%s: %v, %v", kind, got, err)
		}
	}
}
