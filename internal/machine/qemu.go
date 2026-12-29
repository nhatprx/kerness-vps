package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path"
	"strconv"
	"strings"
)

// qemu runs a VPS on Linux, with KVM.
type qemu struct{}

// comma writes a path the way it has to be inside of an option of QEMU.
func comma(path string) string { return strings.ReplaceAll(path, ",", ",,") }

func (qemu) disk(s Settings) string {
	return "if=none,id=disk,file=" + comma(s.path("disk.raw")) + ",format=raw,discard=unmap,detect-zeroes=unmap"
}

func (q qemu) args(s Settings, now Share, run string) []string {
	args := []string{"-machine", "q35"}
	if s.Firmware != "" { // arm64
		args = []string{"-machine", "virt,gic-version=host", "-bios", s.Firmware}
	}
	args = append(args,
		"-accel", "kvm", "-cpu", "host",
		"-name", s.Name, "-smp", strconv.Itoa(now.CPU), "-m", strconv.Itoa(now.MemoryGB)+"G",
		"-nodefaults", "-no-user-config", "-display", "none",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		// QEMU's own way of caching passes on every flush of Ubuntu, and works on every file system.
		"-drive", q.disk(s), "-device", "virtio-blk-pci,drive=disk,bootindex=1")
	if cd := seed(s); cd != "" {
		args = append(args, "-drive", "if=none,id=seed,file="+comma(cd)+",format=raw,readonly=on", "-device", "virtio-blk-pci,drive=seed")
	}
	return append(args,
		"-netdev", "stream,id=net,server=off,addr.type=fd,addr.str=3", "-device", "virtio-net-pci,netdev=net,mac="+mac,
		"-device", "virtio-balloon-pci,free-page-reporting=on", "-device", "virtio-rng-pci",
		"-device", "virtio-serial-pci", "-chardev", "socket,id=con,path="+comma(path.Join(run, "tty.sock"))+",server=on,wait=off",
		"-device", "virtconsole,chardev=con",
		"-qmp", "unix:"+comma(path.Join(run, "qmp.sock"))+",server=on,wait=off")
}

func (qemu) hasDatagrams() bool { return false }

func (qemu) console(_ *exec.Cmd, run string) (func(context.Context) (io.ReadWriteCloser, error), error) {
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		return new(net.Dialer).DialContext(ctx, "unix", path.Join(run, "tty.sock"))
	}, nil
}

func (qemu) shutdown(ctx context.Context, run string) error {
	conn, err := new(net.Dialer).DialContext(ctx, "unix", path.Join(run, "qmp.sock"))
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	in := json.NewDecoder(conn) // it begins with a greeting
	for _, command := range []string{"qmp_capabilities", "system_powerdown"} {
		if _, err := fmt.Fprintf(conn, "{\"execute\":%q}\n", command); err != nil {
			return err
		}
		for {
			var answer struct {
				Return *json.RawMessage
				Error  *struct{ Desc string }
			}
			if err := in.Decode(&answer); err != nil {
				return err
			}
			if answer.Error != nil {
				return errors.New(answer.Error.Desc)
			}
			if answer.Return != nil {
				break
			}
		}
	}
	return nil
}
