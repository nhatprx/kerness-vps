//go:build linux || darwin

package machine

import (
	"io"
	"log"
	"os/exec"
	"strconv"
	"syscall"
)

// guard ends a process as soon as this program is gone, however that happens. The virtual machine would otherwise go on
// without a network, and keep the disk. done has to be called when the process has ended by itself, because its number can
// belong to another one later. Only macOS needs this: systemd ends everything of a service together.
func guard(pid int) (done func()) {
	// The end of this program closes the pipe. Then read fails.
	watch := exec.Command("/bin/sh", "-c", `read -r word || kill -9 "$1"`, "sh", strconv.Itoa(pid))
	watch.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // launchd ends the group of a program that crashed
	pipe, err := watch.StdinPipe()
	if err == nil {
		err = watch.Start()
	}
	if err != nil {
		log.Printf("Nothing will end the virtual machine if this program crashes: %v", err)
		return func() {}
	}
	return func() {
		_, _ = io.WriteString(pipe, "ended\n")
		_ = watch.Wait()
	}
}
