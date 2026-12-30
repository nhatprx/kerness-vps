package hostupdate

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// An installer with all rights runs in a folder where somebody else can write.
func TestNobodyExchangesAnOpenInstaller(t *testing.T) {
	dir := t.TempDir()
	path, planted, installed := filepath.Join(dir, "sub", "setup.exe"), filepath.Join(dir, "planted.exe"), filepath.Join(dir, "installed.exe")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(self, path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planted, []byte("bad"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path) // it is as open as a program that runs
	cmd.Env = append(os.Environ(), actAs+"=agent")
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()

	exchange := map[string]func() error{
		"rename":            func() error { return os.Rename(path, path+".away") },
		"rename the folder": func() error { return os.Rename(filepath.Dir(path), filepath.Join(dir, "away")) },
		"replace":           func() error { return os.Rename(planted, path) },
		"delete":            func() error { return os.Remove(path) },
		"write": func() error {
			file, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err == nil {
				file.Close()
			}
			return err
		},
	}
	program, err := openAlone(path)
	if err != nil {
		t.Fatal(err)
	}
	for how, do := range exchange {
		if do() == nil {
			t.Errorf("%s: somebody else can", how)
		}
	}
	again := exec.Command(path) // as the prompt for administrator rights does it
	again.Env = append(os.Environ(), actAs+"=agent")
	if err := again.Run(); err != nil {
		t.Errorf("nobody can start it meanwhile: %v", err)
	}
	for range 2 { // more than one place gets a copy
		if err := ReplaceWith(program, installed); err != nil || !isSame(self, installed) {
			t.Errorf("not the program that is open: %v", err)
		}
	}
	program.Close()
	if err := exchange["rename"](); err != nil {
		t.Errorf("the test does not work: %v", err)
	}
	if own, err := OpenSelf(); err != nil || own.Name() != self {
		t.Errorf("%v", err)
	} else {
		own.Close()
	}
}
