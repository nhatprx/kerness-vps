package machine

import (
	"context"
	"io"
	"os"
	"os/exec"
)

// hypervisor is all that differs between QEMU and vfkit. File 3 of both is the network card.
type hypervisor interface {
	// args start the VM in the foreground. run is a private folder for sockets.
	args(s Settings, now Share, run string) []string
	// disk is the one of args that names the disk of the VPS, so no other VM has it.
	disk(s Settings) string
	// hasDatagrams tells how frames go through the card: as packets, or as a stream with their length before each.
	hasDatagrams() bool
	// console is called before cmd starts. What it returns opens the text console once cmd runs.
	console(cmd *exec.Cmd, run string) (func(context.Context) (io.ReadWriteCloser, error), error)
	// shutdown presses the power button. It does not wait for Ubuntu.
	shutdown(ctx context.Context, run string) error
}

// The network card of the VPS. The seed CD finds it by this address.
const mac = "52:54:00:4d:01:01"

// seed is the CD of the first start, or "". Setup deletes it at the end, because it has the private key of the VPS on it.
func seed(s Settings) string {
	if _, err := os.Stat(s.path("seed.iso")); err != nil {
		return ""
	}
	return s.path("seed.iso")
}
