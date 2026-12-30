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

	"vps-control/internal/elevate"
	"vps-control/internal/release"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

const (
	product = "VPS Control"
	npx     = "npx @nhatprx/vps-controller" // works on every computer with Node.js, also before anything is installed
	// commandName is what somebody types once this program is installed. See machine.typed.
	commandName = "vps"
)

// What the last steps of an installation or an update say.
const (
	noCommand      = "The command vps does not work in every terminal of this computer yet. "
	noAutostart    = "The VPS may still start by itself with the computer. To turn that off, use the command autostart off: "
	autostartIsOff = "The VPS does not start by itself with the computer any more. To change that, type: vps autostart on"
)

// The exit codes. The launcher of the npm package deletes its cache after exitGone.
const (
	exitDone           = 0
	exitFailed         = 1
	exitWrongUse       = 2
	exitSomethingThere = 3 // only for uninstall --check
	exitGone           = 10
	exitUnchanged      = 11 // somebody went back, and nothing was changed
	exitInterrupted    = 130
)

//go:embed payload
var payload embed.FS

func main() {
	screen := terminal.Open(product)
	screen.LeaveInterrupts() // what a removal has changed is put back below
	a := &app{
		screen: screen, machine: newMachine(screen), dashboard: "http://" + tunnel.LocalHost,
		lacksRights: elevate.IsNeeded, withRights: withRights, runConnect: runConnect, askPassword: askPassword, newest: newest,
	}
	ctx := context.Background()
	if isForSystem(os.Args[1:]) {
		ctx = untilInterrupted(ctx)
	} else {
		go func() {
			interrupts := make(chan os.Signal, 1)
			signal.Notify(interrupts, endings()...)
			for why := range interrupts {
				if why != os.Interrupt || !isChildRunning.Load() { // it got Ctrl+C as well, and ends by itself
					screen.Freeze()
					a.undo.stop() // before Close, because it can write to the window
					screen.Close()
					os.Exit(exitInterrupted)
				}
			}
		}()
	}
	code, err := a.run(ctx, os.Args[1:])
	if err != nil {
		screen.Fail("Stopped", err)
	}
	if !a.wasElsewhere || err != nil {
		screen.Pause("Press Enter to close.")
	}
	screen.Close()
	os.Exit(code)
}

// endings are the signals that end the program. When somebody closes the window, Windows sends what Go calls SIGTERM, and the
// others send SIGHUP. nohup turns that one off, and then it has to stay off.
func endings() []os.Signal {
	list := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		list = append(list, syscall.SIGHUP)
	}
	return list
}

// isForSystem is true for what Windows or systemd starts, or the updater. Nobody sees that.
func isForSystem(args []string) bool {
	return len(args) > 0 && (args[0] == "service" || args[0] == "programs" || args[0] == "thermometer")
}

// untilInterrupted lets an update that the system stops put the old programs back. With os.Exit, half of the new ones would
// stay until the next start of the computer.
func untilInterrupted(ctx context.Context) context.Context {
	ctx, _ = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	return ctx
}

// failed is the exit code for an error.
func failed(err error) (int, error) {
	switch {
	case err == nil:
		return exitDone, nil
	case errors.Is(err, terminal.ErrStopped):
		return exitInterrupted, nil
	case errors.Is(err, terminal.ErrBack):
		return exitUnchanged, nil
	}
	return exitFailed, err
}

// temporary is how the name of a folder begins that is there only for a moment. A removal looks for it.
const temporary = "vps-control-"

var isChildRunning atomic.Bool

// withRights runs this program with administrator rights. With sudo it is in this window, and gets Ctrl+C too.
func withRights(args ...string) (int, error) {
	if runtime.GOOS != "windows" {
		isChildRunning.Store(true)
		defer isChildRunning.Store(false)
	}
	return elevate.AndWait(args...)
}

// newest is the newest version at GitHub, or an error.
func newest(ctx context.Context) (string, error) {
	r, err := release.Latest(ctx)
	return r.Version, err
}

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

func ownFile(name string) ([]byte, error) {
	raw, err := payload.ReadFile("payload/" + name)
	if err != nil {
		return nil, errors.New("This is a build for development, without " + name + " in it")
	}
	return raw, nil
}

func unpack(name, dir string) (string, error) {
	raw, err := ownFile(name)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, raw, 0o700)
}
