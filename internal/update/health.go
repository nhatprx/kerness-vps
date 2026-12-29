package update

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"vps-control/internal/release"
)

const (
	// healthSocket is where a dashboard says that it works. An older version asks the newer one here, so this address
	// and the answer have to stay as they are.
	healthSocket = "/run/vps-control/health.sock"
	healthPath   = "/health"
	answerWithin = 5 * time.Second
	port         = 51820
)

type health struct {
	Version string `json:"version"`
}

// ServeHealth lets root ask whether this dashboard works. dir belongs to the user of the dashboard alone.
func ServeHealth(ctx context.Context, dir string, check func(context.Context) error) error {
	path := dir + "/health.sock"
	_ = os.Remove(path) // left over from a crash
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+healthPath, func(w http.ResponseWriter, r *http.Request) {
		if err := check(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(health{release.Version})
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: answerWithin}
	context.AfterFunc(ctx, func() { srv.Close() })
	return srv.Serve(listener)
}

// askHealth fails unless the dashboard behind socket works and is of this version.
func askHealth(ctx context.Context, socket, version string) error {
	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", socket)
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://dashboard"+healthPath, nil)
	if err != nil {
		return err
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var got health
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the dashboard answered %d", res.StatusCode)
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 4<<10)).Decode(&got); err != nil {
		return err
	}
	if got.Version != version {
		return fmt.Errorf("version %q answered", got.Version)
	}
	return nil
}

// isPortOpen looks for the UDP port of WireGuard in the kernel's own lists.
func isPortOpen() bool {
	for _, list := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		raw, _ := os.ReadFile(list)
		for line := range strings.Lines(string(raw)) {
			if f := strings.Fields(line); len(f) > 1 && strings.HasSuffix(f[1], fmt.Sprintf(":%04X", port)) {
				return true
			}
		}
	}
	return false
}
