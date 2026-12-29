package project

import "context"

const (
	// PoolSocket is where Agent Pool answers other computers, and asks each for a key. See
	// deploy/vps-control-pool.service.
	PoolSocket = "/run/vps-control-pool/share.sock"
	poolDevice = "pool"
	poolPort   = "3466"
)

// SetPool chooses whether a project can reach Agent Pool, at http://localhost:3466. That alone is not enough: it also
// needs a key. The caller makes the key and takes it back, and refuses a project that has members, because whoever can
// use the project can read the key in it.
func (m *Manager) SetPool(ctx context.Context, name string, on bool) error {
	return m.act(ctx, name, "Changing Agent Pool", func() error {
		return m.setSocket(ctx, name, on, poolDevice, poolPort, PoolSocket, "Agent Pool")
	})
}
