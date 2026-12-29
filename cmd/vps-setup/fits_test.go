//go:build windows

package main

import "testing"

// All that would make the installation fail in its middle has to show before the questions.
func TestFits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cables int
		shared bool
		want   bool
	}{
		{usualName, 1, false, true}, {usualName, 0, false, false}, {usualName, 2, false, false}, {usualName, 2, true, true},
		{"vps-test", 0, false, true}, {"vps-test", 2, false, true},
	} {
		if err := (facts{Cables: tc.cables, IsShared: tc.shared}).fits(plan{Name: tc.name}); (err == nil) != tc.want {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
