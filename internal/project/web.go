package project

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/user"
	"strconv"
	"strings"
)

const (
	// Both are made by deploy/install.sh. The group is the one that cloudflared runs in.
	socketDir = "/var/lib/vps-control-web"
	webUser   = "vps-control-web"
	webDevice = "web-"
	// viewDevice is for the owner, who looks at an app that has no domain.
	viewDevice = "view-"
	maxViews   = 10 // ports of a project
)

// ViewSocket is where the dashboard finds a port of a project that OpenView has opened.
func ViewSocket(name string, port int) string {
	return fmt.Sprintf("%s/%s.%d.view.sock", socketDir, name, port)
}

// OpenView lets the dashboard, and nobody else, reach a port of a project. It is in the folder that cloudflared reads, but
// only this user may open the file: whoever has taken over the account at Cloudflare must not get there.
func (m *Manager) OpenView(ctx context.Context, name string, port int) error {
	if port < 1 || port > 65535 {
		return InputError("The port must be from 1 to 65535")
	}
	i, err := m.own(ctx, name)
	if err != nil {
		return err
	}
	if i.Status != "Running" {
		return ErrStopped
	}
	number := strconv.Itoa(port)
	view := map[string]string{
		"type": "proxy", "bind": "host", "listen": "unix:" + ViewSocket(name, port), "connect": "tcp:127.0.0.1:" + number,
		"uid": strconv.Itoa(os.Getuid()), "gid": "0", "mode": "0600",
	}
	if maps.Equal(i.Devices[viewDevice+number], view) {
		return nil // also while the project is busy with something else
	}
	return m.act(ctx, name, "Opening a port", func() error {
		return m.changeDevices(ctx, name, func(devices map[string]map[string]string) error {
			isView := func(device string, _ map[string]string) bool { return strings.HasPrefix(device, viewDevice) }
			count := 0
			for device := range devices {
				if isView(device, nil) && device != viewDevice+number {
					count++
				}
			}
			if count >= maxViews { // nobody needs so many at once, and the page opens them again
				maps.DeleteFunc(devices, isView)
			}
			devices[viewDevice+number] = view
			return nil
		})
	})
}

// WebSocket is where the VPS finds a port of a project that SetPorts has opened.
func WebSocket(name string, port int) string {
	return fmt.Sprintf("%s/%s.%d.sock", socketDir, name, port)
}

func webGroup() (string, error) {
	group, err := user.LookupGroup(webUser)
	if err != nil {
		return "", errors.New("The VPS is not ready for domains yet. Run deploy/deploy.sh again")
	}
	return group.Gid, nil
}

// SetPorts chooses which ports of a project can be reached from the VPS. Incus carries each of them from a socket
// file into the project's own localhost. So the firewall stays closed, the project's address does not matter, and
// only cloudflared may open the file.
func (m *Manager) SetPorts(ctx context.Context, name string, ports []int) error {
	return m.act(ctx, name, "Changing domains", func() error {
		return m.changeDevices(ctx, name, func(devices map[string]map[string]string) error {
			maps.DeleteFunc(devices, func(device string, _ map[string]string) bool { return strings.HasPrefix(device, webDevice) })
			defer fitOwnWeb(name, devices)
			if len(ports) == 0 {
				return nil
			}
			group, err := m.webGroup()
			if err != nil {
				return err
			}
			for _, port := range ports {
				devices[webDevice+strconv.Itoa(port)] = webProxy(name, port, group)
			}
			return nil
		})
	})
}

func webProxy(name string, port int, group string) map[string]string {
	return map[string]string{
		"type": "proxy", "bind": "host", "listen": "unix:" + WebSocket(name, port), "connect": "tcp:127.0.0.1:" + strconv.Itoa(port),
		"uid": "0", "gid": group, "mode": "0660",
	}
}

// changeDevices keeps everything else about a project as it is.
func (m *Manager) changeDevices(ctx context.Context, name string, change func(devices map[string]map[string]string) error) error {
	return m.edit(ctx, name, func(now *settings) error { return change(now.Devices) })
}
