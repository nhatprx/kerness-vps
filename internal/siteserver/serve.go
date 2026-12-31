package siteserver

import (
	"context"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"vps-control/internal/handover"
	"vps-control/internal/traffic"
)

const requestsPerSecond = 2000 // to one site

// Counter counts the visits to a site, see internal/traffic.
type Counter func(name string, site http.Handler) http.Handler

// Serve answers for all sites until ctx ends, and calls ready when it does so for the first time. It runs as a user of its
// own that can read their files and nothing else, and follows the folders in public, so that nobody has to give it orders.
func Serve(ctx context.Context, public, sockets string, count Counter, ready func()) error {
	return serve(ctx, public, sockets, count, traffic.RoomForSites(requestsPerSecond), ready)
}

func serve(ctx context.Context, public, sockets string, count Counter, all *traffic.Room, ready func()) error {
	open := map[string]*handover.Door{}
	defer func() { handover.Close(slices.Collect(maps.Values(open))) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for tries := 0; ; tries++ {
		folders, err := os.ReadDir(public)
		if err != nil {
			return err
		}
		found, failed := map[string]bool{}, false
		for _, f := range folders {
			name := f.Name()
			if !f.IsDir() || !ValidName.MatchString(name) {
				continue
			}
			found[name] = true
			s := open[name]
			if s == nil {
				var visits func(http.Handler) http.Handler
				if count != nil {
					visits = func(site http.Handler) http.Handler { return count(name, site) }
				}
				s = all.Share().Door(filepath.Join(sockets, name+".sock"), visits, Handler(filepath.Join(public, name)))
				open[name] = s
			}
			// One that fails must not take the others with it.
			if err := s.Keep(); err != nil {
				failed = true
				log.Printf("%s: %v", name, err)
			}
		}
		for name, s := range open {
			if !found[name] {
				s.Remove()
				delete(open, name)
			}
		}
		// The one from before ends then, so it waits for one that fails, but not for ever.
		if ready != nil && (!failed || tries >= 10) {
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
