package main

import (
	"fmt"
	"net"
)

// listen opens a port of this computer. The name localhost stands for 127.0.0.1 and ::1, and browsers try the second
// one first. So it takes both or none: on the other one, any user of this computer could show a copy of the sign-in page.
func listen(address string) ([]net.Listener, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	hosts := []string{host}
	if host == "localhost" {
		hosts = []string{"127.0.0.1", "::1"}
	}
	var open []net.Listener
	for _, host := range hosts {
		listener, err := net.Listen("tcp", net.JoinHostPort(host, port))
		if err != nil && host == "::1" && !hasIPv6() {
			continue
		}
		if err != nil {
			closeAll(open)
			return nil, fmt.Errorf("Could not open %s. Another program may use it: %w", address, err)
		}
		open = append(open, listener)
	}
	return open, nil
}

// hasIPv6 is false where IPv6 is turned off. Where only one port is taken, others still work.
func hasIPv6() bool {
	listener, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		return false
	}
	listener.Close()
	return true
}

func closeAll(listeners []net.Listener) {
	for _, one := range listeners {
		one.Close()
	}
}

// isTaken tells whether another program has the address of the dashboard. That program may not answer like the dashboard,
// such as vps-connect without a connection.
func isTaken() bool {
	listeners, err := listen(localHost)
	closeAll(listeners)
	return err != nil
}
