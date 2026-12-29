package domains

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"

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
