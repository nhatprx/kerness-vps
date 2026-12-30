//go:build !windows

package terminal

import (
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// endings are the ways in which somebody ends a program from outside.
var endings = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

func (s *Screen) setUp() bool {
	deep := os.Getenv("COLORTERM")
	s.hasFewColors = !strings.Contains(deep, "truecolor") && !strings.Contains(deep, "24bit")
	return os.Getenv("TERM") != "dumb"
}

// ownsWindow is false, because the terminal of a double click stays open.
func ownsWindow() bool { return false }

// quiet hides what somebody types while the program works. Ctrl+C still ends it, but Ctrl+Z and Ctrl+\ do nothing, because
// they would leave the window as it is.
func quiet(in int) (func() error, error) {
	before, err := unix.IoctlGetTermios(in, getTermios)
	if err != nil {
		return nil, err
	}
	now := *before
	now.Lflag &^= unix.ECHO
	now.Cc[unix.VSUSP], now.Cc[unix.VQUIT] = noKey, noKey
	return func() error { return unix.IoctlSetTermios(in, setTermios, before) }, unix.IoctlSetTermios(in, setTermios, &now)
}

// comesMore waits for the rest of a key that sends several characters. Esc alone has none.
func comesMore(in int, wait time.Duration) bool {
	for end := time.Now().Add(wait); ; {
		var set unix.FdSet
		set.Set(in)
		left := unix.NsecToTimeval(max(0, time.Until(end)).Nanoseconds())
		n, err := unix.Select(in+1, &set, nil, nil, &left)
		if err != unix.EINTR {
			return err == nil && n > 0
		}
	}
}
