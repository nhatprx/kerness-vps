package tunnel

import (
	"errors"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/conn"
)

// steadyBind keeps receiving when nobody listens at the other end for a moment, such as while the dashboard restarts.
// Windows reports that as an error of the next receive, after which WireGuard would never receive again.
type steadyBind struct{ conn.Bind }

func newBind() conn.Bind { return steadyBind{conn.NewDefaultBind()} }

func (b steadyBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	receivers, port, err := b.Bind.Open(port)
	for i, receive := range receivers {
		receivers[i] = func(packets [][]byte, sizes []int, from []conn.Endpoint) (int, error) {
			for { // each of these errors answers one packet that was sent, so this ends
				n, err := receive(packets, sizes, from)
				if !errors.Is(err, windows.WSAECONNRESET) && !errors.Is(err, windows.WSAENETRESET) {
					return n, err
				}
			}
		}
	}
	return receivers, port, err
}
