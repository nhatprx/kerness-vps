package setup

import (
	"bufio"
	"errors"
	"io"
	"net/netip"
	"strings"
	"time"
)

// goesOnWithin tells an old failure from a new one. On Linux and macOS a reader first gets what the VPS said before, so a
// failure that it left behind long ago is followed by the rest at once.
var goesOnWithin = 3 * time.Second

// Follow reads the console of the VPS until first-boot.sh is done, and returns the address of the VPS. It may leave a
// reader behind until console is closed.
func Follow(console io.Reader, step func(string)) (netip.Addr, error) {
	messages, end := make(chan string), make(chan struct{})
	defer close(end)
	go func() {
		defer close(messages)
		lines := bufio.NewReaderSize(console, 64<<10)
		for {
			line, err := lines.ReadString('\n')
			if _, message, ok := strings.Cut(strings.TrimSpace(line), "@@vps "); ok {
				select {
				case messages <- message:
				case <-end:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	var log []string
	var failed <-chan time.Time
	failure := func() error { return errors.New("The installation inside the VPS failed:\n" + strings.Join(log, "\n")) }
	for {
		var message string
		var ok bool
		select {
		case message, ok = <-messages:
		case <-failed:
			return netip.Addr{}, failure()
		}
		if !ok && failed != nil {
			return netip.Addr{}, failure()
		}
		if !ok {
			return netip.Addr{}, errors.New("The VPS stopped before it was ready")
		}
		kind, rest, _ := strings.Cut(message, " ")
		switch kind {
		case "step":
			log, failed = nil, nil
			step(rest)
		case "log":
			log = append(log, rest)
		case "failed":
			if failed == nil { // it says so a few times
				failed = time.After(goesOnWithin)
			}
		case "ready":
			if ip, err := netip.ParseAddr(rest); err == nil {
				return ip, nil
			}
		}
	}
}
