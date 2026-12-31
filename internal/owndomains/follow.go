package owndomains

import (
	"context"
	"slices"
	"time"

	"vps-control/internal/domains"
)

// A new name gets its link on the page when it has worked once, for the reasons that internal/domains/fresh.go tells.

const (
	followEvery = 2 * time.Second
	usualTime   = 3 * time.Minute // for a name to get its record
)

// fresh are the names that are at Cloudflare and have not worked yet.
func (t tunnel) fresh() map[string]domains.Fresh {
	list := map[string]domains.Fresh{}
	for _, n := range t.Names {
		if n.Done && n.Since != 0 {
			list[n.Name] = domains.Fresh{Since: n.Since, Zone: n.Zone}
		}
	}
	return list
}

func (n name) progress(state string, seen map[string]domains.Progress) *domains.Progress {
	p, isFresh := seen[n.Name]
	switch {
	case n.Since == 0:
		return nil
	case !n.Done && (state == failed || time.Since(time.UnixMilli(n.Since)) >= usualTime):
		return &domains.Progress{State: domains.Late} // the error says what is wrong
	case !n.Done:
		return &domains.Progress{State: domains.Creating}
	case !isFresh: // it works, and is saved in a moment
		return nil
	}
	return &p
}

func (m *Manager) follow(ctx context.Context) {
	tick := time.NewTicker(followEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			m.checkFresh(ctx, time.Now())
		}
	}
}

func (m *Manager) checkFresh(ctx context.Context, now time.Time) {
	all := map[string]domains.Fresh{}
	for _, t := range m.current().Tunnels {
		for name, f := range t.fresh() { // a name is only once on this VPS
			all[name] = f
		}
	}
	working := m.follower.Check(ctx, all, now)
	if len(working) == 0 {
		return
	}
	// When it cannot be saved, it is tried again.
	_ = m.change(func(s *settings) error {
		for _, t := range s.Tunnels {
			for i, n := range t.Names {
				if n.Since == all[n.Name].Since && slices.Contains(working, n.Name) {
					t.Names[i].Since = 0
				}
			}
		}
		return nil
	})
}
