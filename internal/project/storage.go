package project

import (
	"context"
	"maps"
	"strings"
)

const (
	// StorageSocket is where Storage answers S3 requests; see deploy/vps-control-storage.service.
	StorageSocket = "/run/vps-control-storage/s3.sock"
	storageDevice = "storage"
	storagePort   = "3900"

	// nobody is a user without any rights on the VPS.
	nobody = "65534"
)

// SetStorage chooses whether a project can reach Storage.
func (m *Manager) SetStorage(ctx context.Context, name string, on bool) error {
	return m.act(ctx, name, "Changing storage", func() error {
		return m.setSocket(ctx, name, on, storageDevice, storagePort, StorageSocket, "Storage")
	})
}

// setSocket chooses whether a project can reach a service of the VPS. Incus carries one port of the project's own to the
// socket file of the service. So the firewall stays closed, and nothing else on the VPS can be reached.
//
// Without a user, Incus would open that file as root. The folder of the file belongs to the user of the service, so
// somebody who has taken over the service could put a link to the socket of Incus there, and the project would be root.
func (m *Manager) setSocket(ctx context.Context, name string, on bool, device, port, socket, label string) error {
	err := m.changeDevices(ctx, name, func(devices map[string]map[string]string) error {
		delete(devices, device)
		if on {
			// Not only on its localhost, so that Docker containers in the project can use it too. The network of the
			// project lets nobody else in.
			devices[device] = map[string]string{
				"type": "proxy", "bind": "instance", "listen": "tcp:0.0.0.0:" + port, "connect": "unix:" + socket,
				"security.uid": nobody, "security.gid": nobody,
			}
		}
		return nil
	})
	if err != nil && strings.Contains(err.Error(), "address already in use") {
		return InputError("Another program in the instance already uses port " + port + ". " + label + " needs that port")
	}
	return err
}

// dropRights gives nobody's rights to the devices of setSocket that were made before it did so, and says whether there
// are any.
func dropRights(devices map[string]map[string]string) (changed bool) {
	for _, name := range []string{storageDevice, poolDevice} {
		if d := devices[name]; d["type"] == "proxy" && (d["security.uid"] != nobody || d["security.gid"] != nobody) {
			d = maps.Clone(d) // edit compares with the old one
			d["security.uid"], d["security.gid"] = nobody, nobody
			devices[name], changed = d, true
		}
	}
	return changed
}

// DiskFree is how much more the projects together can still write, in bytes. It comes out of the disk of the VPS.
func (m *Manager) DiskFree(ctx context.Context) (uint64, error) {
	free, _, err := m.Space(ctx)
	return free, err
}
