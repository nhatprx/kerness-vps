package machine

import (
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

var system hypervisor = vfkit{}

// Sockets is the folder with the sockets of a VPS. It is gone after a restart, so the supervisor makes it.
func Sockets(name string) string { return "/var/run/vps-control/" + name }

// awake keeps the Mac from sleeping for as long as this process runs. It only works on power, and a closed MacBook still
// sleeps.
func awake(pid int) {
	keep := exec.Command("/usr/bin/caffeinate", "-s", "-w", strconv.Itoa(pid))
	if keep.Start() == nil {
		go keep.Wait()
	}
}

// processes are the commands that run on this computer, with their arguments.
func processes() (map[int]string, error) {
	raw, err := exec.Command("/bin/ps", "-axww", "-o", "pid=,command=").Output()
	if err != nil {
		return nil, err
	}
	all := map[int]string{}
	for line := range strings.Lines(string(raw)) {
		number, command, _ := strings.Cut(strings.TrimSpace(line), " ")
		if pid, err := strconv.Atoi(number); err == nil {
			all[pid] = strings.TrimSpace(command)
		}
	}
	return all, nil
}

// memoryOf: macOS gives nothing back, and counts it for a process of its own, not for vfkit. So it is all of it.
func memoryOf(_, gb int) uint64 { return uint64(gb) << 30 }

func memoryOfComputer() (uint64, error) { return unix.SysctlUint64("hw.memsize") }
