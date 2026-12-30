// Command vps-setup makes a VPS on this computer, looks after it, and removes everything again. Without a command it asks
// for one.
package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"

	"golang.org/x/term"

	"vps-control/internal/elevate"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

const (
	product = "VPS Control"
	npx     = "npx @nhatprx/vps-controller"
)

// The exit codes. The launcher of the npm package deletes its cache after exitGone.
const (
	exitDone           = 0
	exitFailed         = 1
	exitWrongUse       = 2
	exitSomethingThere = 3 // only for uninstall --check
	exitGone           = 10
	exitInterrupted    = 130
)

//go:embed payload
var payload embed.FS

func main() {
	screen := terminal.Open(product)
	screen.LeaveInterrupts() // what a removal has changed is put back below
	a := &app{
		screen: screen, machine: newMachine(screen), dashboard: "http://" + tunnel.LocalHost,
		lacksRights: elevate.IsNeeded, withRights: elevate.AndWait, runConnect: runConnect, askPassword: askPassword,
	}
	keyboard := int(os.Stdin.Fd())
	before, noKeyboard := term.GetState(keyboard)
	go func() {
		interrupts := make(chan os.Signal, 1)
		signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM) // Go calls it SIGTERM when somebody closes the window
		for why := range interrupts {
			if why != os.Interrupt || !isChildRunning.Load() { // it got Ctrl+C as well, and ends by itself
				screen.Freeze()
				a.undo.stop() // before Close, because it can write to the window
				screen.Close()
				if noKeyboard == nil { // it shows nothing while somebody types a password
					_ = term.Restore(keyboard, before)
				}
				os.Exit(exitInterrupted)
			}
		}
	}()
	code, err := a.run(context.Background(), os.Args[1:])
	if err != nil {
		screen.Fail("Stopped", err)
	}
	if !a.wasElsewhere || err != nil {
		screen.Pause("Press Enter to close.")
	}
	screen.Close()
	os.Exit(code)
}

// failed is the exit code for an error.
func failed(err error) (int, error) {
	switch {
	case err == nil:
		return exitDone, nil
	case errors.Is(err, terminal.ErrStopped):
		return exitInterrupted, nil
	}
	return exitFailed, err
}

// temporary is how the name of a folder begins that is there only for a moment. A removal looks for it.
const temporary = "vps-control-"

var isChildRunning atomic.Bool

// runConnect runs vps-connect in this window, with the rights of this program.
func runConnect(args ...string) (int, error) {
	dir, err := elevate.NewFolder(temporary)
	if err != nil {
		return exitFailed, err
	}
	defer os.RemoveAll(dir)
	program, err := unpack(programName("vps-connect"), dir)
	if err != nil {
		return exitFailed, err
	}
	cmd := exec.Command(program, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	isChildRunning.Store(true)
	defer isChildRunning.Store(false)
	var exit *exec.ExitError
	if err := cmd.Run(); errors.As(err, &exit) && exit.Exited() {
		return exit.ExitCode(), nil // it has said why
	} else if err != nil {
		return exitFailed, err
	}
	return exitDone, nil
}

func programName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func isUnpackable(name string) bool {
	_, err := fs.Stat(payload, "payload/"+name)
	return err == nil
}

func unpack(name, dir string) (string, error) {
	raw, err := payload.ReadFile("payload/" + name)
	if err != nil {
		return "", errors.New("This is a build for development, without " + name + " in it")
	}
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, raw, 0o700)
}
