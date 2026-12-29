//go:build !windows

package tunnel

import "golang.zx2c4.com/wireguard/conn"

func newBind() conn.Bind { return conn.NewDefaultBind() }
