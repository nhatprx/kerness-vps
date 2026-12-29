package backups

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The folder of Storage belongs to the user of Garage, who reads what strangers send, and that of Agent Pool to a user
// that talks to the internet too. If somebody takes over such a user, they can put a link to another file, or another
// folder, in the place of any name there, at any moment. Root would follow it, and give away or overwrite a file that is
// not theirs. So this process gives up its right to all other files first, with Landlock of the Linux kernel. That
// counts for the file itself, whatever leads to it.
//
// It does not become that user instead, because they could then read the keys of the backups out of its processes.

const (
	readRights  = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	allRights   = unix.LANDLOCK_ACCESS_FS_TRUNCATE<<1 - 1 // every one up to this
	fileRights  = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	writeRights = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE
)

// readable is what cp, chown and restic need: programs, certificates, and how to find a server by its name.
var readable = []string{
	"/usr", "/etc/ssl/certs", "/etc/ld.so.cache", "/etc/passwd", "/etc/group",
	"/etc/hosts", "/etc/nsswitch.conf", "/etc/resolv.conf", "/run/systemd/resolve",
}

// confine leaves this process and its children only the files that the job needs: those in dirs, and what every job
// uses. It cannot be undone.
func confine(dirs ...string) error {
	rules, err := newRules()
	if err != nil {
		return fmt.Errorf("The VPS cannot protect its other files from this job, so it did not start: %w", err)
	}
	defer syscall.Close(rules)
	var failed error
	allow := func(path string, rights uint64) { failed = errors.Join(failed, addRule(rules, path, rights)) }
	for _, path := range readable {
		allow(path, readRights)
	}
	for _, path := range append(dirs, os.TempDir()) { // restic packs its uploads in the last one
		allow(path, allRights)
	}
	allow(os.DevNull, fileRights)
	allow(runtimeDir, writeRights) // for the status
	if failed != nil {
		return failed
	}
	// For every thread, because Go moves work between them. Without the first call, only an administrator may do the second.
	if _, _, code := syscall.AllThreadsSyscall6(unix.SYS_PRCTL, unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0, 0); code != 0 {
		return code
	}
	if _, _, code := syscall.AllThreadsSyscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(rules), 0, 0); code != 0 {
		return code
	}
	return nil
}

func newRules() (int, error) {
	about := unix.LandlockRulesetAttr{Handled_access_fs: allRights}
	// Only this field, so that older kernels know the size.
	fd, _, code := syscall.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&about)), unsafe.Sizeof(about.Handled_access_fs), 0)
	if code != 0 {
		return 0, code
	}
	return int(fd), nil
}

func addRule(rules int, path string, rights uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil // not every system has all of them
	}
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer unix.Close(fd)
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR { // the kernel refuses the others
		rights &= fileRights
	}
	rule := unix.LandlockPathBeneathAttr{Allowed_access: rights, Parent_fd: int32(fd)}
	_, _, code := syscall.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(rules), unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
	if code != 0 {
		return fmt.Errorf("%s: %w", path, code)
	}
	return nil
}
