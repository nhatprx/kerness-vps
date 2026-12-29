//go:build !windows

package elevate

import (
	"os"
	"path/filepath"
	"testing"
)

// This program also stands for the one that gets the rights.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "uninstall" && os.Args[2] == "a b" {
		os.Exit(10)
	}
	os.Exit(m.Run())
}

func TestSudo(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if _, err := AndWait("uninstall", "a b"); err == nil {
		t.Error("nobody hears that there is no sudo")
	}
	// It wants "--", or a program could be taken for an option.
	script := "#!/bin/sh\n[ \"$1\" = -- ] || exit 7\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if code, err := AndWait("uninstall", "a b"); code != 10 || err != nil {
		t.Errorf("%d, %v", code, err)
	}
}

func TestPerson(t *testing.T) {
	isRoot := os.Geteuid() == 0
	for id, want := range map[string]string{"": "", "0": "", "-1": "", "x": "", "1": "1"} { // 1 is the account daemon
		t.Setenv("SUDO_UID", id)
		person, err := Person()
		if err != nil {
			t.Errorf("%q: %v", id, err)
			continue
		}
		if got := person != nil; got != (want != "" && isRoot) || got && person.Uid != want {
			t.Errorf("%q: %+v", id, person)
		}
	}
}
