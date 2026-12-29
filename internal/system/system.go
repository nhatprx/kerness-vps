// Package system reads and controls the Linux machine that the dashboard runs on.
package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type Verb string

func (v Verb) Valid() bool { return v == "start" || v == "stop" || v == "restart" }

type PowerAction string

const (
	Restart  PowerAction = "restart"
	Shutdown PowerAction = "shutdown"
)

type Machine struct {
	// ceiling is the memory that the VPS can grow to, or 0. What Windows hands over on demand is not missing
	// memory, so usage is measured against the ceiling.
	ceiling func() uint64

	mu   sync.Mutex
	prev *counters
}

func New(ceiling func() uint64) *Machine { return &Machine{ceiling: ceiling} }

// Power needs the sudoers rule installed by deploy/install.sh.
func (*Machine) Power(ctx context.Context, action PowerAction) error {
	verb, ok := map[PowerAction]string{Restart: "reboot", Shutdown: "poweroff"}[action]
	if !ok {
		return errors.New("This power action is not valid")
	}
	_, err := run(ctx, 30*time.Second, "sudo", "-n", "/usr/bin/systemctl", verb)
	return err
}

// run executes a program directly, never through a shell, and returns its stdout.
func run(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	err := execute(ctx, timeout, &stdout, &stderr, name, args)
	if err != nil {
		return "", describe(ctx, err, stderr.String())
	}
	return stdout.String(), nil
}

// runCombined is for logs, where stdout and stderr belong together.
func runCombined(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	var out bytes.Buffer
	if err := execute(ctx, timeout, &out, &out, name, args); err != nil {
		return "", describe(ctx, err, out.String())
	}
	return out.String(), nil
}

func execute(ctx context.Context, timeout time.Duration, stdout, stderr *bytes.Buffer, name string, args []string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("The command %s took too long", name)
	}
	return err
}

func describe(ctx context.Context, err error, output string) error {
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, exec.ErrNotFound):
		return fmt.Errorf("%s is not installed on the VPS", err.(*exec.Error).Name)
	case errors.As(err, &exit) && strings.TrimSpace(output) != "":
		output = strings.TrimSpace(output)
		return errors.New(output[max(0, len(output)-2000):])
	}
	return err
}
