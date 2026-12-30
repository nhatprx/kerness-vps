package domains

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"slices"
	"strings"
	"time"

	"vps-control/internal/system"
)

const (
	// unit and Program come from deploy/install.sh.
	unit    = "vps-control-web.service"
	Program = "/usr/local/lib/vps-control/cloudflared"
	// TokenFile is in the data directory. The unit names it too.
	TokenFile = "cloudflared.token"
)

// Cloudflared runs as a system service. It gets its token through a file, so that it shows up neither in the
// list of processes nor in a log.
type Cloudflared struct {
	Path    string // of the token
	Program string
	Act     func(ctx context.Context, service string, verb system.Verb) error
	// HasDoors tells whether the process that runs has the group for the sockets of the doors.
	HasDoors func(ctx context.Context) (bool, error)
}

const doorGroup = "vps-control-door" // from deploy/install.sh

// RunsWithDoors is for HasDoors. The unit does not tell: it may have changed since cloudflared started.
func RunsWithDoors(ctx context.Context) (bool, error) {
	group, err := user.LookupGroup(doorGroup)
	if err != nil {
		return false, err
	}
	pid, err := exec.CommandContext(ctx, "systemctl", "show", "-P", "MainPID", unit).Output()
	if err != nil {
		return false, err
	}
	status, err := os.ReadFile("/proc/" + strings.TrimSpace(string(pid)) + "/status")
	if errors.Is(err, fs.ErrNotExist) { // it is just starting again
		return false, nil
	}
	return hasGroup(string(status), group.Gid), err
}

func hasGroup(status, group string) bool {
	for line := range strings.Lines(status) {
		if list, ok := strings.CutPrefix(line, "Groups:"); ok {
			return slices.Contains(strings.Fields(list), group)
		}
	}
	return false
}

// OpenDoors restarts cloudflared if it still runs as an older version of the unit started it: install.sh leaves it alone,
// because visitors of websites feel a restart.
func (c Cloudflared) OpenDoors(ctx context.Context) error {
	for range 10 { // one that has just started gets its groups in a moment
		if has, err := c.HasDoors(ctx); has || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return c.Act(ctx, unit, "restart")
}

func (c Cloudflared) Start(ctx context.Context, token string) error {
	if _, err := os.Stat(c.Program); err != nil {
		return errors.New("Cloudflared is not installed on the VPS. Run deploy/deploy.sh again")
	}
	if now, err := os.ReadFile(c.Path); err == nil && bytes.Equal(now, []byte(token)) {
		return c.Act(ctx, unit, "start")
	}
	temporary := c.Path + ".new"
	if err := os.WriteFile(temporary, []byte(token), 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, c.Path); err != nil {
		return err
	}
	return c.Act(ctx, unit, "restart")
}

func (c Cloudflared) Stop(ctx context.Context) error {
	err := os.Remove(c.Path)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return errors.Join(err, c.Act(ctx, unit, "stop"))
}
