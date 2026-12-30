package terminal

import "golang.org/x/sys/unix"

const (
	getTermios, setTermios = unix.TCGETS, unix.TCSETS
	noKey                  = 0
)

// discard throws away what was typed and not read yet.
func discard(in int) { _ = unix.IoctlSetInt(in, unix.TCFLSH, unix.TCIFLUSH) }
