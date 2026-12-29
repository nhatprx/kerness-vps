package setup

import (
	"bufio"
	"errors"
	"io"
	"net/netip"
	"strings"
)

// Follow reads the serial port of the VPS until first-boot.sh is done, and returns the address of the VPS.
func Follow(serial io.Reader, step func(string)) (netip.Addr, error) {
	var log []string
	lines := bufio.NewReaderSize(serial, 64<<10)
	for {
		line, err := lines.ReadString('\n')
		if _, message, ok := strings.Cut(strings.TrimSpace(line), "@@vps "); ok {
			kind, rest, _ := strings.Cut(message, " ")
			switch kind {
			case "step":
				step(rest)
			case "log":
				log = append(log, rest)
			case "failed":
				return netip.Addr{}, errors.New("The installation inside the VPS failed:\n" + strings.Join(log, "\n"))
			case "ready":
				if ip, err := netip.ParseAddr(rest); err == nil {
					return ip, nil
				}
			}
		}
		if err != nil {
			return netip.Addr{}, errors.New("The VPS stopped before it was ready")
		}
	}
}
