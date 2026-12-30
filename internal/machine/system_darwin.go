package machine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

var system hypervisor = vfkit{}

// Sockets is the folder with the sockets of a VPS. It is gone after a restart, so the supervisor makes it.
func Sockets(name string) string { return "/var/run/vps-control/" + name }

// attend keeps the Mac from sleeping for as long as this virtual machine runs, and ends it together with this program. It
// only stays awake on power, and a closed MacBook still sleeps.
func attend(pid int) (hasEnded func()) {
	keep := exec.Command("/usr/bin/caffeinate", "-s", "-w", strconv.Itoa(pid))
	if keep.Start() == nil {
		go keep.Wait()
	}
	return guard(pid)
}

// processes are the commands of the hypervisor that the user of this program runs, with their arguments. That user is root,
// like the shells of the owner after sudo, and like sudo itself whoever starts it. So the file that runs counts too. Its name
// comes from macOS: the first word of a command can be anything.
func processes(hypervisor string) (map[int]string, error) {
	// Not from ps, where the words of others could look like a line of their own.
	list, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	name := filepath.Base(hypervisor)
	name = name[:min(len(name), 16)] // macOS keeps no more
	all := map[int]string{}
	for _, p := range list {
		if p.Eproc.Ucred.Uid != uint32(os.Geteuid()) || unix.ByteSliceToString(p.Proc.P_comm[:]) != name {
			continue
		}
		pid := int(p.Proc.P_pid)
		raw, err := exec.Command("/bin/ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
		if ended := new(exec.ExitError); errors.As(err, &ended) {
			continue
		} else if err != nil {
			return nil, err
		}
		all[pid] = strings.TrimSpace(string(raw))
	}
	return all, nil
}

// memoryOf: macOS gives nothing back, and counts it for a process of its own, not for vfkit. So it is all of it.
func memoryOf(_, gb int) uint64 { return uint64(gb) << 30 }

func memoryOfComputer() (uint64, error) { return unix.SysctlUint64("hw.memsize") }
