// Package domains lets visitors on the internet reach the web apps in projects and the static sites, under the owner's domain names.
// One Cloudflare Tunnel serves all of them: cloudflared calls out to Cloudflare, so no port is open at home.
package domains

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/cloudflare"
	"vps-control/internal/project"
	"vps-control/internal/sites"
)

const (
	checkEvery = 15 * time.Second
	// While all is well there is no need to ask that often.
	restEvery = 2 * time.Minute
	// A first connection takes a while, and a short interruption is not worth a message.
	toleratedFailures = 8
	callWithin        = time.Minute
)

type Store interface {
	Domains(value any) error
	SetDomains(value any) error
}

type Projects interface {
	SetPorts(ctx context.Context, name string, ports []int) error
}

// Connector runs cloudflared.
type Connector interface {
	Start(ctx context.Context, token string) error
	Stop(ctx context.Context) error
}

type Domain struct {
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	Port    int    `json:"port,omitempty"`
	// Storage is true for a name that leads to the S3 server of the VPS, and Site is set for one that leads to a static
	// site. Then there is no project and no port.
	Storage bool   `json:"storage,omitempty"`
	Site    string `json:"site,omitempty"`
}

// socket is where cloudflared finds what the name leads to.
func (d Domain) socket() string {
	switch {
	case d.Storage:
		return project.StorageSocket
	case d.Site != "":
		return sites.Socket(d.Site)
	}
	return project.WebSocket(d.Project, d.Port)
}

type settings struct {
	Token   string   `json:"token"`
	Account string   `json:"account"`
	Tunnel  string   `json:"tunnel"` // "" until the first domain
	Domains []Domain `json:"domains"`
	// Leaving are domains that the owner took away, until that is done everywhere.
	Leaving []Domain `json:"leaving"`
}

// State is what the owner sees. It never contains a token.
type State struct {
	Domains   []Domain `json:"domains"`
	HasToken  bool     `json:"hasToken"`
	Connected bool     `json:"connected"`
	Error     *string  `json:"error"`
}

type Manager struct {
	store     Store
	projects  Projects
	connector Connector
	notice    func(message string, ok bool)
	api       string

	busy sync.Mutex // one change at a time

	mu        sync.Mutex
	settings  settings
	connected bool
	checked   time.Time
	failures  int
	err       error
}

func New(store Store, projects Projects, connector Connector, notice func(message string, ok bool)) (*Manager, error) {
	m := &Manager{store: store, projects: projects, connector: connector, notice: notice, api: cloudflare.API}
	return m, store.Domains(&m.settings)
}

// Reload reads the settings again after they were restored from a backup.
func (m *Manager) Reload() error {
	m.busy.Lock()
	defer m.busy.Unlock()
	var s settings
	if err := m.store.Domains(&s); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings, m.checked, m.failures = s, time.Time{}, 0
	return nil
}

// Reconnect leads the domains of a project to it again, after it was restored from a backup. Those of sites and of
// Storage have no project, so "" stands for them.
func (m *Manager) Reconnect(ctx context.Context, project string) error {
	var failed error
	for _, d := range m.State().Domains {
		if d.Project == project {
			failed = errors.Join(failed, m.Set(ctx, d, ""))
		}
	}
	return failed
}

func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := State{Domains: append([]Domain{}, m.settings.Domains...), HasToken: m.settings.Token != "", Connected: m.connected}
	if m.err != nil {
		text := m.err.Error()
		s.Error = &text
	}
	return s
}

// current returns a copy that can be changed and then saved.
func (m *Manager) current() settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.settings
	s.Domains, s.Leaving = slices.Clone(s.Domains), slices.Clone(s.Leaving)
	return s
}

func (m *Manager) save(s settings) error {
	if err := m.store.SetDomains(s); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings = s
	m.checked, m.failures = time.Time{}, 0 // look again soon
	return nil
}

func (m *Manager) client(s settings) cloudflare.Client {
	return cloudflare.Client{API: m.api, Token: s.Token}
}

func (s settings) path() string {
	return "/accounts/" + url.PathEscape(s.Account) + "/cfd_tunnel/" + url.PathEscape(s.Tunnel)
}

func (s settings) record(name string) cloudflare.Record {
	return cloudflare.Record{Type: "CNAME", Name: name, Content: s.Tunnel + ".cfargotunnel.com", TTL: 1, Proxied: true, Comment: cloudflare.Mark}
}

func (s settings) isOurs(r cloudflare.Record) bool {
	return s.Tunnel != "" && r.Type == "CNAME" && r.Comment == cloudflare.Mark && r.Content == s.Tunnel+".cfargotunnel.com"
}

func (s settings) index(name string) int {
	return slices.IndexFunc(s.Domains, func(d Domain) bool { return d.Name == name })
}

func (s settings) ports(project string) (ports []int) {
	for _, d := range s.Domains {
		if d.Project == project && !slices.Contains(ports, d.Port) {
			ports = append(ports, d.Port)
		}
	}
	return ports
}

// The rights that the token has to have, named as Cloudflare does.
const (
	tunnelRight = "Account, Cloudflare Tunnel, Edit"
	zoneRight   = "Zone, Zone, Read"
	dnsRight    = "Zone, DNS, Edit"
)

// needs explains a refusal in terms of the right that is most likely missing.
func needs(right string, err error) error {
	if cloudflare.IsDenied(err) {
		return fmt.Errorf("Cloudflare did not accept the token. It is wrong, expired, or does not have this permission: %s", right)
	}
	return err
}

func refuse(format string, args ...any) error {
	return project.InputError(fmt.Sprintf(format, args...))
}

// Set leads a domain name to a port of a project or to a site, which has to exist. An empty token keeps the stored one.
func (m *Manager) Set(ctx context.Context, d Domain, token string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	before, next := m.current(), m.current()
	if token != "" {
		next.Token = token
	}
	if err := cloudflare.Check(d.Name, next.Token); err != nil {
		return err
	}
	if !d.Storage && d.Site == "" && (d.Port < 1 || d.Port > 65535) {
		return refuse("The port must be from 1 to 65535")
	}
	at := next.index(d.Name)
	if at >= 0 && (next.Domains[at].Storage != d.Storage || next.Domains[at].Site != d.Site) {
		return refuse("%s is already used here for something else. Remove it there first", d.Name)
	}
	if at >= 0 && next.Domains[at].Project != d.Project {
		// Does not say which one: whoever asks may not know about that project.
		return refuse("%s already leads to another project. Remove it there first", d.Name)
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	zone, record, err := m.look(ctx, next, d.Name)
	if err != nil {
		return err
	}
	if next.Tunnel == "" {
		if err := m.createTunnel(ctx, &next, zone.Account.ID); err != nil {
			return err
		}
		before = m.current()
	} else if zone.Account.ID != next.Account {
		return refuse("%s is in another Cloudflare account than the domains you already use here", zone.Name)
	}

	if at >= 0 {
		next.Domains[at] = d
	} else {
		next.Domains = append(next.Domains, d)
	}
	// If it is leaving another project, the port there still has to be closed.
	next.Leaving = slices.DeleteFunc(next.Leaving, func(l Domain) bool { return l.Name == d.Name && l.Project == d.Project })
	// Saved first, so that nothing is forgotten when the power goes out halfway.
	if err := m.save(next); err != nil {
		return err
	}
	if err = m.publish(ctx, next, d, zone.ID, record); err == nil {
		return nil
	}
	before.Leaving = append(before.Leaving, d)
	if failed := m.save(before); failed != nil {
		return errors.Join(err, failed)
	}
	undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), callWithin)
	defer cancel()
	_ = m.tidy(undo) // Run tries again if this fails
	return err
}

// look finds the zone of a name, and the ID of its record if that was made here. It refuses a name with another use.
func (m *Manager) look(ctx context.Context, s settings, name string) (zone cloudflare.Zone, record string, err error) {
	client := m.client(s)
	if zone, err = client.Zone(ctx, name); err != nil {
		return zone, "", needs(zoneRight, err)
	}
	if zone.Status != "active" {
		return zone, "", refuse("%s is not active at Cloudflare yet. Finish the steps that Cloudflare shows for it first", zone.Name)
	}
	// Cloudflare's free certificate covers no more than this. Visitors of other names would only see a security error.
	if _, parent, _ := strings.Cut(name, "."); name != zone.Name && parent != zone.Name {
		return zone, "", refuse("Free HTTPS from Cloudflare only works for %s and names like shop.%s", zone.Name, zone.Name)
	}
	records, err := client.Records(ctx, zone.ID, name)
	if err != nil {
		return zone, "", needs(dnsRight, err)
	}
	for _, r := range records {
		switch {
		case s.isOurs(r):
			record = r.ID
		case r.Type != "MX" && r.Type != "TXT" && r.Type != "CAA": // these go together with a website
			return zone, "", refuse("%s is already used for something else at Cloudflare. Choose another name", name)
		}
	}
	return zone, record, nil
}

func (m *Manager) createTunnel(ctx context.Context, s *settings, account string) error {
	suffix := make([]byte, 4)
	rand.Read(suffix)
	var made struct {
		ID string `json:"id"`
	}
	err := m.client(*s).Call(ctx, http.MethodPost, "/accounts/"+url.PathEscape(account)+"/cfd_tunnel",
		map[string]string{"name": "vps-control-" + hex.EncodeToString(suffix), "config_src": "cloudflare"}, &made)
	if err != nil {
		return needs(tunnelRight, err)
	}
	if made.ID == "" {
		return errors.New("Cloudflare did not say which tunnel it made")
	}
	s.Account, s.Tunnel = account, made.ID
	return m.save(*s)
}

// publish goes from the inside out: visitors only find the name when all the rest is ready.
func (m *Manager) publish(ctx context.Context, s settings, d Domain, zone, record string) error {
	if err := m.setPorts(ctx, s, d); err != nil {
		return err
	}
	if err := m.route(ctx, s); err != nil {
		return err
	}
	var token string
	if err := m.client(s).Call(ctx, http.MethodGet, s.path()+"/token", nil, &token); err != nil {
		return needs(tunnelRight, err)
	}
	if err := m.connector.Start(ctx, token); err != nil {
		return err
	}
	return needs(dnsRight, m.client(s).Put(ctx, zone, record, s.record(d.Name)))
}

// setPorts opens the ports of the project that a name leads to. Storage and the sites always have their sockets.
func (m *Manager) setPorts(ctx context.Context, s settings, d Domain) error {
	if d.Storage || d.Site != "" {
		return nil
	}
	return m.projects.SetPorts(ctx, d.Project, s.ports(d.Project))
}

var errNoTunnel = errors.New("The tunnel of this VPS was deleted at Cloudflare. Remove all domains here, disconnect Cloudflare, then add them again")

type rule struct {
	Hostname string `json:"hostname,omitempty"`
	Service  string `json:"service"`
}

// route tells Cloudflare, and through it cloudflared, where each name leads.
func (m *Manager) route(ctx context.Context, s settings) error {
	rules := []rule{}
	for _, d := range s.Domains {
		rules = append(rules, rule{d.Name, "unix:" + d.socket()})
	}
	rules = append(rules, rule{Service: "http_status:404"})
	body := map[string]any{"config": map[string]any{"ingress": rules}}
	err := m.client(s).Call(ctx, http.MethodPut, s.path()+"/configurations", body, nil)
	if cloudflare.IsMissing(err) {
		return errNoTunnel
	}
	return needs(tunnelRight, err)
}

// Remove takes a domain of a project off the internet.
func (m *Manager) Remove(ctx context.Context, project, name string) error {
	return m.remove(ctx, name, "project", func(d Domain) bool { return d.Site == "" && d.Project == project && d.Name == name })
}

// RemoveOfSite takes a domain of a site off the internet.
func (m *Manager) RemoveOfSite(ctx context.Context, site, name string) error {
	return m.remove(ctx, name, "site", func(d Domain) bool { return d.Site == site && d.Name == name })
}

func (m *Manager) remove(ctx context.Context, name, kind string, isIt func(Domain) bool) error {
	if !slices.ContainsFunc(m.current().Domains, isIt) {
		return refuse("%s does not lead to this %s", name, kind)
	}
	return m.leave(ctx, isIt)
}

// RemoveProject is for a project that was deleted.
func (m *Manager) RemoveProject(ctx context.Context, project string) error {
	return m.leave(ctx, func(d Domain) bool { return d.Site == "" && d.Project == project })
}

// RemoveSite is for a site that was deleted.
func (m *Manager) RemoveSite(ctx context.Context, site string) error {
	return m.leave(ctx, func(d Domain) bool { return d.Site == site })
}

func (m *Manager) leave(ctx context.Context, isLeaving func(Domain) bool) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	next := m.current()
	if !slices.ContainsFunc(next.Domains, isLeaving) {
		return nil
	}
	for _, d := range next.Domains {
		if isLeaving(d) {
			next.Leaving = append(next.Leaving, d)
		}
	}
	next.Domains = slices.DeleteFunc(next.Domains, isLeaving)
	if err := m.save(next); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	if err := m.tidy(ctx); err != nil {
		return fmt.Errorf("The domain is not fully removed yet. The VPS will keep trying: %w", err)
	}
	return nil
}

// tidy finishes taking away the domains that are leaving. Closing the port comes first, because that works without
// internet.
func (m *Manager) tidy(ctx context.Context) error {
	s := m.current()
	if len(s.Leaving) == 0 {
		return nil
	}
	var first error
	keep := func(err error) {
		if first == nil {
			first = err
		}
	}
	for _, d := range s.Leaving {
		if err := m.setPorts(ctx, s, d); !errors.Is(err, project.ErrMissing) {
			keep(err)
		}
	}
	if err := m.route(ctx, s); !errors.Is(err, errNoTunnel) || len(s.Domains) > 0 { // without domains, nobody needs the tunnel
		keep(err)
	}
	for _, d := range s.Leaving {
		if s.index(d.Name) < 0 {
			keep(m.deleteRecord(ctx, s, d.Name))
		}
	}
	if first != nil {
		return first
	}
	s.Leaving = nil
	return m.save(s)
}

func (m *Manager) deleteRecord(ctx context.Context, s settings, name string) error {
	client := m.client(s)
	zone, err := client.Zone(ctx, name)
	if errors.Is(err, cloudflare.ErrNoZone) { // trying again would never help, and what is left leads nowhere
		m.notice("The token cannot see the domain of "+name+" any more. If its DNS record is still at Cloudflare, delete it there", false)
		return nil
	}
	if err != nil {
		return needs(zoneRight, err)
	}
	records, err := client.Records(ctx, zone.ID, name)
	if err != nil {
		return needs(dnsRight, err)
	}
	for _, r := range records {
		if s.isOurs(r) {
			if err := client.Delete(ctx, zone.ID, r.ID); err != nil && !cloudflare.IsMissing(err) {
				return needs(dnsRight, err)
			}
		}
	}
	return nil
}

// Disconnect ends the use of Cloudflare: it stops cloudflared, deletes the tunnel and forgets the token.
func (m *Manager) Disconnect(ctx context.Context) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	s := m.current()
	if len(s.Domains) > 0 {
		return refuse("Remove all domains first")
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	left := m.tidy(ctx)
	if s.Tunnel != "" {
		if err := m.connector.Stop(ctx); err != nil {
			return err
		}
		// Cloudflare does not delete a tunnel while it still remembers a connection.
		_ = m.client(s).Call(ctx, http.MethodDelete, s.path()+"/connections", nil, nil)
		if err := m.client(s).Call(ctx, http.MethodDelete, s.path(), nil, nil); err != nil && !cloudflare.IsMissing(err) && left == nil {
			left = err
		}
	}
	if err := m.save(settings{}); err != nil {
		return err
	}
	m.mu.Lock()
	m.connected, m.err = false, nil
	m.mu.Unlock()
	if left != nil { // a token that no longer works must not keep the owner from leaving
		return fmt.Errorf("Disconnected, but something is left at Cloudflare. Delete the tunnel and the DNS records named vps-control there yourself: %w", left)
	}
	return nil
}

// Run watches the connection, and finishes what could not be done at once, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		m.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (m *Manager) check(ctx context.Context) {
	m.busy.Lock()
	defer m.busy.Unlock()
	m.mu.Lock()
	s, isResting := m.settings, m.connected && time.Since(m.checked) < restEvery
	m.mu.Unlock()
	if s.Tunnel == "" || isResting {
		return
	}
	stopping := ctx
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	err := m.tidy(ctx)
	connected := false
	if len(s.Domains) > 0 {
		var tunnel struct {
			Status string `json:"status"`
		}
		failed := needs(tunnelRight, m.client(s).Call(ctx, http.MethodGet, s.path(), nil, &tunnel))
		connected = tunnel.Status == "healthy" || tunnel.Status == "degraded"
		if failed == nil && !connected {
			failed = errors.New("The VPS has no connection to Cloudflare, so the domains do not work. See the log of " + unit + " on the Services page")
		}
		if err == nil {
			err = failed
		}
	}
	if stopping.Err() != nil {
		return
	}
	m.mu.Lock()
	wasFailing := m.err != nil
	m.connected, m.checked = connected, time.Now()
	if err == nil {
		m.failures, m.err = 0, nil
	} else if m.failures++; wasFailing || m.failures >= toleratedFailures {
		m.err = err
	}
	isFailing := m.err != nil
	m.mu.Unlock()
	switch {
	case isFailing && !wasFailing:
		m.notice("Domains: "+err.Error(), false)
	case wasFailing && connected && !isFailing:
		m.notice("Domains work again", true)
	}
}
