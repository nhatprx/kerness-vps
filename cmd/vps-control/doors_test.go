package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"vps-control/internal/store"
)

func TestSocketOfADoor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such rights")
	}
	top, err := os.MkdirTemp("", "d") // short, because the path of a socket has to be
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(top) })
	dir := filepath.Join(top, "door")
	socket := filepath.Join(dir, "owner.sock")
	if _, err := listenAtDoor(socket); err == nil {
		t.Error("it listens without the folder")
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for mode, isRight := range map[os.FileMode]bool{0o710: true, 0o700: true, 0o711: false, 0o770: false, 0o755: false} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		for range 2 { // the second time, the socket of the first is still there
			_, err := listenAtDoor(socket)
			if (err == nil) != isRight {
				t.Errorf("a folder with %v: %v", mode, err)
			}
			if err != nil {
				continue
			}
			if info, err := os.Lstat(socket); err != nil || info.Mode().Perm() != 0o660 {
				t.Errorf("the socket: %v, %v", info, err)
			}
		}
	}
}

func TestOnlyANewVPSHasAFirstRun(t *testing.T) {
	isNew := func(dir string) (is bool) {
		st, err := openStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := st.FirstRun(&is); err != nil {
			t.Fatal(err)
		}
		return is
	}
	fresh, updated := t.TempDir(), t.TempDir()
	st, err := store.Open(filepath.Join(updated, database)) // as a version from before does
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if !isNew(fresh) || !isNew(fresh) || isNew(updated) {
		t.Error("the first run is not for new ones only, or not until it was seen")
	}
}
