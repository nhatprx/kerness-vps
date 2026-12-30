//go:build !windows

package elevate

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"strconv"
)

// IsNeeded is false once the program has the rights.
func IsNeeded() bool { return os.Geteuid() != 0 }

// NewFolder is for a program that runs from there and then is deleted. Nobody else can write to it.
func NewFolder(name string) (string, error) { return os.MkdirTemp("", name) }

// AndWait runs this program once more with sudo, in the same terminal, and returns its exit code. Without args it gets the
// ones of this program.
func AndWait(args ...string) (code int, err error) {
	if len(args) == 0 {
		args = os.Args[1:]
	}
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	sudo, err := exec.LookPath("sudo")
	if err != nil {
		return 0, errors.New("This needs the rights of root, and there is no sudo here. Run it as root")
	}
	cmd := exec.Command(sudo, append([]string{"--", self}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	var exit *exec.ExitError
	if err := cmd.Run(); errors.As(err, &exit) && exit.Exited() {
		return exit.ExitCode(), nil
	} else if err != nil {
		return 0, err
	}
	return 0, nil
}

// Person is who started sudo, or nil when root did it. Only the number counts: sudo sets it, while a name could belong to
// somebody else by now.
func Person() (*user.User, error) {
	id := os.Getenv("SUDO_UID")
	if n, err := strconv.ParseUint(id, 10, 32); IsNeeded() || err != nil || n == 0 {
		return nil, nil
	}
	return user.LookupId(id)
}
