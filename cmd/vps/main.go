// Command vps is what somebody types on Windows. It is in the PATH, and only starts the installed vps-setup.exe with the same
// words. That one can be exchanged while this one waits, and it is not in the PATH itself, because its folder has other files too.
// On Linux a link does all this.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
)

const setupFile = "vps-setup.exe"

func main() {
	self, err := os.Executable()
	code := 1
	if err == nil {
		code, err = run(filepath.Join(filepath.Dir(filepath.Dir(self)), setupFile), os.Args[1:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

// run gets the whole path of the program, so the current folder never decides what starts.
func run(program string, args []string) (code int, err error) {
	// Windows tells everybody in this window about Ctrl+C, and that it closes. vps-setup.exe has to put things back then, and the
	// terminal would not wait for it if this program ended before. Nobody reads the channel. To really ignore Ctrl+C would not do:
	// Windows passes that on to the child.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt, syscall.SIGTERM)
	cmd := exec.Command(program, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Nor does it decide which programs of Windows that one finds.
	cmd.Env = append(os.Environ(), "NoDefaultCurrentDirectoryInExePath=1")
	var exit *exec.ExitError
	switch err := cmd.Run(); {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit):
		return exit.ExitCode(), nil // it has said why
	case errors.Is(err, fs.ErrNotExist):
		return 1, fmt.Errorf("VPS Control is not complete on this computer: %s is missing. To install it again, run: npx.cmd @nhatprx/vps-controller", program)
	default:
		return 1, fmt.Errorf("Could not start %s: %w", program, err)
	}
}
