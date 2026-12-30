package hostupdate

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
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

// installItself is what an installer with administrator rights does.
func installItself(to string) {
	own, err := OpenSelf()
	if err == nil {
		err = ReplaceWith(own, to)
	}
	if err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(2)
	}
	os.Exit(0)
}

// A program of the same person has opened the installer before it starts. OpenSelf has to wait for that, and meanwhile he
// puts another program in its place.
func TestNobodyExchangesAnInstallerThatStarts(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, how := range []string{"no attack", "renamed", "renamed, with a second name"} {
		dir := t.TempDir()
		path, planted, installed := filepath.Join(dir, "setup.exe"), filepath.Join(dir, "planted.exe"), filepath.Join(dir, "installed.exe")
		if err := copyFile(self, path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(planted, []byte("bad"), 0o700); err != nil {
			t.Fatal(err)
		}
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		held, err := windows.CreateFile(name, windows.GENERIC_READ|windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		var said strings.Builder
		cmd := exec.Command(path, installed)
		cmd.Env, cmd.Stderr = append(os.Environ(), actAs+"=installs itself"), &said
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		if how != "no attack" {
			if err := errors.Join(os.Rename(path, path+".aside"), os.Rename(planted, path)); err != nil {
				t.Fatal(err)
			}
		}
		if how == "renamed, with a second name" {
			if err := errors.Join(os.Link(path+".aside", path+".second"), os.Remove(path+".aside"), os.Link(path, path+".aside")); err != nil {
				t.Logf("Windows does not let him: %v", err)
			}
		}
		windows.CloseHandle(held)
		err = cmd.Wait()
		if how == "no attack" {
			if err != nil || !isSame(self, installed) {
				t.Errorf("%s: %v %s", how, err, said.String())
			}
		} else if err == nil || !strings.Contains(said.String(), "taken the place") || exists(installed) {
			t.Errorf("%s: %v %s, installed: %v", how, err, said.String(), exists(installed))
		}
	}
}
