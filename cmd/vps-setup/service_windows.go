package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"vps-control/internal/elevate"
	"vps-control/internal/hostupdate"
	"vps-control/internal/release"
)

// updaterService replaces the programs on this PC. The agent asks for it, because the VPS does, but the agent may not touch
// its own files: a hole in it must not become administrator rights that last. So this is a second service with all rights,
// and all that the agent can do with it is to start it. What it installs, it finds and checks by itself, see
// internal/hostupdate.
const (
	updaterService = "vps-updater"
	// lookNow is what the agent starts it with. Windows starts it without that, and then it only repairs.
	lookNow = "now"

	updateFolder = "update"
	updateLog    = "update.log"
)

// updateDir is next to the installed program, where only administrators can change something. Everybody may read it, so
// Explorer gives nobody more rights when he looks at the log. In the folder of setup it did, and then no update came any more.
func (in installer) updateDir() string { return filepath.Join(in.programDir(), updateFolder) }

var errAgentIsOff = errors.New("VPS Agent does not run")

// updateHost is this PC for an update of the programs on it.
func (in installer) updateHost() hostupdate.Host {
	return hostupdate.Host{
		Folder: in.programDir(), Work: in.updateDir(), Installed: release.Version,
		// Not the keys of the agent, which have rights of their own. An update does not change them.
		Keep: []string{filepath.Join(in.agentDir(), "vps-agent.exe"), filepath.Join(in.agentDir(), "hyperv.ps1"), filepath.Join(in.agentDir(), "agent.json"),
			filepath.Join(in.programDir(), setupFile), in.commandPath()},
		Install: func(ctx context.Context, program string) error {
			err := runWhole(ctx, program, "programs")
			_ = in.removeUnpacked() // what it was too late for itself
			if err != nil {
				return err
			}
			if state, err := in.pc.service(agentService); err != nil || state != "running" {
				return errors.Join(errAgentIsOff, err)
			}
			return nil
		},
		// This also comes after an update that was cut off.
		Restart: func(ctx context.Context) error {
			_, _ = in.removeUnpacked(), in.matchPath() // the command vps may be gone again, or back
			_ = in.renewReader(ctx)                    // the VPS does not need it
			return in.pc.restartAgent(ctx)
		},
	}
}

// runUpdate is one start of the updater.
func (in installer) runUpdate(ctx context.Context, now bool) error {
	if err := in.prepareUpdates(); err != nil {
		return err
	}
	h := in.updateHost()
	before, _ := hostupdate.ReadStatus(h.Folder)
	err := h.Run(ctx, now)
	after, _ := hostupdate.ReadStatus(h.Folder)
	// This program is the installed one, unless it has just been replaced.
	version := h.Installed
	switch isNew := after != nil && (before == nil || *after != *before); {
	case isNew && after.Stage == hostupdate.Done:
		version = after.Version
	case isNew && after.Stage == hostupdate.Undone:
		version = after.From
	case err != nil:
		return err
	}
	return errors.Join(err, in.showVersion(version))
}

// showVersion is about the list of installed apps.
func (in installer) showVersion(version string) error {
	key, err := in.pc.machine.open(appsKey, registry.SET_VALUE)
	if version == "" || errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue("DisplayVersion", version)
}

func (in installer) prepareUpdates() error { return os.MkdirAll(in.updateDir(), 0o755) }

// addUpdater comes after the agent, which it is for.
func (in installer) addUpdater() error {
	if err := in.prepareUpdates(); err != nil {
		return err
	}
	return in.pc.registerUpdater(filepath.Join(in.programDir(), setupFile))
}

// takeOver is for an installation by hand. No update starts until done is called, and none that was cut off is undone later.
func (in installer) takeOver() (done func(), err error) {
	if !exists(in.updateDir()) { // there was never an updater
		return func() {}, nil
	}
	if err := in.prepareUpdates(); err != nil {
		return nil, err
	}
	if done, err = hostupdate.TakeOver(in.updateDir()); err != nil {
		return nil, err
	}
	// How the last update went says nothing about these programs any more.
	_ = removeFile(filepath.Join(in.programDir(), hostupdate.StatusFile))
	return done, nil
}

// --- The service itself

// runService is for Windows, which starts this program for it.
func (in installer) runService(_ context.Context, now bool) error {
	isService, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isService {
		return errors.New("Only Windows starts this, as a service. To bring the programs on this PC up to date, use the command update")
	}
	return svc.Run(updaterService, updates{func(ctx context.Context, asked bool) error { return in.runLogged(ctx, now || asked) }})
}

func (in installer) runLogged(ctx context.Context, now bool) error {
	err := in.prepareUpdates()
	var file *os.File
	if err == nil {
		file, err = openLog(filepath.Join(in.updateDir(), updateLog))
	}
	if err != nil { // the dashboard is the only place left that can say why
		return errors.Join(err, hostupdate.Refuse(in.programDir(), release.Version, err))
	}
	defer file.Close()
	log.SetOutput(file)
	if err = in.runUpdate(ctx, now); err != nil {
		log.Print(err)
	}
	if !in.hasAgent(usualName) {
		return err
	}
	if e := offerKey(ctx, in); e != nil { // the VPS can know keys only since a moment
		log.Print(noHostKey, e)
	}
	return err
}

// openLog begins again when the file is long, because the VPS decides how often something is written.
func openLog(path string) (*os.File, error) {
	const longest = 1 << 20
	if info, err := os.Stat(path); err == nil && info.Size() > longest {
		_ = os.Remove(path)
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

type updates struct {
	run func(ctx context.Context, now bool) error
}

// Execute is called by Windows. args begins with the name of the service. It ends by itself after the work.
func (u updates) Execute(args []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (isOwnCode bool, code uint32) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- u.run(ctx, len(args) > 1 && slices.Contains(args[1:], lookNow)) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			if err != nil {
				return true, 1
			}
			return false, 0
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				stop() // and then the old programs come back, or the next start of Windows does it
				status <- svc.Status{State: svc.StopPending, WaitHint: uint32(updaterStopsWithin.Milliseconds())}
			}
		}
	}
}

// --- Services in Windows

const (
	agentStopsWithin   = time.Minute     // it can be restarting the VPS
	updaterStopsWithin = 3 * time.Minute // it puts the old programs back, and starts them
	endsWithin         = 10 * time.Second
)

// registerUpdater also brings one up to date that is there already.
func registerUpdater(program string) error {
	const command = "service"
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	config := mgr.Config{
		ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: mgr.StartAutomatic, DelayedAutoStart: true, ErrorControl: mgr.ErrorNormal,
		ServiceStartName: "LocalSystem", DisplayName: "VPS Control Updater",
		Description:    "Updates the programs of VPS Control on this PC when its dashboard asks for it, and puts the old ones back when that fails.",
		BinaryPathName: windows.ComposeCommandLine([]string{program, command}),
	}
	service, err := manager.OpenService(updaterService)
	if err == nil {
		err = service.UpdateConfig(config)
	} else if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		service, err = manager.CreateService(updaterService, program, config, command)
	}
	if service != nil {
		defer service.Close()
	}
	if err == nil {
		err = protect(service.Handle)
	}
	if err != nil {
		return fmt.Errorf("Could not register the service %s: %w", updaterService, err)
	}
	return nil
}

// updaterRights: Windows and administrators may do everything, and the agent may start it and see how it is. With the right
// to change it, the agent could let it start another program.
func updaterRights() string {
	return fmt.Sprintf("D:P(A;;0x%x;;;SY)(A;;0x%x;;;BA)(A;;0x%x;;;%s)", windows.SERVICE_ALL_ACCESS, windows.SERVICE_ALL_ACCESS,
		windows.SERVICE_START|windows.SERVICE_QUERY_STATUS, elevate.ServiceSID(agentService))
}

func protect(service windows.Handle) error {
	rights, err := windows.SecurityDescriptorFromString(updaterRights())
	if err != nil {
		return err
	}
	list, _, err := rights.DACL()
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(service, windows.SE_SERVICE, windows.DACL_SECURITY_INFORMATION, nil, nil, list, nil)
}

// withService does nothing when there is no such service.
func withService(name string, do func(*mgr.Service) error) (isThere bool, err error) {
	manager, err := mgr.Connect()
	if err != nil {
		return false, err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer service.Close()
	return true, do(service)
}

// removeUpdater also ends an update that is at work.
func removeUpdater() error { return removeOwnService(updaterService, updaterStopsWithin) }

func removeOwnService(name string, stopsWithin time.Duration) error {
	isThere, err := withService(name, func(service *mgr.Service) error {
		if err := stopService(context.Background(), service, stopsWithin); err != nil {
			return err
		}
		if err := service.Delete(); !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
			return err
		}
		return nil
	})
	if err != nil || !isThere {
		return err
	}
	// It is gone when nobody has it open any more. The agent looks at it every few seconds.
	for deadline := time.Now().Add(endsWithin); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if state, err := serviceState(name); state == "" && err == nil {
			return nil
		}
	}
	return errors.New("Another program has the service " + name + " open, perhaps the window Services. Close it, or restart Windows")
}

// restartAgent is for after the old files were put back. The one that runs can be the new one, in any condition.
func restartAgent(ctx context.Context) error {
	isThere, err := withService(agentService, func(service *mgr.Service) error {
		if err := stopService(ctx, service, agentStopsWithin); err != nil {
			return err
		}
		if err := service.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) { // Windows does it too, after a crash
			return err
		}
		for {
			switch status, err := service.Query(); {
			case err != nil:
				return err
			case status.State == svc.Running:
				return nil
			case status.State == svc.Stopped:
				return fmt.Errorf("The service %s ended at once, with %d", agentService, cmp.Or(status.ServiceSpecificExitCode, status.Win32ExitCode))
			}
			if err := sleep(ctx, 100*time.Millisecond); err != nil {
				return err
			}
		}
	})
	if err == nil && !isThere {
		err = errors.New("There is no service " + agentService)
	}
	return err
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// stopService ends the program of a service that does not stop.
func stopService(ctx context.Context, service *mgr.Service, within time.Duration) error {
	return stopOrEnd(ctx, service.Control, func() error { return endService(service) }, within)
}

func stopOrEnd(ctx context.Context, control func(svc.Cmd) (svc.Status, error), end func() error, within time.Duration) error {
	for deadline := time.Now().Add(within); time.Now().Before(deadline); {
		// Again and again, because a service that is still starting does not listen.
		status, err := control(svc.Stop)
		if errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) || err == nil && status.State == svc.Stopped {
			return nil
		}
		if errors.Is(err, windows.ERROR_SERVICE_REQUEST_TIMEOUT) { // Windows has waited for half a minute: the program is frozen
			break
		}
		if err != nil && !errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL) && !errors.Is(err, windows.ERROR_INVALID_SERVICE_CONTROL) {
			return err
		}
		if err := sleep(ctx, 200*time.Millisecond); err != nil {
			return err
		}
	}
	return end()
}

func endService(service *mgr.Service) error {
	status, err := service.Query()
	if err != nil || status.ProcessId == 0 {
		return err
	}
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, status.ProcessId)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil // has ended
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	// The number belongs to this process for as long as there is a handle, so now it is certain whose it is.
	if again, err := service.Query(); err != nil || again.ProcessId != status.ProcessId {
		return err
	}
	if err := windows.TerminateProcess(process, 1); err != nil && !errors.Is(err, windows.ERROR_ACCESS_DENIED) { // it says so when the program ends just now
		return err
	}
	event, err := windows.WaitForSingleObject(process, uint32(endsWithin.Milliseconds()))
	if err == nil && event != windows.WAIT_OBJECT_0 {
		err = errors.New("The program of the service " + service.Name + " does not end")
	}
	// Windows notices it a moment later. Until then it would say that the service runs.
	for deadline := time.Now().Add(endsWithin); err == nil && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if now, e := service.Query(); e != nil || now.ProcessId != status.ProcessId {
			return e
		}
	}
	return err
}

// --- Programs

// longestReason is for a text that goes to the dashboard, which takes no long messages from the agent.
const longestReason = 1000

// runWhole runs a program without a window, and returns when it and everything that it has started has ended. When ctx ends,
// or this program does, all of them are ended. A service that they start is not one of them.
func runWhole(ctx context.Context, program string, args ...string) error {
	job, err := newJob()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	var problems bytes.Buffer
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stderr = &problems
	cmd.Cancel = func() error { return windows.TerminateJobObject(job, 1) }
	cmd.WaitDelay = endsWithin // what it leaves running can hold its output
	// It does not run before it is in the job, or it could start something outside of it.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED}
	if err := cmd.Start(); err != nil {
		return err
	}
	var inJob error
	err = cmd.Process.WithHandle(func(process uintptr) { inJob = windows.AssignProcessToJobObject(job, windows.Handle(process)) })
	if err = errors.Join(err, inJob); err == nil {
		err = resume(uint32(cmd.Process.Pid))
	}
	if err != nil {
		return errors.Join(err, cmd.Process.Kill(), cmd.Wait())
	}
	err = cmd.Wait()
	if errors.Is(err, exec.ErrWaitDelay) { // only without another error
		err = nil
	}
	if e := endJob(job); e != nil {
		return errors.Join(err, e)
	}
	reason := strings.TrimSpace(problems.String())
	if letters := []rune(reason); len(letters) > longestReason { // the error is at the end, after the warnings
		reason = "..." + string(letters[len(letters)-longestReason:])
	}
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case reason != "":
		return errors.New(reason)
	}
	return err
}

// newJob is a group of programs that Windows ends together with this one.
func newJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// endJob waits until nothing in the job runs any more.
func endJob(job windows.Handle) error {
	var usage struct { // JOBOBJECT_BASIC_ACCOUNTING_INFORMATION
		times                                 [4]int64
		faults, processes, active, terminated uint32
	}
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		_ = windows.TerminateJobObject(job, 1)
		if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&usage)), uint32(unsafe.Sizeof(usage)), nil); err != nil {
			return err
		}
		if usage.active == 0 {
			return nil
		}
	}
	return errors.New("A program of the installation does not end")
}

// resume lets a program run that was started with CREATE_SUSPENDED. Until then it has only one thread.
func resume(process uint32) error {
	list, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(list)
	entry := windows.ThreadEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Thread32First(list, &entry); err == nil; err = windows.Thread32Next(list, &entry) {
		if entry.OwnerProcessID != process {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(thread)
		_, err = windows.ResumeThread(thread)
		return err
	}
	return err
}
