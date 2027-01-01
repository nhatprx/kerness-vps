// Package domains lets visitors on the internet reach the web apps in projects, the static sites and more, under the owner's domain names.
// One Cloudflare Tunnel serves all of them: cloudflared calls out to Cloudflare, so no port is open at home.
package domains

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/cloudflare"
	"vps-control/internal/project"
	"vps-control/internal/siteserver"
	"vps-control/internal/traffic"
)

const (
	checkEvery = 15 * time.Second
	// While all is well there is no need to ask that often.
	restEvery = 2 * time.Minute
	// A first connection takes a while, and a short interruption is not worth a message.
	toleratedFailures = 8
	callWithin        = time.Minute
	stepWithin        = 20 * time.Second // where many steps follow each other, so that one does not take the time of all
	// Repairing asks a lot, and Cloudflare counts how often it is asked.
	repairAgain = 2 * time.Minute

	// PoolSocket is where Agent Pool answers other computers. Everybody on the VPS can open it, and it wants a key.
	PoolSocket = "/run/vps-control-pool/share.sock"
)

// Cloud is the connection to the owner's Cloudflare account.
type Cloud interface {
	Client(ctx context.Context) (cloudflare.Client, error)
}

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
	// OpenDoors makes sure that what runs can reach the sockets of the doors.
	OpenDoors(ctx context.Context) error
}

type Domain struct {
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	Port    int    `json:"port,omitempty"`
	// Storage is true for a name that leads to the S3 server of the VPS, Site is set for one that leads to a static site,
	// and Pool is true for one that leads to Agent Pool. Door is set for one that leads to the dashboard, see doors.go. Then
	// there is no project and no port. Function is set for one that leads to a function, and is never together with the others.
	Storage  bool   `json:"storage,omitempty"`
	Site     string `json:"site,omitempty"`
	Pool     bool   `json:"pool,omitempty"`
	Door     string `json:"door,omitempty"`
	Function string `json:"function,omitempty"`
	// Automatic is set for a name that was not typed, see automatic.go.
	Automatic Automatic `json:"automatic,omitempty"`
}

// target is what the name leads to. Only a comparison of all of it keeps the names of one thing apart from those of
// another, such as a site and a project that are both called shop.
func (d Domain) target() Domain {
	d.Name, d.Port, d.Automatic = "", 0, ""
	return d
}

func (d Domain) kind() string {
	switch {
	case d.Storage:
		return "Storage"
	case d.Pool:
		return "Agent Pool"
	case d.Door != "":
		return "the dashboard"
	}
	return "this instance"
}

// socket is where cloudflared finds what the name leads to. With isCounted, visitors of a project or a function come through the proxy that
// counts them.
func (d Domain) socket(isCounted bool) string {
	switch {
	case d.Storage:
		return project.StorageSocket
	case d.Pool:
		return PoolSocket
	case d.Door != "":
		return DoorSocket(d.Door)
	case d.Site != "":
		return siteserver.Socket(d.Site)
	}
	name, port := d.door()
	if isCounted {
		return traffic.Socket(name, port)
	}
	return project.WebSocket(name, port)
}

// door is what Incus opens for a project or a function, or "".
func (d Domain) door() (name string, port int) {
	if d.Function != "" {
		return d.Function, project.FunctionPort
	}
	return d.Project, d.Port
}

// hasDoor is false for what always has its socket.
func (d Domain) hasDoor() bool { return d.Project != "" || d.Function != "" }

type settings struct {
	Account string   `json:"account"`
	Tunnel  string   `json:"tunnel"` // "" until the first domain
	Name    string   `json:"name"`   // of the tunnel. Known before it is made, so that it is found again when the answer got lost
	Domains []Domain `json:"domains"`
	// Leaving are domains that the owner took away, until that is done everywhere.
	Leaving []Domain `json:"leaving"`
	// Repair is true while Cloudflare may have something else than what is here.
	Repair bool `json:"repair,omitempty"`
	// Old are the tunnels of before. Records that lead there are still ours, until all of them are changed or deleted.
	Old []oldTunnel `json:"old,omitempty"`
	// Base is the main domain, or "". Labels are the first parts of the names of the doors, by door.
	Base   string            `json:"base,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
	// Counted is what Cloudflare has now, see counting.go.
	Counted bool `json:"counted,omitempty"`
	// Kept has the first part of an automatic name that is not the usual one, in Name, see keepLabels.
	Kept []Domain `json:"kept,omitempty"`
	// Fresh are the names that have not answered to visitors yet, see fresh.go.
	Fresh map[string]fresh `json:"fresh,omitempty"`
}

type oldTunnel struct {
	Account string `json:"account"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	IsGone  bool   `json:"gone,omitempty"` // when Cloudflare does not have it any more
}

func (t oldTunnel) path() string {
	return "/accounts/" + url.PathEscape(t.Account) + "/cfd_tunnel/" + url.PathEscape(t.ID)
}

// State is what the owner sees. It never contains a token.
type State struct {
	Domains   []Domain `json:"domains"`
	Connected bool     `json:"connected"`
	Error     *string  `json:"error"`
	// Progress has the names that are not known to work yet.
	Progress map[string]Progress `json:"-"`
}

type Manager struct {
	// Names are those of all projects, sites and functions. Each is kept for its own address.
	Names func(ctx context.Context) ([]string, error)
	// Functions opens the doors of functions. It is set before Run.
	Functions Projects

	store     Store
	cloud     Cloud
	projects  Projects
	connector Connector
	notice    func(message string, ok bool)
	counting  counting

	wake  chan struct{} // for Run, when there is something to do now
	doors sync.Mutex    // one change of the main domain at a time; taken before busy
	busy  sync.Mutex    // one change at a time

	mu        sync.Mutex
	settings  settings
	connected bool
	checked   time.Time
	failures  int
	err       error
	isWanted  bool      // to repair, by the owner
	repairAt  time.Time // not before, after it has failed
	repairErr error     // why it has failed
	seen      map[string]sight

	ask func(ctx context.Context, zone, name string) (answer, string) // whether a name works; the tests replace it
}

func New(store Store, cloud Cloud, projects Projects, connector Connector, notice func(message string, ok bool)) (*Manager, error) {
	m := &Manager{store: store, cloud: cloud, projects: projects, connector: connector, notice: notice, wake: make(chan struct{}, 1), seen: map[string]sight{}, ask: internet.ask}
	err := store.Domains(&m.settings)
	m.settings.closeUnknown()
	m.settings.keepLabels()
	return m, err
}

// Reload reads the settings again after they were restored from a backup. Cloudflare may have something else by now, or
// may not be connected yet, so Run repairs it as soon as it can. What the backup does not know is taken off the internet:
// nobody could see or remove it any more.
func (m *Manager) Reload() error {
	m.busy.Lock()
	defer m.busy.Unlock()
	now := m.current()
	var s settings
	if err := m.store.Domains(&s); err != nil {
		return err
	}
	s.closeUnknown()
	s.keepLabels()
	var names []string
	for _, d := range append(now.Domains, now.Leaving...) {
		if slices.Contains(s.Domains, d) || slices.Contains(s.Leaving, d) {
			continue
		}
		s.Leaving = append(s.Leaving, d)
		if s.index(d.Name) < 0 && now.index(d.Name) >= 0 {
			names = append(names, d.Name)
		}
	}
	for _, t := range now.Old {
		s.remember(t)
	}
	s.remember(oldTunnel{Account: now.Account, ID: now.Tunnel, Name: now.Name})
	defer m.hurry()
	if err := m.wantRepair(s); err != nil {
		return err
	}
	if len(names) > 0 {
		m.notice("The backup does not have these domains, so the VPS takes them off the internet: "+strings.Join(names, ", "), true)
	}
	if now.Tunnel == "" || now.Tunnel == s.Tunnel {
		return nil
	}
	// Right now, because the connection to Cloudflare may have ended, and then all else waits.
	ctx, cancel := context.WithTimeout(context.Background(), stepWithin)
	defer cancel()
	if err := m.connector.Stop(ctx); err != nil {
		m.notice(stillRuns, false)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.connected, m.err = false, nil
	return nil
}

const stillRuns = "The tunnel program is still running. Stop " + unit + " on the Services page"

// Reconnect leads the domains of a project to it again, after it was restored from a backup. Those of all else
// have no project, so "" stands for them. What Cloudflare needs for it goes on in the background.
func (m *Manager) Reconnect(ctx context.Context, project string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	s := m.current()
	if !slices.ContainsFunc(s.Domains, func(d Domain) bool { return d.Project == project }) {
		return nil
	}
	defer m.hurry()
	if err := m.wantRepair(s); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	return m.setPorts(ctx, s, Domain{Project: project})
}

// Repair makes Cloudflare fit to what is here again, in the background. It deletes nothing there.
func (m *Manager) Repair(ctx context.Context) error {
	if _, err := m.cloud.Client(ctx); err != nil {
		return err
	}
	m.mu.Lock() // not busy, because nobody shall wait for a repair that is under way
	m.isWanted = true
	m.mu.Unlock()
	m.hurry()
	return nil
}

// hurry has Run look now.
func (m *Manager) hurry() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// wantRepair saves the settings, and that Cloudflare has to be made fit to them.
func (m *Manager) wantRepair(s settings) error {
	s.Repair = s.Tunnel != "" || len(s.Domains) > 0
	err := m.save(s)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.repairAt, m.repairErr = time.Time{}, nil
	return err
}

// Accepts says why another connection to Cloudflare does not fit, or nil. The tunnel stays in the account where it was made.
func (m *Manager) Accepts(ctx context.Context, client cloudflare.Client, zones []cloudflare.Zone) error {
	s := m.current()
	names := append(s.Domains, s.Leaving...) // what is leaving can only be deleted in its own account
	if len(names) == 0 || s.Account == "" || slices.ContainsFunc(zones, func(z cloudflare.Zone) bool { return z.Account.ID == s.Account }) {
		return nil
	}
	if s.Tunnel != "" {
		if _, err := client.Tunnel(ctx, s.Account, s.Tunnel); !cloudflare.IsMissing(err) && !cloudflare.IsDenied(err) {
			return err
		}
	}
	return refuse("Choose the Cloudflare account that has %s, or disconnect first", names[0].Name)
}

func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := State{Domains: append([]Domain{}, m.settings.Domains...), Connected: m.connected, Progress: m.progress(time.Now())}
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
	s.Domains, s.Leaving, s.Old = slices.Clone(s.Domains), slices.Clone(s.Leaving), slices.Clone(s.Old)
	s.Kept, s.Fresh = slices.Clone(s.Kept), maps.Clone(s.Fresh)
	return s
}

// remember keeps a tunnel of before, until nothing is left of it.
func (s *settings) remember(t oldTunnel) {
	if t.ID != "" && t.ID != s.Tunnel && !s.isOld(t.ID) {
		s.Old = append(s.Old, t)
	}
}

func (s settings) isOld(tunnel string) bool {
	return slices.ContainsFunc(s.Old, func(t oldTunnel) bool { return t.ID == tunnel })
}

func (m *Manager) save(s settings) error {
	m.mu.Lock()
	s.Counted = m.settings.Counted // only route changes it
	m.mu.Unlock()
	return m.keep(s)
}

func (m *Manager) keep(s settings) error {
	s.Fresh = maps.Clone(s.Fresh) // whoever saves may go on changing theirs
	maps.DeleteFunc(s.Fresh, func(name string, _ fresh) bool { return s.index(name) < 0 })
	if err := m.store.SetDomains(s); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings = s
	m.checked, m.failures = time.Time{}, 0 // look again soon
	return nil
}

func (s settings) path() string {
	return "/accounts/" + url.PathEscape(s.Account) + "/cfd_tunnel/" + url.PathEscape(s.Tunnel)
}

const tunnelHost = ".cfargotunnel.com"

func (s settings) record(name string) cloudflare.Record {
	return cloudflare.Record{Type: "CNAME", Name: name, Content: s.Tunnel + tunnelHost, TTL: 1, Proxied: true, Comment: cloudflare.Mark}
}

// isOurs tells whether this VPS made a record: the mark is the same everywhere, but nobody else has our tunnel.
func (s settings) isOurs(r cloudflare.Record) bool {
	tunnel := strings.TrimSuffix(r.Content, tunnelHost)
	return isMarked(r) && tunnel != "" && (tunnel == s.Tunnel || s.isOld(tunnel))
}

func isMarked(r cloudflare.Record) bool {
	return r.Type == "CNAME" && r.Comment == cloudflare.Mark && strings.HasSuffix(r.Content, tunnelHost)
}

func (s settings) index(name string) int {
	return slices.IndexFunc(s.Domains, func(d Domain) bool { return d.Name == name })
}

func (s settings) ports(of Domain) (ports []int) {
	for _, d := range s.Domains {
		if _, port := d.door(); d.target() == of.target() && !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	return ports
}

func refuse(format string, args ...any) error {
	return project.InputError(fmt.Sprintf(format, args...))
}

// Set leads a domain name to a port of a project or to something else, which has to exist. takeOver is the owner's word
// that a name of another VPS shall lead here from now on.
func (m *Manager) Set(ctx context.Context, d Domain, takeOver bool) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	return m.set(ctx, d, takeOver)
}

// set needs busy.
func (m *Manager) set(ctx context.Context, d Domain, takeOver bool) error {
	before, next := m.current(), m.current()
	if err := cloudflare.CheckName(d.Name); err != nil {
		return err
	}
	if d.target() == (Domain{}) || d.Project != "" && (d.Port < 1 || d.Port > 65535) {
		return refuse("The port must be from 1 to 65535")
	}
	at := next.index(d.Name)
	if at >= 0 && next.Domains[at].target() != d.target() {
		if next.Domains[at].Project != "" && d.Project != "" {
			// Does not say which one: whoever asks may not know about that project.
			return refuse("%s already leads to another instance. Remove it there first", d.Name)
		}
		return refuse("%s is already used here for something else. Remove it there first", d.Name)
	}
	if other := slices.IndexFunc(next.Domains, func(o Domain) bool { return o.Pool }); d.Pool && at < 0 && other >= 0 {
		return refuse("Agent Pool already has the name %s. Remove it first", next.Domains[other].Name)
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	client, err := m.cloud.Client(ctx)
	if err != nil {
		return err
	}
	zone, err := findZone(ctx, client, d.Name)
	if err != nil {
		return err
	}
	if _, err := next.find(ctx, client, zone.ID, d.Name, takeOver); err != nil {
		return err
	}
	isElsewhere := next.Tunnel != "" && zone.Account.ID != next.Account
	if isElsewhere && len(next.Domains) > 0 {
		return refuse("%s is in another Cloudflare account than the domains you already use here", zone.Name)
	}
	if len(next.Domains) == 0 && !isElsewhere {
		if err := m.findTunnel(ctx, client, &next); err != nil {
			return err
		}
	}
	if next.Tunnel == "" || isElsewhere {
		if err := m.createTunnel(ctx, client, &next, zone.Account.ID); err != nil {
			return err
		}
		before = m.current()
	}

	if at >= 0 {
		next.Domains[at] = d
	} else {
		next.Domains = append(next.Domains, d)
		next.follow(d, zone.Name)
	}
	// If it is leaving another project, the port there still has to be closed.
	next.Leaving = slices.DeleteFunc(next.Leaving, func(l Domain) bool { return l.Name == d.Name && l.target() == d.target() })
	// Saved first, so that nothing is forgotten when the power goes out halfway.
	if err := m.save(next); err != nil {
		return err
	}
	if err = m.publish(ctx, client, next, d, zone.ID, takeOver); err == nil {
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

// findZone finds the domain at Cloudflare that a name belongs to, and refuses one that would not work.
func findZone(ctx context.Context, client cloudflare.Client, name string) (cloudflare.Zone, error) {
	zone, err := client.Zone(ctx, name)
	if err != nil {
		return zone, cloudflare.Lacks(cloudflare.ZoneRight, err)
	}
	if zone.Status != "active" {
		return zone, refuse("%s is not active at Cloudflare yet. Finish the steps that Cloudflare shows for it first", zone.Name)
	}
	// Cloudflare's free certificate covers no more than this. Visitors of other names would only see a security error.
	if _, parent, _ := strings.Cut(name, "."); name != zone.Name && parent != zone.Name {
		return zone, refuse("Free HTTPS from Cloudflare only works for %s and names like shop.%s", zone.Name, zone.Name)
	}
	return zone, nil
}

// find looks for the record of a name that may be replaced: the one that was made here, or with takeOver one that some
// other Kerness made. Without an ID there is none, so a new one can be made. It refuses a name with another use.
func (s settings) find(ctx context.Context, client cloudflare.Client, zone, name string, takeOver bool) (cloudflare.Record, error) {
	found, err := client.Records(ctx, zone, name)
	if err != nil {
		return cloudflare.Record{}, cloudflare.Lacks(cloudflare.DNSRight, err)
	}
	found = slices.DeleteFunc(found, func(r cloudflare.Record) bool { return r.Type == "MX" || r.Type == "TXT" || r.Type == "CAA" }) // these go together with a website
	switch {
	case len(found) == 0:
		return cloudflare.Record{}, nil
	case len(found) > 1 || !isMarked(found[0]):
		return cloudflare.Record{}, refuse("%s is already used for something else at Cloudflare. Choose another name", name)
	case !s.isOurs(found[0]) && !takeOver:
		return cloudflare.Record{}, cloudflare.OtherVPSError(name)
	}
	return found[0], nil
}

// createTunnel makes a tunnel, or finds the one that it has made when it was cut off. The one of now becomes an old one.
func (m *Manager) createTunnel(ctx context.Context, client cloudflare.Client, s *settings, account string) error {
	tunnels := "/accounts/" + url.PathEscape(account) + "/cfd_tunnel"
	var made cloudflare.Tunnel
	if s.Name == "" {
		suffix := make([]byte, 4)
		rand.Read(suffix)
		s.Name = "vps-control-" + hex.EncodeToString(suffix)
		if err := m.save(*s); err != nil {
			return err
		}
	} else {
		var found []cloudflare.Tunnel
		if err := client.Call(ctx, http.MethodGet, tunnels+"?is_deleted=false&name="+url.QueryEscape(s.Name), nil, &found); err != nil {
			return cloudflare.Lacks(cloudflare.TunnelRight, err)
		}
		for _, t := range found {
			isGone := slices.ContainsFunc(s.Old, func(old oldTunnel) bool { return old.ID == t.ID && old.IsGone })
			if t.Name == s.Name && t.ID != s.Tunnel && !isGone && (t.DeletedAt == nil || *t.DeletedAt == "") {
				made = t
			}
		}
	}
	if made.ID == "" {
		if err := client.Call(ctx, http.MethodPost, tunnels, map[string]string{"name": s.Name, "config_src": "cloudflare"}, &made); err != nil {
			return cloudflare.Lacks(cloudflare.TunnelRight, err)
		}
	}
	if made.ID == "" {
		return errors.New("Cloudflare did not say which tunnel it made")
	}
	before := oldTunnel{Account: s.Account, ID: s.Tunnel, Name: s.Name}
	s.Account, s.Tunnel = account, made.ID
	s.remember(before)
	s.Old = slices.DeleteFunc(s.Old, func(t oldTunnel) bool { return t.ID == made.ID }) // after a restore, it may be found there
	return m.save(*s)
}

// publish goes from the inside out: visitors only find the name when all the rest is ready.
func (m *Manager) publish(ctx context.Context, client cloudflare.Client, s settings, d Domain, zone string, takeOver bool) error {
	if err := m.setPorts(ctx, s, d); err != nil {
		return err
	}
	if err := m.connect(ctx, client, s); err != nil {
		return err
	}
	// The rest took a while, and what is there now may be from somebody else.
	return m.putRecord(ctx, client, s, zone, d.Name, takeOver)
}

// connect starts cloudflared, which gets to know where each name leads.
func (m *Manager) connect(ctx context.Context, client cloudflare.Client, s settings) error {
	if err := m.route(ctx, client, s); err != nil {
		return err
	}
	var token string
	if err := client.Call(ctx, http.MethodGet, s.path()+"/token", nil, &token); err != nil {
		return cloudflare.Lacks(cloudflare.TunnelRight, err)
	}
	if err := m.connector.Start(ctx, token); err != nil {
		return err
	}
	if slices.ContainsFunc(s.Domains, func(d Domain) bool { return d.Door != "" }) {
		return m.connector.OpenDoors(ctx)
	}
	return nil
}

func (m *Manager) putRecord(ctx context.Context, client cloudflare.Client, s settings, zone, name string, takeOver bool) error {
	now, err := s.find(ctx, client, zone, name, takeOver)
	if err != nil {
		return err
	}
	id := now.ID
	if now.ID = ""; now == s.record(name) {
		return nil
	}
	return cloudflare.Lacks(cloudflare.DNSRight, client.Put(ctx, zone, id, s.record(name)))
}

// setPorts opens the ports of the project or the function that a name leads to, and closes those without a name.
func (m *Manager) setPorts(ctx context.Context, s settings, d Domain) error {
	if !d.hasDoor() {
		return nil
	}
	opener := m.projects
	if d.Function != "" {
		opener = m.Functions
	}
	if opener == nil {
		return project.ErrMissing
	}
	name, _ := d.door()
	if err := opener.SetPorts(ctx, name, s.ports(d)); err != nil {
		return err
	}
	m.awaitProxy(ctx, name, s.ports(d))
	return nil
}

var errNoTunnel = errors.New("The tunnel of this VPS was deleted at Cloudflare. Press Repair on the page Cloudflare")

type rule struct {
	Hostname string `json:"hostname,omitempty"`
	Service  string `json:"service"`
}

// route tells Cloudflare, and through it cloudflared, where each name leads.
func (m *Manager) route(ctx context.Context, client cloudflare.Client, s settings) error {
	rules, isCounted := []rule{}, m.counting.isOn()
	for _, d := range s.Domains {
		rules = append(rules, rule{d.Name, "unix:" + d.socket(isCounted)})
	}
	rules = append(rules, rule{Service: "http_status:404"})
	body := map[string]any{"config": map[string]any{"ingress": rules}}
	err := client.Call(ctx, http.MethodPut, s.path()+"/configurations", body, nil)
	if cloudflare.IsMissing(err) {
		return errNoTunnel
	}
	if err != nil {
		return cloudflare.Lacks(cloudflare.TunnelRight, err)
	}
	return m.setCounted(isCounted)
}

// Remove takes a name off the internet. The rest of d says what it has to lead to, except for the port.
func (m *Manager) Remove(ctx context.Context, d Domain) error {
	isIt := func(o Domain) bool { return o.Name == d.Name && o.target() == d.target() }
	if !slices.ContainsFunc(m.current().Domains, isIt) {
		return refuse("%s does not lead to %s", d.Name, d.kind())
	}
	return m.leave(ctx, isIt)
}

// RemoveAll is for something that was deleted, such as a project: Domain{Project: "shop"} stands for all of its names.
func (m *Manager) RemoveAll(ctx context.Context, of Domain) error {
	if err := m.forgetKept(of); err != nil {
		return err
	}
	return m.leave(ctx, func(d Domain) bool { return d.target() == of.target() })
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
	if len(s.Leaving) == 0 && len(s.Old) == 0 {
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
	if len(s.Old) > 0 && len(s.Domains) == 0 { // it may still be connected to one of them
		keep(m.connector.Stop(ctx))
	}
	if s.Tunnel == "" && len(s.Old) == 0 { // after disconnecting, only a port can be left
		if first == nil {
			s.Leaving = nil
			first = m.save(s)
		}
		return first
	}
	client, err := m.cloud.Client(ctx)
	if err != nil {
		return cmp.Or(first, err)
	}
	if s.Tunnel != "" && len(s.Leaving) > 0 {
		// Without domains nobody needs the tunnel, so it may be deleted, or in an account that is not connected.
		if err := m.route(ctx, client, s); len(s.Domains) > 0 || !errors.Is(err, errNoTunnel) && !errors.As(err, new(cloudflare.InputError)) {
			keep(err)
		}
	}
	for _, d := range s.Leaving {
		if s.index(d.Name) < 0 {
			keep(m.deleteRecord(ctx, client, s, d.Name))
		}
	}
	if first != nil {
		return first
	}
	left := s.Old
	if !s.Repair { // it needs to know them, and may even take one of them again
		left, err = m.deleteOld(ctx, client, s.Old)
	}
	if len(s.Leaving) > 0 || len(left) < len(s.Old) { // saving has Run look again soon, so only when there is news
		s.Leaving, s.Old = nil, left
		return cmp.Or(m.save(s), err)
	}
	return err
}

// deleteOld removes the tunnels of before from Cloudflare. left are those that need another try.
func (m *Manager) deleteOld(ctx context.Context, client cloudflare.Client, old []oldTunnel) (left []oldTunnel, first error) {
	for _, t := range old {
		if t.IsGone {
			continue
		}
		zones, err := client.Zones(ctx)
		if err != nil {
			err = cloudflare.Lacks(cloudflare.ZoneRight, err)
		} else if err = deleteTunnel(ctx, client, zones, t); errors.Is(err, errOtherAccount) { // trying again would never help
			m.notice("The tunnel "+t.Name+" may still be in the Cloudflare account that was connected before. It leads nowhere. Delete it there", true)
			continue
		}
		if err != nil {
			left, first = append(left, t), cmp.Or(first, err)
		}
	}
	return left, first
}

var errOtherAccount = errors.New("The tunnel is in a Cloudflare account that is not connected")

// deleteTunnel also succeeds when it was deleted before. zones show which accounts are connected.
func deleteTunnel(ctx context.Context, client cloudflare.Client, zones []cloudflare.Zone, t oldTunnel) error {
	// Cloudflare does not delete a tunnel while it still remembers a connection.
	_ = client.Call(ctx, http.MethodDelete, t.path()+"/connections", nil, nil)
	err := client.Call(ctx, http.MethodDelete, t.path(), nil, nil)
	if err == nil {
		return nil
	}
	if !cloudflare.IsMissing(err) && !cloudflare.IsDenied(err) { // perhaps only the answer got lost
		if _, now := client.Tunnel(ctx, t.Account, t.ID); !cloudflare.IsMissing(now) {
			return err
		}
		return nil
	}
	if !slices.ContainsFunc(zones, func(z cloudflare.Zone) bool { return z.Account.ID == t.Account }) {
		return errOtherAccount
	}
	if cloudflare.IsMissing(err) {
		return nil
	}
	return cloudflare.Lacks(cloudflare.TunnelRight, err)
}

func (m *Manager) deleteRecord(ctx context.Context, client cloudflare.Client, s settings, name string) error {
	zone, err := client.Zone(ctx, name)
	if errors.Is(err, cloudflare.ErrNoZone) { // trying again would never help, and what is left leads nowhere
		m.notice("The Cloudflare account that is connected does not have the domain of "+name+" any more. If its DNS record is still there, delete it at Cloudflare", false)
		return nil
	}
	if err != nil {
		return cloudflare.Lacks(cloudflare.ZoneRight, err)
	}
	records, err := client.Records(ctx, zone.ID, name)
	if err != nil {
		return cloudflare.Lacks(cloudflare.DNSRight, err)
	}
	for _, r := range records {
		if s.isOurs(r) {
			if err := client.Delete(ctx, zone.ID, r.ID); err != nil && !cloudflare.IsMissing(err) {
				return cloudflare.Lacks(cloudflare.DNSRight, err)
			}
		}
	}
	return nil
}

// repair makes Cloudflare fit to what is here. It can be cut off anywhere, and does all of it again then. What somebody
// else has made meanwhile stays, and the owner is told.
func (m *Manager) repair(ctx context.Context) error {
	s := m.current()
	client, err := m.cloud.Client(ctx)
	if err != nil {
		return err
	}
	step := func(do func(ctx context.Context) error) error {
		ctx, cancel := context.WithTimeout(ctx, stepWithin)
		defer cancel()
		return do(ctx)
	}
	if err := step(func(ctx context.Context) error { return m.findTunnel(ctx, client, &s) }); err != nil {
		return err
	}
	var first error
	keep := func(err error) {
		if first == nil {
			first = err
		}
	}
	var tell []func() // at the end, and not each time that this is cut off
	var opened []Domain
	for _, d := range s.Domains {
		if slices.Contains(opened, d.target()) {
			continue
		}
		opened = append(opened, d.target())
		err := step(func(ctx context.Context) error { return m.setPorts(ctx, s, d) })
		if errors.Is(err, project.ErrMissing) { // perhaps it comes back from the backup in a moment
			tell = append(tell, func() { m.notice("A domain leads to the instance "+d.called()+", which is not here", true) })
			continue
		}
		keep(err)
	}
	var zones []cloudflare.Zone
	if len(s.Domains) > 0 {
		if err := step(func(ctx context.Context) error { return m.connect(ctx, client, s) }); err != nil {
			return cmp.Or(first, err)
		}
		err := step(func(ctx context.Context) (err error) { zones, err = client.Zones(ctx); return err })
		if err != nil {
			return cmp.Or(first, cloudflare.Lacks(cloudflare.ZoneRight, err))
		}
	}
	for _, d := range s.Domains {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if client, err = m.cloud.Client(ctx); err != nil { // with many domains, the token may end meanwhile
			return err
		}
		zone, ok := cloudflare.ZoneOf(zones, d.Name)
		if !ok || zone.Account.ID != s.Account {
			tell = append(tell, func() {
				m.notice(d.Name+" does not work: its domain is not in the Cloudflare account that has the tunnel of this VPS", false)
			})
			continue
		}
		err := step(func(ctx context.Context) error { return m.putRecord(ctx, client, s, zone.ID, d.Name, false) })
		var other cloudflare.OtherVPSError
		var used project.InputError
		var refusal cloudflare.Refusal
		var denied cloudflare.InputError
		switch {
		case err == nil:
		case errors.As(err, &other):
			tell = append(tell, func() {
				m.notice(d.Name+" leads to another VPS now. To get it back, add it here once more", false)
			})
		case errors.As(err, &used):
			tell = append(tell, func() {
				m.notice(d.Name+" was not changed, because it is used for something else at Cloudflare now", false)
			})
		case errors.As(err, &refusal), errors.As(err, &denied):
			keep(err)
		default: // there is no answer, and the others would only wait for one too
			return cmp.Or(first, err)
		}
	}
	if first != nil {
		return first
	}
	s.Repair = false // tidy still needs the old tunnels, to know the records of domains that are leaving
	if err := m.save(s); err != nil {
		return err
	}
	if len(s.Domains) > 0 {
		m.notice("Repaired the domains", true)
	}
	for _, one := range tell {
		one()
	}
	return nil
}

// findTunnel makes a new tunnel when there is none, or when it was deleted at Cloudflare.
func (m *Manager) findTunnel(ctx context.Context, client cloudflare.Client, s *settings) error {
	if s.Tunnel != "" {
		_, err := client.Tunnel(ctx, s.Account, s.Tunnel)
		if err == nil {
			return nil
		}
		if len(s.Domains) == 0 && cloudflare.IsDenied(err) { // perhaps another account is connected now, and nobody needs the tunnel
			return nil
		}
		if !cloudflare.IsMissing(err) {
			return cloudflare.Lacks(cloudflare.TunnelRight, err)
		}
		gone := oldTunnel{Account: s.Account, ID: s.Tunnel, Name: s.Name, IsGone: true}
		s.Tunnel = ""
		s.remember(gone)
		if len(s.Domains) == 0 {
			return m.save(*s)
		}
	}
	if len(s.Domains) == 0 { // the first one makes the tunnel
		return nil
	}
	if s.Account == "" {
		zone, err := client.Zone(ctx, s.Domains[0].Name)
		if err != nil {
			return cloudflare.Lacks(cloudflare.ZoneRight, err)
		}
		s.Account = zone.Account.ID
	}
	return m.createTunnel(ctx, client, s, s.Account)
}

// Disconnect takes all domains off the internet and removes what was made for them at Cloudflare. A step that fails does
// not keep the others from being done: left has a sentence for each thing that is still there. Only with an error,
// the domains are still here.
func (m *Manager) Disconnect(ctx context.Context) (left []string, err error) {
	m.busy.Lock()
	defer m.busy.Unlock()
	s := m.current()
	s.Leaving, s.Domains, s.Repair = append(s.Leaving, s.Domains...), nil, false
	if err := m.save(s); err != nil {
		return nil, err
	}
	step := func(do func(ctx context.Context) error) error {
		ctx, cancel := context.WithTimeout(ctx, stepWithin)
		defer cancel()
		return do(ctx)
	}
	var open []Domain // Run closes these later, for which it does not need Cloudflare
	for _, d := range s.Leaving {
		if err := step(func(ctx context.Context) error { return m.setPorts(ctx, s, d) }); err != nil && !errors.Is(err, project.ErrMissing) {
			open = append(open, d)
		}
	}
	left = m.erase(ctx, step, s)
	if err := m.save(settings{Leaving: open}); err != nil {
		return left, err
	}
	m.mu.Lock()
	m.connected, m.err, m.repairErr = false, nil, nil
	m.mu.Unlock()
	return left, nil
}

// erase removes the records and the tunnels, and stops cloudflared.
func (m *Manager) erase(ctx context.Context, step func(func(ctx context.Context) error) error, s settings) (left []string) {
	tunnels := slices.DeleteFunc(slices.Clone(s.Old), func(t oldTunnel) bool { return t.IsGone })
	if s.Tunnel != "" {
		tunnels = append(tunnels, oldTunnel{Account: s.Account, ID: s.Tunnel, Name: s.Name})
	}
	var client cloudflare.Client
	var zones []cloudflare.Zone
	var failed error
	if s.Tunnel != "" || len(s.Old) > 0 { // without any, there never was a record
		var names []string
		var unread []cloudflare.Zone
		if client, failed = m.cloud.Client(ctx); failed == nil {
			_ = step(func(ctx context.Context) (err error) { zones, err = client.Zones(ctx); return err })
			names, unread = client.Sweep(ctx, zones, s.isOurs)
		}
		for _, d := range s.Leaving {
			if zone, ok := cloudflare.ZoneOf(zones, d.Name); !ok || slices.Contains(unread, zone) {
				names = append(names, d.Name)
			}
		}
		if len(names) > 0 {
			slices.Sort(names)
			left = append(left, "These DNS records may still be at Cloudflare. Delete them there: "+strings.Join(slices.Compact(names), ", "))
		}
	}
	// Also without a tunnel here, because nobody would look for one that still runs.
	if err := step(m.connector.Stop); err != nil {
		left = append(left, stillRuns)
	}
	for _, t := range tunnels {
		if failed != nil || step(func(ctx context.Context) error { return deleteTunnel(ctx, client, zones, t) }) != nil {
			left = append(left, "The tunnel "+cmp.Or(t.Name, t.ID)+" may still be at Cloudflare. Delete it there")
		}
	}
	return left
}

// Run watches the connection, and finishes what could not be done at once, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	go m.followFresh(ctx)
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		m.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-m.wake:
		}
	}
}

func (m *Manager) check(ctx context.Context) {
	m.busy.Lock()
	defer m.busy.Unlock()
	m.mu.Lock()
	isWanted := m.isWanted
	m.isWanted = false
	m.mu.Unlock()
	if isWanted {
		if err := m.wantRepair(m.current()); err != nil {
			m.notice("Could not repair the domains: "+err.Error(), false)
		}
	}
	m.mu.Lock()
	s := m.settings
	isRepairing := s.Repair && !time.Now().Before(m.repairAt)
	isResting := m.connected && time.Since(m.checked) < restEvery
	m.mu.Unlock()
	m.counting.look(s)
	isSwitching := m.mustSwitch(s)
	if s.Tunnel == "" && len(s.Domains) == 0 && len(s.Leaving) == 0 && len(s.Old) == 0 || isResting && !isRepairing && !isSwitching {
		return
	}
	connected, err := m.look(ctx, isRepairing)
	var input cloudflare.InputError
	if ctx.Err() != nil || errors.Is(err, cloudflare.ErrPaused) {
		return
	}
	if errors.Is(err, cloudflare.ErrNotConnected) || errors.Is(err, cloudflare.ErrEnded) {
		return // the page Cloudflare says so, and cloudflared goes on without us
	}
	m.mu.Lock()
	wasFailing := m.err != nil
	m.connected, m.checked = connected, time.Now()
	if err == nil {
		m.failures, m.err = 0, nil
	} else if m.failures++; wasFailing || m.failures >= toleratedFailures || isRepairing && errors.As(err, &input) {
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

// look does what is left to do, and asks whether visitors get through.
func (m *Manager) look(ctx context.Context, isRepairing bool) (connected bool, err error) {
	if isRepairing {
		failed := m.repair(ctx)
		m.mu.Lock()
		m.repairAt, m.repairErr = time.Now().Add(repairAgain), failed
		m.mu.Unlock()
	}
	m.mu.Lock()
	err = m.repairErr // also until the next try
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	err = cmp.Or(err, m.tidy(ctx))
	s := m.current()
	if s.Tunnel == "" || len(s.Domains) == 0 {
		return false, err
	}
	client, failed := m.cloud.Client(ctx)
	if failed != nil {
		return false, cmp.Or(err, failed)
	}
	if m.mustSwitch(s) && !s.Repair {
		err = cmp.Or(err, m.route(ctx, client, s))
	}
	tunnel, failed := client.Tunnel(ctx, s.Account, s.Tunnel)
	connected = tunnel.Status == "healthy" || tunnel.Status == "degraded"
	switch {
	case cloudflare.IsMissing(failed):
		failed = errNoTunnel
	case failed != nil:
		failed = cloudflare.Lacks(cloudflare.TunnelRight, failed)
	case !connected:
		failed = errors.New("The VPS has no connection to Cloudflare, so the domains do not work. See the log of " + unit + " on the Services page")
	}
	return connected, cmp.Or(err, failed)
}
