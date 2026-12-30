package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const role = "VPS_TEST_ROLE"

// The programs in these tests are copies of this test: one is vps.exe, and one is what it starts.
func TestMain(m *testing.M) {
	self, _ := os.Executable()
	switch {
	case os.Getenv(role) == "":
		os.Exit(m.Run())
	case filepath.Base(self) != setupFile:
		main()
	}
	if waits(os.Args[1:]) {
		return
	}
	folder, _ := os.Getwd()
	fmt.Printf("%q in %s", os.Args[1:], folder)
	fmt.Fprint(os.Stderr, "problems")
	os.Exit(10)
}

func program(t *testing.T, path string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err := errors.Join(err, os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, raw, 0o700)); err != nil {
		t.Fatal(err)
	}
}

func install(t *testing.T) (vps string) {
	t.Helper()
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(role, "yes")
	vps = filepath.Join(folder, "bin", "vps.exe")
	program(t, vps)
	program(t, filepath.Join(folder, setupFile))
	return vps
}

func TestItStartsTheInstalledProgram(t *testing.T) {
	vps := install(t)
	// What is in the current folder must not count, whatever its name.
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(elsewhere, setupFile), []byte("planted"), 0o700); err != nil {
		t.Fatal(err)
	}
	args := []string{"connect", `C:\My keys\a "b".conf`, "", "--window"}
	cmd := exec.Command(vps, args...)
	cmd.Dir = elsewhere
	var problems strings.Builder
	cmd.Stderr = &problems
	out, err := cmd.Output()
	if want := fmt.Sprintf("%q in %s", args, elsewhere); string(out) != want || problems.String() != "problems" || cmd.ProcessState.ExitCode() != 10 {
		t.Errorf("%s, %s, %v; want %s", out, problems.String(), err, want)
	}

	setup := filepath.Join(filepath.Dir(filepath.Dir(vps)), setupFile)
	if err := os.Remove(setup); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(vps, "start")
	cmd.Dir = elsewhere
	out, _ = cmd.CombinedOutput()
	if text := string(out); cmd.ProcessState.ExitCode() != 1 || !strings.Contains(text, setup+" is missing") || !strings.Contains(text, "npx") {
		t.Errorf("without the program: %d %s", cmd.ProcessState.ExitCode(), text)
	}
}
