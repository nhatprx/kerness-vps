package machine

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

var system hypervisor = qemu{}

// Sockets is the folder with the sockets of a VPS. systemd makes it.
func Sockets(name string) string { return "/run/vps-host/" + name }

// attend has nothing to do. A service of its own keeps the computer awake, see vps-awake.service, and systemd ends a virtual
// machine together with its supervisor.
func attend(int) (hasEnded func()) { return func() {} }

// processes are the commands that the user of this program runs, with their arguments. Which hypervisor it is does not matter:
// on some systems QEMU is started by a script.
func processes(string) (map[int]string, error) {
	folders, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	all := map[int]string{}
	for _, folder := range folders {
		pid, err := strconv.Atoi(folder.Name())
		if err != nil {
			continue
		}
		// The owner of the folder is not always the user: it is root when a program may not be looked into.
		status, _ := os.ReadFile(filepath.Join("/proc", folder.Name(), "status"))
		_, users, _ := strings.Cut(string(status), "\nUid:")
		if ids := strings.Fields(users); len(ids) < 2 || ids[1] != strconv.Itoa(os.Geteuid()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", folder.Name(), "cmdline"))
		if err != nil {
			continue // it has ended
		}
		all[pid] = string(bytes.ReplaceAll(bytes.TrimRight(raw, "\x00"), []byte{0}, []byte{' '}))
	}
	return all, nil
}

// memoryOf is what a virtual machine really takes: pages that Ubuntu never used, or gave back, are not in it.
func memoryOf(pid, _ int) uint64 {
	raw, _ := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	fields := bytes.Fields(raw)
	if len(fields) < 2 {
		return 0
	}
	pages, _ := strconv.ParseUint(string(fields[1]), 10, 64)
	return pages * uint64(os.Getpagesize())
}

func memoryOfComputer() (uint64, error) {
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0, err
	}
	return uint64(info.Totalram) * uint64(info.Unit), nil
}
