//go:build !linux

package pool

import "net"

// answeredBy is only for the VPS. Elsewhere the dashboard just compiles, and has no Agent Pool.
func answeredBy(*net.UnixConn, string) error { return nil }
