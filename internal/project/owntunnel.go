package project

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"strconv"
	"strings"
	"time"
)

// A developer's own domains come in through a tunnel of the developer's own Cloudflare account. Whoever has that account
// decides where the tunnel leads. So its cloudflared runs inside the project, where it reaches what the project reaches.

const (
	tunnelProgramDevice = "own-tunnel-program"
	tunnelKeyDevice     = "own-tunnel-key"
	tunnelFolder        = "/var/lib/vps-control-tunnel"
	// countDevice is the way from cloudflared in the project to the counter on the VPS, and ownWebDevice the one from there
	// to a port that no domain of the owner leads to: those have a webDevice with the same socket.
	countDevice  = "count-"
	ownWebDevice = "ownweb-"

	tunnelStepWithin = time.Minute
	noSystemd        = 95 // the exit code of owntunnel.sh
)

const errNoSystemd = InputError("Own domains need systemd in the instance, and it does not run there")

//go:embed owntunnel.sh
var tunnelScript string

// OwnTunnel is what cloudflared in a project needs.
type OwnTunnel struct {
	ID      string
	Program string // cloudflared on the VPS
	Key     string // the file on the VPS with the token. It gets another name with another tunnel, because a mounted file stays the same
	Ports   []int
}

// TunnelAddress is where cloudflared in a project finds a port, in the words of a tunnel.
func (m *Manager) TunnelAddress(port int) string {
	if m.Count == nil {
		return "http://127.0.0.1:" + strconv.Itoa(port)
	}
	return "unix:" + countSocket(port)
}

func countSocket(port int) string { return tunnelFolder + "/" + strconv.Itoa(port) + ".sock" }

// SetOwnTunnel runs a tunnel in a project that runs. The token and the program are files of the VPS, mounted for reading.
// So they are in no snapshot, copy or backup, and two projects never run one tunnel. It can be called again at any time.
func (m *Manager) SetOwnTunnel(ctx context.Context, name string, t OwnTunnel) error {
	now, err := m.own(ctx, name)
	if err != nil {
		return err
	}
	if now.Status != "Running" {
		return ErrStopped
	}
	if err := m.tunnelStep(ctx, name, "prepare"); err != nil {
		return err
	}
	change := func(devices map[string]map[string]string) error {
		clearTunnel(devices)
		// Without its file, a project still has to start.
		devices[tunnelProgramDevice] = map[string]string{"type": "disk", "source": t.Program, "path": tunnelFolder + "/cloudflared", "readonly": "true", "required": "false"}
		devices[tunnelKeyDevice] = map[string]string{"type": "disk", "source": t.Key, "path": "/etc/vps-control-tunnel/token", "readonly": "true", "required": "false"}
		if m.Count == nil {
			return nil
		}
		group, err := m.webGroup()
		if err != nil {
			return err
		}
		for _, port := range t.Ports {
			devices[countDevice+strconv.Itoa(port)] = map[string]string{
				"type": "proxy", "bind": "instance", "listen": "unix:" + countSocket(port), "connect": "unix:" + m.Count(name, port),
				"mode": "0666", "security.uid": nobody, "security.gid": group,
			}
		}
		fitOwnWeb(name, devices)
		return nil
	}
	next := maps.Clone(now.Devices)
	if err := change(next); err != nil {
		return err
	}
	if !maps.EqualFunc(now.Devices, next, maps.Equal) {
		err := m.act(ctx, name, "Changing domains", func() error { return m.changeDevices(ctx, name, change) })
		if err != nil {
			return err
		}
	}
	return m.tunnelStep(ctx, name, "on", t.ID)
}

// DropOwnTunnel also works for a project that is off, and leaves a unit there that does not start any more.
func (m *Manager) DropOwnTunnel(ctx context.Context, name string) error {
	// What does not work in the project must not keep the token there.
	_ = m.tunnelStep(ctx, name, "off")
	return m.act(ctx, name, "Changing domains", func() error {
		return m.changeDevices(ctx, name, func(devices map[string]map[string]string) error {
			clearTunnel(devices)
			fitOwnWeb(name, devices)
			return nil
		})
	})
}

// OwnTunnels names the key file that each project has mounted, also one that was copied or renamed without the dashboard.
func (m *Manager) OwnTunnels(ctx context.Context) (map[string]string, error) {
	var found []instance
	if err := m.incus.call(ctx, "GET", "/1.0/instances?recursion=1", nil, &found); err != nil {
		return nil, err
	}
	keys := map[string]string{}
	for _, i := range found {
		if key, ok := i.Devices[tunnelKeyDevice]; ok && i.isOurs() {
			keys[i.Name] = path.Base(key["source"])
		}
	}
	return keys, nil
}

func clearTunnel(devices map[string]map[string]string) {
	maps.DeleteFunc(devices, func(device string, _ map[string]string) bool {
		return device == tunnelProgramDevice || device == tunnelKeyDevice || strings.HasPrefix(device, countDevice)
	})
}

// fitOwnWeb has the counter reach each port that it counts for a tunnel. Two devices cannot have the same socket, so there
// is none where a domain of the owner has brought one already.
func fitOwnWeb(name string, devices map[string]map[string]string) {
	maps.DeleteFunc(devices, func(device string, _ map[string]string) bool { return strings.HasPrefix(device, ownWebDevice) })
	for device, counted := range maps.Clone(devices) {
		number, ok := strings.CutPrefix(device, countDevice)
		if _, isThere := devices[webDevice+number]; !ok || isThere {
			continue
		}
		port, _ := strconv.Atoi(number)
		devices[ownWebDevice+number] = webProxy(name, port, counted["security.gid"])
	}
}

// tunnelStep runs the script in a project. It has a limit on both sides, because everything there can be replaced.
func (m *Manager) tunnelStep(ctx context.Context, name, step string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, tunnelStepWithin)
	defer cancel()
	command := append([]string{"timeout", "-k", "5", "45", "sh", "-c", tunnelScript, "owntunnel.sh", step}, args...)
	err := m.Run(ctx, name, nil, io.Discard, io.Discard, command...)
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) {
		if exit.ExitCode() == noSystemd {
			return errNoSystemd
		}
		return fmt.Errorf("The tunnel program could not be started in the instance (step %s, exit code %d)", step, exit.ExitCode())
	}
	return err
}
