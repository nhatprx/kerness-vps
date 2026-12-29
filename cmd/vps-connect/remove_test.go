package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Windows does not let a program delete its own file, and people remove vps-connect with the installed copy.
func TestTheInstalledCopyCanRemoveItself(t *testing.T) {
	const folder = "TEST_REMOVE_FOLDER"
	if dir := os.Getenv(folder); dir != "" { // the copy that is started below
		left, err := removeFiles(dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(left); (runtime.GOOS == "windows") != (err == nil) {
			t.Fatalf("left %q: %v", left, err)
		}
		return
	}
	dir, temporary := filepath.Join(t.TempDir(), "VPS Control"), t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "vps-connect.exe")
	if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(program, raw, 0o700),
		os.WriteFile(filepath.Join(dir, installedKey), []byte("key"), 0o600)); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "-test.run=^"+t.Name()+"$")
	cmd.Dir = temporary
	cmd.Env = append(os.Environ(), folder+"="+dir, "TMP="+temporary, "TEMP="+temporary, "TMPDIR="+temporary)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
}

// Setup and a downloaded program remove the installed one from outside, and must not move themselves.
func TestRemoveFromAnotherFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VPS Control")
	if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, installedKey), []byte("key"), 0o600)); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time there is nothing left
		if left, err := removeFiles(dir); left != "" || err != nil {
			t.Fatalf("left %q: %v", left, err)
		}
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
}
