package pool

import (
	"errors"
	"fmt"
	"net"
	"os/user"
	"strconv"

	"golang.org/x/sys/unix"
)

// answeredBy asks the kernel who opened the socket at the other end. A program cannot lie about that.
func answeredBy(conn *net.UnixConn, name string) error {
	want, err := user.Lookup(name)
	if err != nil {
		return err
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var is *unix.Ucred
	var failed error
	if err := raw.Control(func(fd uintptr) { is, failed = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil || failed != nil {
		return errors.Join(err, failed)
	}
	if got := strconv.FormatUint(uint64(is.Uid), 10); got != want.Uid {
		return fmt.Errorf("the user %s answers there, and not %s", got, name)
	}
	return nil
}
