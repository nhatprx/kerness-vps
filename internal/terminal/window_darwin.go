package terminal

import "golang.org/x/sys/unix"

// discard throws away what was typed and not read yet.
func discard(in int) {
	const input = 1 // FREAD
	_ = unix.IoctlSetPointerInt(in, unix.TIOCFLUSH, input)
}
