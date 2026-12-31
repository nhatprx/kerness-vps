package domains

import (
	"context"
	"maps"
	"sync"
	"time"

	"vps-control/internal/cloudflare"
)

// What the domains of developers need as well, see internal/owndomains. They have the same rules at Cloudflare.

// FindZone finds the domain at Cloudflare that a name belongs to, and refuses one that would not work.
func FindZone(ctx context.Context, client cloudflare.Client, name string) (cloudflare.Zone, error) {
	return findZone(ctx, client, name)
}

// DeleteTunnel also succeeds when the tunnel was deleted before, or is in an account that the client cannot reach any more.
func DeleteTunnel(ctx context.Context, client cloudflare.Client, account, id string) error {
	zones, err := client.Zones(ctx)
	if err != nil {
		return cloudflare.Lacks(cloudflare.ZoneRight, err)
	}
	if err = deleteTunnel(ctx, client, zones, oldTunnel{Account: account, ID: id}); err == errOtherAccount {
		return nil
	}
	return err
}

// Fresh is a name that has not answered to visitors yet, see fresh.go.
type Fresh = fresh

// Follower looks whether new names work already. Whoever uses it saves the names.
type Follower struct {
	ask  asker
	mu   sync.Mutex
	seen map[string]sight
}

func NewFollower() *Follower { return &Follower{ask: internet.ask, seen: map[string]sight{}} }

func (f *Follower) Progress(names map[string]Fresh, now time.Time) map[string]Progress {
	f.mu.Lock()
	defer f.mu.Unlock()
	return progressOf(names, f.seen, now)
}

// Check asks for those names that are due, and returns which ones work. All names have to be made here, see checkFresh.
func (f *Follower) Check(ctx context.Context, names map[string]Fresh, now time.Time) (working []string) {
	f.mu.Lock()
	maps.DeleteFunc(f.seen, func(name string, _ sight) bool { _, isFresh := names[name]; return !isFresh })
	due := dueOf(names, f.seen, now)
	f.mu.Unlock()
	lookAtAll(ctx, f.ask, due, now, func(name string, seen sight) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.seen[name] = seen
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	for name, one := range names {
		if seen := f.seen[name]; seen.answer == works && seen.since == one.Since {
			working = append(working, name)
		}
	}
	return working
}
