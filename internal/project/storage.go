package project

import (
	"context"
	"strings"
)

const (
	// StorageSocket is where Storage answers S3 requests; see deploy/vps-control-storage.service.
	StorageSocket = "/run/vps-control-storage/s3.sock"
	storageDevice = "storage"
	storagePort   = "3900"
)

// SetStorage chooses whether a project can reach Storage. Incus carries one port of the project's own to the socket
// file of Storage on the VPS. So the firewall stays closed, and nothing else on the VPS can be reached.
func (m *Manager) SetStorage(ctx context.Context, name string, on bool) error {
	return m.act(ctx, name, "Changing storage", func() error {
		err := m.changeDevices(ctx, name, func(devices map[string]map[string]string) error {
			delete(devices, storageDevice)
			if on {
				// Not only on its localhost, so that Docker containers in the project can use it too. The network of the
				// project lets nobody else in.
				devices[storageDevice] = map[string]string{
					"type": "proxy", "bind": "instance", "listen": "tcp:0.0.0.0:" + storagePort, "connect": "unix:" + StorageSocket,
				}
			}
			return nil
		})
		if err != nil && strings.Contains(err.Error(), "address already in use") {
			return InputError("Another program in the project already uses port " + storagePort + ". Storage needs that port")
		}
		return err
	})
}

// DiskFree is how much more the projects together can still write, in bytes. It comes out of the disk of the VPS.
func (m *Manager) DiskFree(ctx context.Context) (uint64, error) {
	used, total, err := m.space(ctx)
	return total - min(used, total), err
}
