package machine

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"

	"github.com/creack/pty"
)

// vfkit runs a VPS on macOS, with the virtualization of Apple. This is for version 0.6.1, the last one for macOS 14.
type vfkit struct{}

func (vfkit) disk(s Settings) string { return "virtio-blk,path=" + s.path("disk.raw") }

func (v vfkit) args(s Settings, now Share, run string) []string {
	args := []string{
		"--cpus", strconv.Itoa(now.CPU), "--memory", strconv.Itoa(now.MemoryGB * 1024),
		"--bootloader", "efi,variable-store=" + s.path("efi") + ",create",
		"--restful-uri", "unix://" + path.Join(run, "vfkit.sock"),
		"--device", v.disk(s),
	}
	if cd := seed(s); cd != "" {
		args = append(args, "--device", "virtio-blk,path="+cd)
	}
	return append(args,
		"--device", "virtio-net,fd=3,mac="+mac, "--device", "virtio-rng", "--device", "virtio-balloon",
		"--device", "virtio-serial,stdio")
}

func (vfkit) hasDatagrams() bool { return true }

// terminal is a console over a terminal of our own.
type terminal struct {
	*os.File
	theirs *os.File
}

// Close begins with the end of vfkit, because that also ends a Read of ours.
func (t terminal) Close() error {
	t.theirs.Close()
	return t.File.Close()
}

// This version of vfkit cannot make a terminal, but wants one: it changes the mode of its input. It also writes a line for each
// request of shutdown there, which nobody can turn off.
func (vfkit) console(cmd *exec.Cmd, _ string) (func(context.Context) (io.ReadWriteCloser, error), error) {
	ours, theirs, err := pty.Open()
	if err != nil {
		return nil, err
	}
	cmd.Stdin, cmd.Stdout = theirs, theirs
	return func(context.Context) (io.ReadWriteCloser, error) { return terminal{ours, theirs}, nil }, nil
}

func (vfkit) shutdown(ctx context.Context, run string) error {
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", path.Join(run, "vfkit.sock"))
	}}}
	ask, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://vfkit/vm/state", strings.NewReader(`{"state":"Stop"}`))
	if err != nil {
		return err
	}
	ask.Header.Set("Content-Type", "application/json")
	answer, err := client.Do(ask)
	if err != nil {
		return err
	}
	defer answer.Body.Close()
	if answer.StatusCode/100 != 2 {
		return fmt.Errorf("vfkit answered %s", answer.Status)
	}
	return nil
}
