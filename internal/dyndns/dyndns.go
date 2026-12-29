// Package dyndns keeps a domain name pointed at the VPS. Home connections change their address now and then,
// and a device that is away from home at that moment has no other way to find the new one.
package dyndns

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/cloudflare"
)

const (
	checkEvery = 2 * time.Minute
	// Also when the address is the same: someone may have changed the record.
	refreshEvery = 6 * time.Hour
	callWithin   = 30 * time.Second
)

// Cloud is the connection to the owner's Cloudflare account.
type Cloud interface {
	Client(ctx context.Context) (cloudflare.Client, error)
}

type Store interface {
	DynDNS(value any) error
	SetDynDNS(value any) error
}

// Network is where devices learn the addresses of the VPS.
type Network interface {
	Endpoint() string
	SetEndpoint(addresses string) error
}

type settings struct {
	Name string `json:"name"` // "" means off
	// Mark is on the records made here. It stays when this is turned off: the record stays too, and is ours the next time.
	Mark string `json:"mark"`
	// Old are the marks from before a backup with another one was restored. Their records are still ours.
	Old []string `json:"old,omitempty"`
}

func (s settings) isOurs(mark string) bool { return mark == s.Mark || slices.Contains(s.Old, mark) }

// State is what the owner sees.
type State struct {
	Name  string  `json:"name"`
	IP    string  `json:"ip"` // "" until the first update
	Error *string `json:"error"`
}

type Updater struct {
	store   Store
	cloud   Cloud
	network Network
	notice  func(message string, ok bool)
	trace   string // answers with our address

	wake chan struct{} // for Run
	busy sync.Mutex    // one update at a time

	mu       sync.Mutex
	settings settings
	ip       netip.Addr
	updated  time.Time
	err      error
}

func New(store Store, cloud Cloud, network Network, notice func(message string, ok bool)) (*Updater, error) {
	u := &Updater{store: store, cloud: cloud, network: network, notice: notice, trace: whoAmI, wake: make(chan struct{}, 1)}
	return u, store.DynDNS(&u.settings)
}

// Reload reads the settings again after they were restored from a backup.
func (u *Updater) Reload() error {
	u.busy.Lock()
	defer u.busy.Unlock()
	var s settings
	if err := u.store.DynDNS(&s); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	s.Mark = cmp.Or(s.Mark, u.settings.Mark) // from before it was turned on for the first time
	for _, mark := range append([]string{u.settings.Mark}, u.settings.Old...) {
		if mark != "" && !s.isOurs(mark) {
			s.Old = append(s.Old, mark)
		}
	}
	if err := u.store.SetDynDNS(s); err != nil {
		return err
	}
	u.settings, u.updated, u.err = s, time.Time{}, nil
	return nil
}

// Refresh has Run look at the record now, after Cloudflare was connected.
func (u *Updater) Refresh() {
	u.mu.Lock()
	u.updated = time.Time{}
	u.mu.Unlock()
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

// Accepts says why another connection to Cloudflare does not fit, or nil.
func (u *Updater) Accepts(_ context.Context, _ cloudflare.Client, zones []cloudflare.Zone) error {
	name := u.State().Name
	if _, ok := cloudflare.ZoneOf(zones, name); !ok && name != "" {
		return cloudflare.InputError("This Cloudflare account does not have the domain of " + name + ", which Auto-update IP uses")
	}
	return nil
}

func (u *Updater) State() State {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := State{Name: u.settings.Name}
	if u.ip.IsValid() {
		s.IP = u.ip.String()
	}
	if u.err != nil {
		text := u.err.Error()
		s.Error = &text
	}
	return s
}

// Configure points name at the VPS right away, and goes on with it only when that worked. An empty name turns updates off.
// takeOver allows a name that another VPS uses.
func (u *Updater) Configure(ctx context.Context, name string, takeOver bool) error {
	u.busy.Lock()
	defer u.busy.Unlock()
	u.mu.Lock()
	now := u.settings
	u.mu.Unlock()
	next := settings{Name: name, Mark: now.Mark, Old: now.Old}
	if name == "" {
		return u.use(next, netip.Addr{})
	}
	if err := cloudflare.CheckName(name); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	client, err := u.cloud.Client(ctx)
	if err != nil {
		return err
	}
	ip, err := publicIP(ctx, u.trace)
	if err != nil {
		return err
	}
	if next.Mark == "" { // saved before the first record has it, or a power cut could make that the record of a stranger
		next.Mark = newMark()
		now.Mark = next.Mark
		if err := u.store.SetDynDNS(now); err != nil {
			return err
		}
		u.mu.Lock()
		u.settings = now
		u.mu.Unlock()
	}
	if err := point(ctx, client, next, ip, takeOver); err != nil {
		return err
	}
	if err := u.network.SetEndpoint(withName(u.network.Endpoint(), name, ip)); err != nil {
		return err
	}
	return u.use(next, ip)
}

// Disconnect turns updates off. With remove, it also deletes the records that were ever made here, and gives the devices
// the address in the place of the name. left says what is still at Cloudflare then, or is empty.
func (u *Updater) Disconnect(ctx context.Context, remove bool) (left string, err error) {
	u.busy.Lock()
	defer u.busy.Unlock()
	u.mu.Lock()
	s, ip := u.settings, u.ip
	u.mu.Unlock()
	if remove && s.Mark != "" {
		if s.Name != "" {
			if !ip.IsValid() {
				ctx, cancel := context.WithTimeout(ctx, callWithin)
				ip, _ = publicIP(ctx, u.trace)
				cancel()
			}
			if ip.IsValid() {
				if err := u.network.SetEndpoint(withoutName(u.network.Endpoint(), s.Name, ip)); err != nil {
					return "", err
				}
			}
		}
		left = u.erase(ctx, s)
	}
	return left, u.use(settings{Mark: s.Mark, Old: s.Old}, netip.Addr{})
}

func (u *Updater) erase(ctx context.Context, s settings) string {
	var zones, unread []cloudflare.Zone
	var names []string
	isOurs := func(r cloudflare.Record) bool { return r.Type == "A" && s.isOurs(r.Comment) }
	client, err := u.cloud.Client(ctx)
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, callWithin)
		zones, err = client.Zones(ctx)
		cancel()
	}
	if err == nil {
		names, unread = client.Sweep(ctx, zones, isOurs)
	}
	zone, ok := cloudflare.ZoneOf(zones, s.Name)
	if s.Name != "" && (!ok || slices.Contains(unread, zone)) {
		names = append(names, s.Name)
	}
	if len(names) == 0 && (err != nil || len(unread) > 0) { // turned off before, so its name is not known any more
		return "There may still be DNS records with the comment " + strings.Join(append([]string{s.Mark}, s.Old...), " or ") + " at Cloudflare. Delete them there"
	}
	if len(names) == 0 {
		return ""
	}
	return "This DNS record of Auto-update IP may still be at Cloudflare. Delete it there: " + strings.Join(names, ", ")
}

func (u *Updater) use(next settings, ip netip.Addr) error {
	if err := u.store.SetDynDNS(next); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.settings, u.ip, u.updated, u.err = next, ip, time.Now(), nil
	return nil
}

// withName puts name first, in the place of ip. The port stays, because the router may forward another one than usual.
func withName(endpoints, name string, ip netip.Addr) string {
	var named, others []string
	for endpoint := range strings.SplitSeq(endpoints, ",") {
		endpoint = strings.TrimSpace(endpoint)
		host, port, err := net.SplitHostPort(endpoint)
		switch {
		case endpoint == "":
		case err == nil && (host == name || host == ip.String()):
			if endpoint = net.JoinHostPort(name, port); !slices.Contains(named, endpoint) {
				named = append(named, endpoint)
			}
		default:
			others = append(others, endpoint)
		}
	}
	if len(named) == 0 {
		named = []string{name}
	}
	return strings.Join(append(named, others...), ", ")
}

// withoutName puts ip back in the place of name, with the same port.
func withoutName(endpoints, name string, ip netip.Addr) string {
	var list []string
	for endpoint := range strings.SplitSeq(endpoints, ",") {
		endpoint = strings.TrimSpace(endpoint)
		if host, port, err := net.SplitHostPort(endpoint); err == nil && host == name {
			endpoint = net.JoinHostPort(ip.String(), port)
		} else if endpoint == name {
			endpoint = ip.String()
		}
		if endpoint != "" && !slices.Contains(list, endpoint) {
			list = append(list, endpoint)
		}
	}
	return strings.Join(list, ", ")
}

// Run follows the address until ctx ends.
func (u *Updater) Run(ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		u.update(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-u.wake:
		}
	}
}

func (u *Updater) update(ctx context.Context) {
	u.busy.Lock()
	defer u.busy.Unlock()
	u.mu.Lock()
	settings, before, updated := u.settings, u.ip, u.updated
	u.mu.Unlock()
	if settings.Name == "" {
		return
	}
	stopping := ctx
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	ip, err := publicIP(ctx, u.trace)
	if err == nil {
		if ip == before && time.Since(updated) < refreshEvery {
			u.mu.Lock()
			u.err = nil
			u.mu.Unlock()
			return
		}
		var client cloudflare.Client
		if client, err = u.cloud.Client(ctx); err == nil {
			err = point(ctx, client, settings, ip, false)
		}
		if err != nil {
			// Perhaps only the answer got lost, so nobody knows where the name leads now. Look again next time.
			u.mu.Lock()
			u.updated = time.Time{}
			u.mu.Unlock()
		}
	}
	if stopping.Err() != nil {
		return
	}
	u.mu.Lock()
	isNews := err != nil && (u.err == nil || u.err.Error() != err.Error()) && !isAboutConnection(err)
	if u.err = err; err == nil {
		u.ip, u.updated = ip, time.Now()
	}
	u.mu.Unlock()
	switch {
	case isNews:
		u.notice("Could not update "+settings.Name+": "+err.Error(), false)
	case err == nil && before.IsValid() && ip != before:
		u.notice("The internet IP of your home changed to "+ip.String()+". Updated "+settings.Name, true)
	}
}

// isAboutConnection is for what the owner is told anyway, once for all that needs Cloudflare.
func isAboutConnection(err error) bool {
	return errors.Is(err, cloudflare.ErrNotConnected) || errors.Is(err, cloudflare.ErrEnded) || errors.Is(err, cloudflare.ErrPaused)
}
