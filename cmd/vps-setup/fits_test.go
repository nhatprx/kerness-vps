//go:build windows

package main

import "testing"

// All that would make the installation fail in its middle has to show before the questions.
func TestFits(t *testing.T) {
	for _, tc := range []struct {
		cables int
		shared bool
		want   bool
	}{
		{1, false, true}, {0, false, false}, {2, false, false}, {2, true, true},
	} {
		if err := (facts{Cables: tc.cables, IsShared: tc.shared}).fits(); (err == nil) != tc.want {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
