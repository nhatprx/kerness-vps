//go:build unix

package update

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"syscall"
)

// lockFile holds until the file is closed.
func lockFile(file *os.File, wait bool) error {
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(file.Fd()), how); err != nil {
		return errors.New("Another update is running")
	}
	return nil
}

func runAs(cmd *exec.Cmd, uid, gid uint32) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: gid}}
	return nil
}

func ownerOf(info fs.FileInfo) (uid, gid int, err error) {
	owner := info.Sys().(*syscall.Stat_t)
	return int(owner.Uid), int(owner.Gid), nil
}
