package project

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os/user"
	"strconv"
	"strings"
)

const (
	// Both are made by deploy/install.sh. The group is the one that cloudflared runs in.
	socketDir = "/var/lib/vps-control-web"
	webUser   = "vps-control-web"
	webDevice = "web-"
)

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
			if len(ports) == 0 {
				return nil
			}
			group, err := m.webGroup()
			if err != nil {
				return err
			}
			for _, port := range ports {
				number := strconv.Itoa(port)
				devices[webDevice+number] = map[string]string{
					"type": "proxy", "bind": "host", "listen": "unix:" + WebSocket(name, port), "connect": "tcp:127.0.0.1:" + number,
					"uid": "0", "gid": group, "mode": "0660",
				}
			}
			return nil
		})
	})
}

// changeDevices keeps everything else about a project as it is.
func (m *Manager) changeDevices(ctx context.Context, name string, change func(devices map[string]map[string]string) error) error {
	var now struct {
		Architecture string                       `json:"architecture"`
		Config       map[string]string            `json:"config"`
		Description  string                       `json:"description"`
		Devices      map[string]map[string]string `json:"devices"`
		Ephemeral    bool                         `json:"ephemeral"`
		Profiles     []string                     `json:"profiles"`
		Stateful     bool                         `json:"stateful"`
	}
	if err := m.incus.call(ctx, http.MethodGet, instancePath(name), nil, &now); err != nil {
		return err
	}
	devices := maps.Clone(now.Devices)
	if err := change(devices); err != nil {
		return err
	}
	if maps.EqualFunc(devices, now.Devices, maps.Equal) {
		return nil
	}
	now.Devices = devices
	// PATCH cannot take a device away.
	return m.incus.call(ctx, http.MethodPut, instancePath(name), now, nil)
}
