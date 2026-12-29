//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"vps-control/internal/setup"
	"vps-control/internal/terminal"
)

var tryAgainAfter = time.Second // tests do not wait that long

const (
	appsKey       = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\VPS Control`
	notRegistered = "VPS Control is not in the list of apps of Windows. To remove it, open this setup again: "
)

// programFolder has the copy of this program that Windows starts to remove everything. Everybody can read it there, and
// only administrators can change it.
func programFolder() (string, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return filepath.Join(files, "VPS Control"), err
}

// registerInWindows puts VPS Control into the list of installed apps.
func registerInWindows() error {
	folder, err := programFolder()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	program := filepath.Join(folder, "vps-setup.exe")
	if !strings.EqualFold(self, program) {
		raw, err := os.ReadFile(self)
		if err != nil {
			return err
		}
		if err := errors.Join(os.MkdirAll(folder, 0o755), os.WriteFile(program, raw, 0o755)); err != nil {
			return err
		}
	}
	key, _, err := registry.CreateKey(registry.LOCAL_MACHINE, appsKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return errors.Join(
		key.SetStringValue("DisplayName", product),
		key.SetStringValue("DisplayVersion", version),
		key.SetStringValue("DisplayIcon", program),
		key.SetStringValue("InstallLocation", folder),
		key.SetStringValue("UninstallString", `"`+program+`" -remove`),
		key.SetDWordValue("NoModify", 1),
		key.SetDWordValue("NoRepair", 1))
}

// remove takes away what setup has made. It also works when a part is gone already.
func (in installer) remove(ctx context.Context, p plan) error {
	warning := "The VPS and ALL data in it will be gone for good: projects, files, backups on this PC and settings. The programs on Windows go too. Copies outside the VPS stay."
	if p.isTrial() {
		warning = "The VPS " + p.Name + " and ALL data in it will be gone for good."
	}
	in.screen.Say("Remove the VPS from this PC", warning+" Type delete to agree.")
	if typed, _ := in.screen.Ask("Type delete"); typed != "delete" {
		return errors.New("Nothing was deleted")
	}
	const vm, programs, rest = "Delete the VPS and its disk", "Remove the programs on Windows", "Clean up"
	names := []string{vm, programs, rest}
	if p.isTrial() {
		names = names[:1]
	}
	steps := in.screen.Steps(names...)
	defer steps.End()
	var f facts
	err := steps.Run(vm, func(step *terminal.Step) error {
		if err := in.do(ctx, request{Action: "facts"}, &f); err != nil {
			return err
		}
		if f.HyperV {
			exists, err := in.exists(ctx, p.Name)
			if err != nil {
				return err
			}
			if exists { // this fails for a virtual machine that setup did not make, and then nothing else happens either
				if err := in.do(ctx, request{Action: "remove", Name: p.Name, Folder: in.folder(p)}, nil); err != nil {
					return err
				}
			}
		}
		return in.removeFolder(p)
	})
	if err != nil {
		return err
	}
	if p.isTrial() {
		steps.End()
		in.screen.Success("The VPS " + p.Name + " is gone")
		return nil
	}
	isConnectHere := hasConnect() && !f.OtherUser
	// One failing is no reason to leave out the others.
	err = errors.Join(
		steps.Run(programs, func(*terminal.Step) error { return errors.Join(removeAgent(), removeConnect()) }),
		steps.Run(rest, func(step *terminal.Step) error {
			err := in.forget(ctx)
			if f.HyperV {
				step.Detail("Giving the network cable back to Windows. This PC may be offline for a few seconds")
				err = errors.Join(err, in.do(ctx, request{Action: "network"}, nil))
			}
			return errors.Join(err, in.removeOwnFiles())
		}))
	steps.End()
	if err != nil {
		return fmt.Errorf("The VPS is gone, but not everything else:\n%w", err)
	}
	title := "VPS Control is gone from this PC"
	rows := []terminal.Row{{Name: "Still there", Text: "Hyper-V is a part of Windows and stays on. Windows also does not go to sleep by itself. You can change both in the settings of Windows."}}
	if _, err := os.Lstat(in.dir); err == nil {
		rows = append(rows, terminal.Row{Name: "Not empty", Text: "The folder " + in.dir + " still has something in it, such as a VPS for trying out."})
	}
	if !isConnectHere {
		title = "The VPS is gone from this PC"
	}
	in.screen.Success(title, append(rows,
		terminal.Row{Name: "Elsewhere", Text: "Remove the forwarded UDP port in your router, and VPS Connect on your other computers."})...)
	if !isConnectHere {
		in.screen.Say("VPS Connect may still be on this PC", "It belongs to the person who uses the dashboard here, and setup can only remove it for the person who runs setup. "+
			"If that is somebody else, they still have the program and its key file. In their Windows account, run this in PowerShell:\n"+`  & "$env:APPDATA\VPS Control\vps-connect.exe" uninstall`+
			"\nVersion 1611 and older cannot delete their own file. If that folder is still there afterwards, delete it.")
	}
	return nil
}

// removeFolder forgets the drive last. Without it, another try after a failure would not find the folder.
func (in installer) removeFolder(p plan) error {
	home := in.home(p)
	if err := errors.Join(patiently(in.folder(p)), os.RemoveAll(in.key(p, ""))); err != nil {
		return err
	}
	_ = os.Remove(home) // when it is empty now
	return in.forgetDrive(p)
}

// patiently deletes a folder. Hyper-V lets go of a disk a moment after its machine is gone.
func patiently(folder string) error {
	for try := 1; ; try++ {
		err := os.RemoveAll(folder)
		if err == nil || try == 10 {
			return err
		}
		time.Sleep(tryAgainAfter)
	}
}

func removeAgent() error {
	dir, err := agentDir()
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return runUnpacked("vps-agent.exe", "-no-wait", "-uninstall")
}

// removeConnect only reaches the person who runs setup. That may be another one than who installed it.
func removeConnect() error { return runUnpacked("vps-connect.exe", "uninstall") }

func hasConnect() bool {
	folder, err := connectDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(folder)
	return err == nil
}

// runUnpacked runs one of our programs from a new folder, because a program cannot delete its own file.
func runUnpacked(name string, args ...string) error {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0) // only administrators can write there
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(files, "vps-control-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	program, err := unpack(name, dir)
	if err != nil {
		return err
	}
	if out, err := exec.Command(program, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("Could not remove %s: %w %s", strings.TrimSuffix(name, ".exe"), err, bytes.TrimSpace(out))
	}
	return nil
}

// removeOwnFiles leaves a folder alone that still has something else in it, such as a VPS for trying out.
func (in installer) removeOwnFiles() error {
	if err := registry.DeleteKey(registry.LOCAL_MACHINE, appsKey); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	folder, err := programFolder()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return in.removeFilesIn(folder, self)
}

func (in installer) removeFilesIn(folder, self string) (err error) {
	files := []string{filepath.Join(folder, "vps-setup.exe")}
	for _, name := range []string{"ubuntu.img", "plan.json", "hyperv.ps1", "setup.ps1", "vps-setup.exe"} {
		files = append(files, filepath.Join(in.dir, name))
	}
	err = setup.ClearTemporary(in.dir)
	for _, file := range files {
		if strings.EqualFold(file, self) {
			err = errors.Join(err, removeRunning(file, filepath.Dir(folder)))
		} else if e := os.Remove(file); !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	_, _ = os.Remove(folder), os.Remove(in.dir) // when they are empty now
	return err
}

// removeRunning moves this program out of the way, to outside, and Windows deletes it when it starts the next time. Under
// its old name it would also delete the one of a new installation.
func removeRunning(program, outside string) error {
	path := filepath.Join(outside, "vps-setup-"+strings.ToLower(rand.Text())+".old")
	if err := os.Rename(program, path); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
}
