package system

import (
	"cmp"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// Terminal is a program running in a terminal of its own.
type Terminal struct {
	pty   *os.File
	cmd   *exec.Cmd
	close sync.Once
}

// OpenTerminal runs command, or without one a login shell of the dashboard's own user.
func (*Machine) OpenTerminal(cols, rows uint16, command ...string) (*Terminal, error) {
	if len(command) == 0 {
		command = []string{cmp.Or(os.Getenv("SHELL"), "/bin/bash"), "-l"}
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir, _ = os.UserHomeDir()
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	return &Terminal{pty: f, cmd: cmd}, nil
}

func (t *Terminal) Read(p []byte) (int, error)  { return t.pty.Read(p) }
func (t *Terminal) Write(p []byte) (int, error) { return t.pty.Write(p) }

func (t *Terminal) Resize(cols, rows uint16) error {
	return pty.Setsize(t.pty, &pty.Winsize{Cols: cols, Rows: rows})
}

// closeWithin is for a program that does not end by itself when its terminal closes.
const closeWithin = 5 * time.Second

// Close hangs up the way a closed terminal window does, and waits until the program is gone.
func (t *Terminal) Close() error {
	t.close.Do(func() {
		_ = t.cmd.Process.Signal(syscall.SIGHUP)
		_ = t.pty.Close()
		kill := time.AfterFunc(closeWithin, func() { _ = t.cmd.Process.Kill() })
		_ = t.cmd.Wait()
		kill.Stop()
	})
	return nil
}
