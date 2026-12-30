//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"vps-control/internal/agent"
	"vps-control/internal/hostupdate"
	"vps-control/internal/release"
)

func (g guest) runService(context.Context, bool) error { return errNotYet }

// workFolder is private, unlike the folder with the status of an update around it.
func (h host) workFolder() string { return filepath.Join(h.updates, "work") }

// neverAsked is the time of a new trigger. launchd can see a file as changed that was made shortly before it watches it.
var neverAsked = time.Unix(0, 0)

// runService is started by the system: with now when VPS Agent asks for an update, and without it with the computer.
func (h host) runService(ctx context.Context, now bool) error {
	if !exists(h.workFolder()) {
		return errNone
	}
	if info, err := os.Stat(h.trigger); now && err == nil && info.ModTime().Equal(neverAsked) {
		return nil
	}
	err := hostupdate.Host{
		Folder: h.updates, Work: h.workFolder(), Installed: release.Version,
		Keep: h.keep(), Install: runNew, Restart: h.system.restartAgent,
	}.Run(ctx, now)
	if !h.hasAgent(usualName) {
		return err
	}
	if e := offerKey(ctx, h); e != nil { // the VPS can know keys only since a moment
		h.screen.Warn(noHostKey + e.Error())
	}
	return err
}

// keep are the files that an update replaces.
func (h host) keep() []string {
	files := append(h.system.serviceFiles(), h.program("vps-agent"), h.program("vps-setup"))
	if isMac { // a version can bring another vfkit with it
		files = append(files, h.program(vfkitFile))
	}
	return files
}

// runNew lets the new version install itself. It returns only when nothing of that runs any more: the old files may be put
// back right after.
func runNew(ctx context.Context, program string) error {
	cmd := exec.CommandContext(ctx, program, "programs")
	cmd.Env = cleanEnvironment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	said, err := cmd.CombinedOutput()
	// What it started can live longer than itself, but has its group. That is the number of cmd until all of them are gone.
	if cmd.Process != nil {
		for end := time.Now().Add(5 * time.Second); syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) == nil && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if err != nil {
		return fmt.Errorf("%w %s", err, lastLines(string(said), 5))
	}
	return nil
}

// installPrograms is what the version before this one starts, see runNew. It asks nobody, and leaves VPS Connect out: that
// belongs to a person, and updates itself.
func (h host) installPrograms(ctx context.Context) error {
	if err := h.isComplete(); err != nil {
		return err
	}
	if len(h.withAgent()) == 0 {
		return errNone // without the agent nobody asks for this
	}
	if err := h.replacePrograms(ctx, func(string) {}, h.isOn == nil || h.isOn(ctx)); err != nil {
		return err
	}
	h.lastSteps(ctx, h.screen.Warn)
	return nil
}

// isComplete is an error when there is no installation that got to its end. Another VPS that is only half there does not
// count: the programs are complete without it.
func (h host) isComplete() error {
	names, err := h.names()
	switch {
	case err != nil:
		return err
	case h.unfinished() == usualName:
		return errors.New("The installation did not get to its end. The command add goes on with it")
	case !h.isWhole() && !slices.ContainsFunc(names, func(name string) bool { return exists(h.settingsOf(name)) }):
		return errors.New("There is no VPS on this computer, so there is nothing to update. The command add makes one")
	}
	return nil
}

// replacePrograms restarts only the agent. The VPS runs on, with the program that it was started with until its next restart.
func (h host) replacePrograms(ctx context.Context, detail func(string), mustConnect bool) error {
	if err := h.system.prepare(ctx); err != nil {
		return err
	}
	if err := h.placeProgram("vps-agent"); err != nil {
		return err
	}
	if err := h.recordKeyOfAgent(); err != nil {
		return err
	}
	detail("Restarting VPS Agent")
	if err := h.system.restartAgent(ctx); err != nil {
		return err
	}
	if mustConnect {
		if err := h.waitForAgent(ctx, agent.ConnectedLog); err != nil {
			return err
		}
	}
	return h.placeProgram("vps-setup") // last: until everything works, the one from before is the better one to start
}
