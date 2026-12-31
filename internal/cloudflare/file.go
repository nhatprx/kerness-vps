package cloudflare

import "vps-control/internal/disk"

// writeNow waits for the disk, because an old refresh token must not come back after a power cut: using it would end the
// connection.
func writeNow(path string, value any) error { return disk.WriteNow(path, value) }

func removeNow(path string) error { return disk.RemoveNow(path) }
