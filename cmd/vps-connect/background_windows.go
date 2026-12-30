package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	runKey    = `Software\Microsoft\Windows\CurrentVersion\Run`
	valueName = "VPS Control"
	// Windows keeps here whether the owner turned a program off in the Task Manager.
	approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
	firewallKey = `SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters\FirewallPolicy\FirewallRules`
)

func checkBackground() error { return nil }

// startBackground runs the program now, without a window, and whenever this user signs in.
func startBackground(program, key, logFile string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetStringValue(valueName, startCommand(program, key)); err != nil {
		return err
	}
	return start(program, key, logFile)
}

func start(program, key, logFile string) error {
	out, err := os.Create(logFile)
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(program, "background", key)
	cmd.Stderr = out
	cmd.Dir = filepath.Dir(program) // nobody can delete the folder that a program runs in
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd.Start()
}

// startNext starts the new version. It has the installed name by now, so the command for the sign-in stays right.
func startNext(program, key, logFile string) error { return start(program, key, logFile) }

// runWithUs runs a program that also ends when this one is ended. Windows ends the programs of a job when nobody has the
// job open any more. Without a job, the try still ends by itself, only later.
func runWithUs(cmd *exec.Cmd) error {
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
	job, err := windows.CreateJobObject(nil, nil)
	if err == nil {
		defer windows.CloseHandle(job)
		_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if err == nil {
		_ = cmd.Process.WithHandle(func(process uintptr) { _ = windows.AssignProcessToJobObject(job, windows.Handle(process)) })
	}
	return cmd.Wait()
}

// startCommand is what Windows runs at sign-in. There, a console program gets a window. PowerShell's hidden start avoids
// that. Windows ignores a command with more than 260 characters, so the folder, which has the name of the user in it, is
// there only once: the program and its key are both in it.
func startCommand(program, key string) string {
	return `powershell.exe -NoProfile -WindowStyle Hidden -Command "cd -LiteralPath '` + quote(filepath.Dir(program)) +
		`'; Start-Process -WindowStyle Hidden .\` + filepath.Base(program) + ` 'background','` + filepath.Base(key) + `'"`
}

// quote is for a text between single quotes. PowerShell takes the curved ones for the same.
func quote(path string) string {
	for _, sign := range []string{"'", "\u2018", "\u2019", "\u201a", "\u201b"} {
		path = strings.ReplaceAll(path, sign, sign+sign)
	}
	return path
}

// stopBackground ends the installed copy, and nothing else that happens to have the same name.
func stopBackground() error {
	dir, err := programFiles()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(dir, pidFile))
	if err != nil {
		return nil // never ran
	}
	pid, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
	if err != nil {
		return nil
	}
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return nil // has ended
	}
	defer windows.CloseHandle(process)
	if event, _ := windows.WaitForSingleObject(process, 0); event == windows.WAIT_OBJECT_0 {
		return nil // has ended, but another program still looks at it. Windows does not tell its name any more
	}
	name := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(name))
	if err := windows.QueryFullProcessImageName(process, 0, &name[0], &size); err != nil {
		return err
	}
	// Only the folder: while a new version has its try, the program that runs has another name.
	if !isSameFile(filepath.Dir(windows.UTF16ToString(name[:size])), dir) { // one of the paths can have short names
		return nil // the number now belongs to another program
	}
	if err := windows.TerminateProcess(process, 0); err != nil {
		return err
	}
	_, err = windows.WaitForSingleObject(process, uint32((5 * time.Second).Milliseconds()))
	return err
}

func forgetBackground() error {
	return errors.Join(deleteValue(runKey, valueName), deleteValue(approvedKey, valueName))
}

// deleteValue is for the settings of this user. It is no error when the value is not there.
func deleteValue(path, name string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(name); !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func adviceAfterInstall() (heading, text string) { return "", "" }

// adviceAfterRemoval is about the rules that Windows makes when somebody answers its question about the firewall.
// Everybody can read them, but only an administrator can delete them.
func adviceAfterRemoval(installed string) (heading, text string) {
	programs := []string{installed}
	if self, err := os.Executable(); err == nil { // the window that ran without being installed
		programs = append(programs, self)
	}
	found := programsWithRules(firewallRules(), programs)
	if len(found) == 0 {
		return "", ""
	}
	text = "They do nothing without the program. To delete them too, run this in a terminal as administrator:"
	for _, program := range found {
		text += "\n  netsh advfirewall firewall delete rule name=all program=\"" + program + "\""
	}
	return "Windows still has firewall rules for VPS Connect", text
}

func firewallRules() (rules []string) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, firewallKey, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, _ := k.ReadValueNames(-1)
	for _, name := range names {
		if rule, _, err := k.GetStringValue(name); err == nil {
			rules = append(rules, rule)
		}
	}
	return rules
}

// programsWithRules returns those of the programs that a rule names, each once and as Windows writes it. A rule looks
// like v2.10|Action=Allow|App=C:\folder\program.exe|Name=program.exe|
func programsWithRules(rules, programs []string) (found []string) {
	for _, rule := range rules {
		for part := range strings.SplitSeq(rule, "|") {
			app, ok := strings.CutPrefix(part, "App=")
			isApp := func(program string) bool { return strings.EqualFold(program, app) }
			if ok && slices.ContainsFunc(programs, isApp) && !slices.ContainsFunc(found, isApp) {
				found = append(found, app)
			}
		}
	}
	return found
}

func openBrowser() {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", dashboard).Run()
}
