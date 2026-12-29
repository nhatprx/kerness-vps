// Package dyndns keeps a domain name pointed at the VPS. Home connections change their address now and then,
// and a device that is away from home at that moment has no other way to find the new one.
package dyndns

import (
	"context"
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
	Name  string `json:"name"` // "" means off
	Token string `json:"token"`
}

// State is what the owner sees. It never contains the token.
type State struct {
	Name     string  `json:"name"`
	HasToken bool    `json:"hasToken"`
	IP       string  `json:"ip"` // "" until the first update
	Error    *string `json:"error"`
}

type Updater struct {
	store   Store
	network Network
	notice  func(message string, ok bool)
	cloud   endpoints

	busy sync.Mutex // one update at a time

	mu       sync.Mutex
	settings settings
	ip       netip.Addr
	updated  time.Time
	err      error
}

func New(store Store, network Network, notice func(message string, ok bool)) (*Updater, error) {
	u := &Updater{store: store, network: network, notice: notice,
		cloud: endpoints{api: cloudflare.API, trace: "https://1.1.1.1/cdn-cgi/trace"}}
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
	u.settings, u.updated, u.err = s, time.Time{}, nil
	return nil
}

func (u *Updater) State() State {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := State{Name: u.settings.Name, HasToken: u.settings.Token != ""}
	if u.ip.IsValid() {
		s.IP = u.ip.String()
	}
	if u.err != nil {
		text := u.err.Error()
		s.Error = &text
	}
	return s
}

// Configure points name at the VPS right away, and saves only when that worked. An empty token keeps the stored one.
// An empty name turns updates off and forgets the token.
func (u *Updater) Configure(ctx context.Context, name, token string) error {
	u.busy.Lock()
	defer u.busy.Unlock()
	next := settings{Name: name, Token: token}
	if name == "" {
		next.Token = ""
		return u.use(next, netip.Addr{})
	}
	if token == "" {
		u.mu.Lock()
		next.Token = u.settings.Token
		u.mu.Unlock()
	}
	if err := cloudflare.Check(name, next.Token); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	ip, err := u.cloud.publicIP(ctx)
	if err != nil {
		return err
	}
	if err := u.cloud.point(ctx, next.Token, name, ip); err != nil {
		return err
	}
	if err := u.network.SetEndpoint(withName(u.network.Endpoint(), name, ip)); err != nil {
		return err
	}
	return u.use(next, ip)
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
	ip, err := u.cloud.publicIP(ctx)
	if err == nil {
		if ip == before && time.Since(updated) < refreshEvery {
			u.mu.Lock()
			u.err = nil
			u.mu.Unlock()
			return
		}
		if err = u.cloud.point(ctx, settings.Token, settings.Name, ip); err != nil {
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
	isNews := err != nil && (u.err == nil || u.err.Error() != err.Error())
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
