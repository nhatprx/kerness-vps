package siteserver

import (
	"context"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"vps-control/internal/handover"
)

// Counter counts the visits to a site, see internal/traffic.
type Counter func(name string, site http.Handler) http.Handler

// Serve answers for all sites until ctx ends, and calls ready when it does so for the first time. It runs as a user of its
// own that can read their files and nothing else, and follows the folders in public, so that nobody has to give it orders.
func Serve(ctx context.Context, public, sockets string, count Counter, ready func()) error {
	open := map[string]*handover.Door{}
	defer func() { handover.Close(slices.Collect(maps.Values(open))) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		folders, err := os.ReadDir(public)
		if err != nil {
			return err
		}
		found := map[string]bool{}
		for _, f := range folders {
			name := f.Name()
			if !f.IsDir() || !ValidName.MatchString(name) {
				continue
			}
			found[name] = true
			s := open[name]
			if s == nil {
				site := Handler(filepath.Join(public, name))
				if count != nil {
					site = count(name, site)
				}
				s = &handover.Door{Socket: filepath.Join(sockets, name+".sock")}
				s.Server = &http.Server{Handler: site, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
			}
			if err := s.Keep(); err != nil {
				return err
			}
			open[name] = s
		}
		for name, s := range open {
			if !found[name] {
				s.Remove()
				delete(open, name)
			}
		}
		if ready != nil {
			ready()
			ready = nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
