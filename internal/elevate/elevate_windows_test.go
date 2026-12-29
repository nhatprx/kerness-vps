package elevate

import (
	"os"
	"slices"
	"testing"
)

// This program also stands for the one that gets the rights.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "uninstall" {
		if slices.Equal(os.Args[2:], []string{"--yes", `C:\a folder\with "quotes"\`, ""}) {
			os.Exit(10)
		}
		os.Exit(3)
	}
	os.Exit(m.Run())
}

// The verb "open" asks nobody, and is the same otherwise.
func TestTheExitCodeComesBack(t *testing.T) {
	const hidden = 0
	if code, err := wait(start("open", []string{"uninstall", "--yes", `C:\a folder\with "quotes"\`, ""}, hidden)); code != 10 || err != nil {
		t.Errorf("%d, %v", code, err)
	}
	if _, err := wait(start("a verb that no program has", nil, hidden)); err == nil {
		t.Error("nobody hears that it did not start")
	}
}
