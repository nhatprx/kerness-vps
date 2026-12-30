//go:build unix

package usernet

import "syscall"

// noBroadcast makes the system refuse packets to everybody in a network. Go allows them for each socket. Allowed is asked
// only when a conversation begins, and this also holds when a network of the computer changes during one.
func noBroadcast(_, _ string, c syscall.RawConn) error {
	var failed error
	err := c.Control(func(fd uintptr) {
		failed = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 0)
	})
	if err != nil {
		return err
	}
	return failed
}
