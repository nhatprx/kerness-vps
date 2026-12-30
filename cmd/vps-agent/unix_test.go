//go:build !windows

package main

import (
	"errors"
	"strings"
	"testing"
)

// The units and somebody who opens the program by hand both hear that this system is not ready.
func TestNotYet(t *testing.T) {
	for args, want := range map[string]bool{"": false, "help": false, "run": true, "machine vps": true} {
		isService, err := runService(strings.Fields(args))
		if isService != want || errors.Is(err, errNotYet) != want {
			t.Errorf("%q: %v, %v", args, isService, err)
		}
	}
	if code := installPrograms(nil); code == 0 {
		t.Error("it did nothing, and says that it worked")
	}
	if _, _, err := openAgent(t.TempDir()); err == nil {
		t.Error("there is no agent")
	}
}
