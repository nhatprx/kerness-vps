package project

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
		return m.edit(ctx, name, func(now *settings) error {
			maps.DeleteFunc(now.Devices, isWeb)
			if len(ports) == 0 {
				return nil
			}
			group, err := m.webGroup()
			if err != nil {
				return err
			}
			for _, port := range ports {
				number := strconv.Itoa(port)
				now.Devices[webDevice+number] = map[string]string{
					"type": "proxy", "bind": "host", "listen": "unix:" + WebSocket(name, port), "connect": "tcp:127.0.0.1:" + number,
					"uid": "0", "gid": group, "mode": "0660",
				}
			}
			return nil
		})
	})
}

func isWeb(device string, _ map[string]string) bool { return strings.HasPrefix(device, webDevice) }
