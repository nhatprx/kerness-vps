package elevate

import (
	"errors"
	"os"
	"path/filepath"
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

func TestNewFolder(t *testing.T) {
	temp, programs := t.TempDir(), t.TempDir()
	t.Setenv("TMP", temp)
	for isPerson, want := range map[bool]string{true: temp, false: programs} {
		folder, err := newFolder("vps-control-", isPerson, func() (string, error) { return programs, nil })
		if err != nil || filepath.Dir(folder) != want {
			t.Errorf("without rights %v: %s, %v", isPerson, folder, err)
		}
	}
	noFolder := errors.New("no such folder")
	if folder, err := newFolder("vps-control-", false, func() (string, error) { return "", noFolder }); folder != "" || err != noFolder {
		t.Errorf("used %q instead: %v", folder, err)
	}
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
