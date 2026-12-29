// Package dyndns keeps a domain name pointed at the VPS. Home connections change their address now and then,
// and a device that is away from home at that moment has no other way to find the new one.
package dyndns

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	checkEvery = 2 * time.Minute
	// Also when the address is the same: someone may have changed the record.
	refreshEvery = 6 * time.Hour
	callWithin   = 30 * time.Second
)

var (
	ErrBadName  = errors.New("This domain name is not valid. A valid example: vps.example.com")
	ErrBadToken = errors.New("The Cloudflare token is not valid")

	validName  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	validToken = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)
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
	cloud   cloudflare

	busy sync.Mutex // one update at a time

	mu       sync.Mutex
	settings settings
	ip       netip.Addr
	updated  time.Time
	err      error
}

func New(store Store, network Network, notice func(message string, ok bool)) (*Updater, error) {
	u := &Updater{store: store, network: network, notice: notice,
		cloud: cloudflare{api: "https://api.cloudflare.com/client/v4", trace: "https://1.1.1.1/cdn-cgi/trace"}}
	return u, store.DynDNS(&u.settings)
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
	if !validName.MatchString(name) {
		return ErrBadName
	}
	if !validToken.MatchString(next.Token) {
		return ErrBadToken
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

// withName puts name first and takes out ip, which the name replaces.
func withName(endpoints, name string, ip netip.Addr) string {
	list := []string{name}
	for endpoint := range strings.SplitSeq(endpoints, ",") {
		endpoint = strings.TrimSpace(endpoint)
		host, _, err := net.SplitHostPort(endpoint)
		if endpoint == "" || (err == nil && (host == name || host == ip.String())) {
			continue
		}
		list = append(list, endpoint)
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
		err = u.cloud.point(ctx, settings.Token, settings.Name, ip)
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
