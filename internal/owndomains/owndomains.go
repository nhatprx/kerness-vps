// Package owndomains lets developers give their projects names of domains in Cloudflare accounts of their own. The owner of
// the VPS has no part in it.
//
// A DNS record can only lead to a tunnel of the same account, and whoever has the account decides where the tunnel leads.
// So each project with such names has a tunnel of its own, and its cloudflared runs inside the project.
package owndomains

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/cloudflare"
	"vps-control/internal/domains"
	"vps-control/internal/project"
)

const (
	checkEvery = 15 * time.Second
	restEvery  = 2 * time.Minute // while all is well
	mostPause  = 5 * time.Minute // when it is not
	lookEvery  = time.Hour       // at the connections, which ask Cloudflare once a day themselves
	callWithin = time.Minute
	endWithin  = 30 * time.Second // for what is removed at Cloudflare before a token is forgotten
	mostNames  = 20               // of a project

	// Folder in the data folder has the credentials and the tokens of the tunnels. It is in no backup.
	Folder = "own-domains"
)

var (
	// Both become names of files, and the second is an answer of Cloudflare.
	validPerson = regexp.MustCompile(`^m-[a-z0-9]{8,64}$`)
	validTunnel = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
)

type Store interface {
	OwnDomains(value any) error
	SetOwnDomains(value any) error
}

type Projects interface {
	SetOwnTunnel(ctx context.Context, name string, t project.OwnTunnel) error
	DropOwnTunnel(ctx context.Context, name string) error
	OwnTunnels(ctx context.Context) (keys map[string]string, err error)
	TunnelAddress(port int) string
}

type People interface {
	Find(id string) (accounts.Person, bool)
}

type Parts struct {
	Store    Store
	Projects Projects
	People   People
	Dir      string // of the data
	Cloud    cloudflare.Endpoints
	IsPaused func() bool
	Notice   func(message string, ok bool)
	// IsOwners says whether a name belongs to the domains of the owner of the VPS, who alone gives those away.
	IsOwners func(name string) bool
	// Way is where the visitors of a port go, see Count in package project. It can change, and may be nil.
	Way func(project string, port int) string
}

type name struct {
	Name string `json:"name"`
	Port int    `json:"port"`
	Done bool   `json:"done,omitempty"` // the record is there
	// Since is set until the name has answered to a visitor for the first time, in milliseconds.
	Since int64  `json:"since,omitempty"`
	Zone  string `json:"zone,omitempty"` // the domain at Cloudflare that it belongs to
}

// tunnel is what one project has at Cloudflare.
type tunnel struct {
	Project string `json:"project"`
	Person  string `json:"person"`
	Account string `json:"account"`
	Name    string `json:"name"` // known before it is made, so that it is found again when the answer got lost
	ID      string `json:"id,omitempty"`
	Names   []name `json:"names"`
	// Leaving are names that were taken away, until their records are gone.
	Leaving []string `json:"leaving,omitempty"`
	// Old are the IDs of tunnels before this one. Records that lead there are still ours.
	Old []string `json:"old,omitempty"`
	// Told are the rules that Cloudflare has.
	Told string `json:"told,omitempty"`
}

func (t tunnel) index(domain string) int {
	return slices.IndexFunc(t.Names, func(n name) bool { return n.Name == domain })
}

func (t tunnel) ids() []string {
	if t.ID == "" {
		return t.Old
	}
	return append(slices.Clone(t.Old), t.ID)
}

// remains are what is still at Cloudflare of a tunnel that nothing here needs any more.
type remains struct {
	Person  string   `json:"person"`
	Account string   `json:"account"`
	Name    string   `json:"name"`
	IDs     []string `json:"ids"`
	Names   []string `json:"names"`
}

type settings struct {
	Tunnels []tunnel  `json:"tunnels"`
	Remains []remains `json:"remains"`
}

func (s settings) at(project string) int {
	return slices.IndexFunc(s.Tunnels, func(t tunnel) bool { return t.Project == project })
}

// clone goes deep enough for every change that is made to a copy.
func (s settings) clone() settings {
	s.Tunnels, s.Remains = slices.Clone(s.Tunnels), slices.Clone(s.Remains)
	for i, t := range s.Tunnels {
		s.Tunnels[i].Names, s.Tunnels[i].Leaving, s.Tunnels[i].Old = slices.Clone(t.Names), slices.Clone(t.Leaving), slices.Clone(t.Old)
	}
	return s
}

// give takes a project away from its tunnel.
func (s *settings) give(at int) {
	t := s.Tunnels[at]
	r := remains{Person: t.Person, Account: t.Account, Name: t.Name, IDs: t.ids(), Names: t.Leaving}
	for _, n := range t.Names {
		r.Names = append(r.Names, n.Name)
	}
	s.Tunnels = slices.Delete(s.Tunnels, at, at+1)
	if t.Account != "" { // else nothing was ever made
		s.Remains = append(s.Remains, r)
	}
}

// follower looks as a visitor whether new names work.
type follower interface {
	Progress(names map[string]domains.Fresh, now time.Time) map[string]domains.Progress
	Check(ctx context.Context, names map[string]domains.Fresh, now time.Time) (working []string)
}

type Manager struct {
	Parts
	wake     chan struct{}
	follower follower

	mu       sync.Mutex
	settings settings
	people   map[string]*person
	checks   map[string]check // by the name of the tunnel
	isClean  bool             // no project has a tunnel that it should not have

	isSweeping bool
}

// person is the part of the manager that belongs to one developer. Their work goes on one at a time, and nobody else
// waits for it.
type person struct {
	id         string
	connection *cloudflare.Connection
	busy       chan struct{}
	looked     time.Time
	isWorking  bool
	next       time.Time // to try the remains again
}

func New(parts Parts) (*Manager, error) {
	m := &Manager{Parts: parts, wake: make(chan struct{}, 1), follower: domains.NewFollower(), people: map[string]*person{}, checks: map[string]check{}}
	if err := os.MkdirAll(filepath.Join(m.Dir, Folder), 0o700); err != nil {
		return nil, err
	}
	return m, m.Store.OwnDomains(&m.settings)
}

func (m *Manager) path(file string) string { return filepath.Join(m.Dir, Folder, file) }

// keyFile is the token of a tunnel. Its folder lets nobody in. It is mounted into the project, where root has other user
// numbers, so it has to be readable for all there: see owntunnel.sh.
func (m *Manager) keyFile(tunnel string) string { return m.path("tunnel-" + tunnel) }

func (m *Manager) person(id string) (*person, error) {
	if !validPerson.MatchString(id) {
		return nil, accounts.ErrNoPerson
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.people[id]
	if !ok {
		notice := func(message string, ok bool) {
			called := id
			if known, ok := m.People.Find(id); ok {
				called = known.Name
			}
			m.Notice("Cloudflare of "+called+": "+message, ok)
		}
		p = &person{id: id, busy: make(chan struct{}, 1), connection: cloudflare.OpenFile(m.path(id+".json"), m.Cloud, m.IsPaused, notice)}
		m.people[id] = p
	}
	return p, nil
}

// hold waits until nothing else is done for a person.
func (p *person) hold(ctx context.Context) (release func(), err error) {
	select {
	case p.busy <- struct{}{}:
		return func() { <-p.busy }, nil
	case <-ctx.Done():
		return nil, errors.New("Another change of your domains is still going on. Try again in a minute")
	}
}

func (m *Manager) current() settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings.clone()
}

// change saves a copy first, so that what is in memory is always what is on disk.
func (m *Manager) change(edit func(*settings) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.settings.clone()
	if err := edit(&next); err != nil {
		return err
	}
	if err := m.Store.SetOwnDomains(next); err != nil {
		return err
	}
	m.settings = next
	return nil
}

var errGone = errors.New("The domains of this instance were removed meanwhile")

// changeTunnel fails when the tunnel does not belong to a project any more.
func (m *Manager) changeTunnel(called string, edit func(*tunnel)) error {
	return m.change(func(s *settings) error {
		at := slices.IndexFunc(s.Tunnels, func(t tunnel) bool { return t.Name == called })
		if at < 0 {
			return errGone
		}
		edit(&s.Tunnels[at])
		return nil
	})
}

func (m *Manager) tunnel(called string) (tunnel, error) {
	for _, t := range m.current().Tunnels {
		if t.Name == called {
			return t, nil
		}
	}
	return tunnel{}, errGone
}

func (m *Manager) hurry() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func refuse(format string, args ...any) error {
	return project.InputError(fmt.Sprintf(format, args...))
}

// What a name can be. All but the first need nothing from the developer, except failed.
const (
	connected  = "connected"
	connecting = "connecting"
	off        = "off"     // the project
	unknown    = "unknown" // Cloudflare does not say, and visitors most likely get there
	failed     = "failed"
)

// Domain is a name as the dashboard shows it. Error is only for the person whose domain it is.
type Domain struct {
	Name    string `json:"name"`
	Project string `json:"project"`
	Port    int    `json:"port"`
	State   string `json:"state"`
	Error   string `json:"error"`
	// Progress is there until the name has worked once, as for the names of the owner. Without it, the page shows a link.
	Progress *domains.Progress `json:"progress,omitempty"`
}

// State is what a developer sees of their own account. It never contains a token.
type State struct {
	IsConnected bool                  `json:"isConnected"`
	Since       int64                 `json:"since"`
	Error       string                `json:"error"`
	Zones       []cloudflare.ZoneInfo `json:"zones"`
	Domains     []Domain              `json:"domains"`
	// Leaving are names whose records are still at Cloudflare, although nothing here needs them.
	Leaving       []string `json:"leaving"`
	TokenPage     string   `json:"tokenPage"`
	UserTokenPage string   `json:"userTokenPage"`
}

func (m *Manager) State(id string) (State, error) {
	p, err := m.person(id)
	if err != nil {
		return State{}, err
	}
	now := p.connection.State()
	s := State{IsConnected: now.Kind != "", Since: now.Since, Zones: now.Zones, Domains: []Domain{}, Leaving: []string{}, TokenPage: now.TokenPage, UserTokenPage: now.UserTokenPage}
	if now.Error != nil {
		s.Error = *now.Error
	}
	mine := m.current()
	for _, t := range mine.Tunnels {
		if t.Person == id {
			s.Domains = append(s.Domains, m.describe(t)...)
			s.Leaving = append(s.Leaving, t.Leaving...)
		}
	}
	for _, r := range mine.Remains {
		if r.Person == id {
			s.Leaving = append(s.Leaving, r.Names...)
		}
	}
	return s, nil
}

// List has the names of all people, without the errors, which can say something about their accounts.
func (m *Manager) List() []Domain {
	list := []Domain{}
	for _, t := range m.current().Tunnels {
		for _, d := range m.describe(t) {
			d.Error = ""
			if d.Progress != nil {
				d.Progress.Problem = ""
			}
			list = append(list, d)
		}
	}
	return list
}

// Ports are those that own domains lead to, by project.
func (m *Manager) Ports() map[string][]int {
	all := map[string][]int{}
	for _, t := range m.current().Tunnels {
		all[t.Project] = t.ports()
	}
	return all
}

func (t tunnel) ports() (ports []int) {
	for _, n := range t.Names {
		if !slices.Contains(ports, n.Port) {
			ports = append(ports, n.Port)
		}
	}
	return ports
}

func (m *Manager) describe(t tunnel) (list []Domain) {
	m.mu.Lock()
	c := m.checks[t.Name]
	m.mu.Unlock()
	seen := m.follower.Progress(t.fresh(), time.Now())
	for _, n := range t.Names {
		d := Domain{Name: n.Name, Project: t.Project, Port: n.Port}
		d.State, d.Error = c.of(n)
		d.Progress = n.progress(d.State, seen)
		list = append(list, d)
	}
	return list
}

func (m *Manager) Has(project string) bool { return m.current().at(project) >= 0 }

// Connect takes an API token of a person. It replaces the one before.
func (m *Manager) Connect(ctx context.Context, id, token string) error {
	p, err := m.person(id)
	if err != nil {
		return err
	}
	if err := p.connection.UseToken(ctx, token, func(ctx context.Context, _ cloudflare.Client, zones []cloudflare.Zone) error {
		return m.accepts(id, zones)
	}); err != nil {
		return err
	}
	if _, ok := m.People.Find(id); !ok { // removed meanwhile, and Run does not leave a token behind
		return accounts.ErrNoPerson
	}
	m.mu.Lock()
	clear(m.checks)
	p.next = time.Time{}
	m.mu.Unlock()
	m.hurry()
	return nil
}

// accepts refuses an account in which nobody could change or remove what is there already.
func (m *Manager) accepts(id string, zones []cloudflare.Zone) error {
	check := func(person, account, name string) error {
		if person == id && !slices.ContainsFunc(zones, func(z cloudflare.Zone) bool { return z.Account.ID == account }) {
			return refuse("Choose the Cloudflare account that has %s, or disconnect first", name)
		}
		return nil
	}
	s := m.current()
	for _, t := range s.Tunnels {
		if err := check(t.Person, t.Account, t.Names[0].Name); err != nil {
			return err
		}
	}
	for _, r := range s.Remains {
		if err := check(r.Person, r.Account, r.Names[0]); err != nil {
			return err
		}
	}
	return nil
}

// Set leads a name to a port of a project. The person has to own the project, which the caller has checked.
func (m *Manager) Set(ctx context.Context, id, project, domain string, port int) error {
	if err := cloudflare.CheckName(domain); err != nil {
		return err
	}
	if port < 1 || port > 65535 {
		return refuse("The port must be from 1 to 65535")
	}
	p, err := m.person(id)
	if err != nil {
		return err
	}
	if m.IsOwners(domain) {
		return refuse("%s belongs to a domain of this VPS, whose names only its owner gives away. Choose a domain of your own", domain)
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	release, err := p.hold(ctx)
	if err != nil {
		return err
	}
	defer release()
	client, err := p.connection.Client(ctx)
	if err != nil {
		return err
	}
	zone, err := domains.FindZone(ctx, client, domain)
	if err != nil {
		return m.explain(ctx, p, err)
	}
	// Before anything is made for it.
	if _, err := m.record(ctx, client, zone.ID, domain, id); err != nil {
		return m.explain(ctx, p, err)
	}
	before := m.current()
	called, err := m.reserve(id, project, domain, port, zone)
	if err != nil {
		return err
	}
	c := m.settle(ctx, p, called)
	err = cmp.Or(c.names[domain], c.cloud)
	if t, gone := m.tunnel(called); gone != nil {
		return gone
	} else if i := t.index(domain); err == nil || i >= 0 && t.Names[i].Done {
		return nil // what does not work in the project is shown, and tried again
	}
	return errors.Join(err, m.undo(before, project, called, domain))
}

// reserve gives a name to a project before anything is done at Cloudflare. So nothing is forgotten when the power goes
// out, and of two people who ask at once only one gets it.
func (m *Manager) reserve(id, project, domain string, port int, zone cloudflare.Zone) (called string, err error) {
	account := zone.Account.ID
	err = m.change(func(s *settings) error {
		for _, t := range s.Tunnels {
			if t.Project != project && t.index(domain) >= 0 {
				return refuse("%s is already used on this VPS", domain) // not by whom
			}
		}
		at := s.at(project)
		if at >= 0 && s.Tunnels[at].Person != id { // Run removes it in a moment
			return refuse("The domains of the developer before you are still being removed. Try again in a minute")
		}
		if at < 0 {
			suffix := make([]byte, 6)
			rand.Read(suffix)
			at = len(s.Tunnels)
			s.Tunnels = append(s.Tunnels, tunnel{Project: project, Person: id, Account: account, Name: "vps-control-" + project + "-" + hex.EncodeToString(suffix)})
		}
		t := &s.Tunnels[at]
		if t.Account != account {
			return refuse("%s is in another Cloudflare account than %s. An instance can only use one account", domain, t.Names[0].Name)
		}
		called = t.Name
		if i := t.index(domain); i >= 0 {
			t.Names[i].Port, t.Names[i].Done = port, false // not done, so adding it again also repairs it
		} else if len(t.Names) >= mostNames {
			return refuse("An instance can have %d domains of your own", mostNames)
		} else {
			t.Names = append(t.Names, name{Name: domain, Port: port, Since: time.Now().UnixMilli(), Zone: zone.Name})
		}
		t.Leaving = slices.DeleteFunc(t.Leaving, func(n string) bool { return n == domain })
		return nil
	})
	return called, err
}

// undo gives a name back that could not be set up, or has it lead where it did before.
func (m *Manager) undo(before settings, project, called, domain string) error {
	defer m.hurry()
	m.forgetCheck(called)
	if at := before.at(project); at >= 0 && before.Tunnels[at].Name == called {
		if i := before.Tunnels[at].index(domain); i >= 0 {
			err := m.changeTunnel(called, func(t *tunnel) {
				if now := t.index(domain); now >= 0 {
					t.Names[now] = before.Tunnels[at].Names[i]
				}
			})
			if errors.Is(err, errGone) {
				return nil
			}
			return err
		}
	}
	_, err := m.takeAway(project, domain)
	return err
}

// takeAway leaves the rest to settle and to clear. Nobody has to wait for Cloudflare or the project to see it gone here.
func (m *Manager) takeAway(project, domain string) (id string, err error) {
	return id, m.change(func(s *settings) error {
		at := s.at(project)
		if at < 0 {
			return nil
		}
		t := &s.Tunnels[at]
		id = t.Person
		i := t.index(domain)
		if i < 0 {
			return nil
		}
		t.Names = slices.Delete(t.Names, i, i+1)
		t.Leaving = append(t.Leaving, domain)
		if len(t.Names) == 0 {
			s.give(at)
			m.isClean = false
		}
		return nil
	})
}

// Remove takes a name off the internet.
func (m *Manager) Remove(ctx context.Context, project, domain string) error {
	s := m.current()
	at := s.at(project)
	if at < 0 || s.Tunnels[at].index(domain) < 0 {
		return refuse("%s does not lead to this instance", domain)
	}
	called := s.Tunnels[at].Name
	id, err := m.takeAway(project, domain)
	if err != nil {
		return err
	}
	m.forgetCheck(called)
	defer m.hurry()
	p, err := m.person(id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	release, err := p.hold(ctx)
	if err != nil {
		return nil // Run does it
	}
	defer release()
	if _, gone := m.tunnel(called); gone == nil {
		c := m.settle(ctx, p, called)
		if t, _ := m.tunnel(called); slices.Contains(t.Leaving, domain) {
			err = c.cloud
		}
	} else {
		m.sweep(ctx)
		err = m.clear(ctx, p)
	}
	if err != nil {
		return fmt.Errorf("The domain is not fully removed yet. The VPS will keep trying: %w", err)
	}
	return nil
}

// RemoveProject is for one that was deleted, or that has another owner now. What is at Cloudflare goes in the background.
func (m *Manager) RemoveProject(project string) error {
	defer m.hurry()
	return m.removeWhere(func(t tunnel) bool { return t.Project == project })
}

func (m *Manager) removeWhere(isGone func(tunnel) bool) error {
	if !slices.ContainsFunc(m.current().Tunnels, isGone) {
		return nil
	}
	return m.change(func(s *settings) error {
		for at := len(s.Tunnels) - 1; at >= 0; at-- {
			if isGone(s.Tunnels[at]) {
				s.give(at)
				m.isClean = false
			}
		}
		return nil
	})
}

// Disconnect removes what a person has at Cloudflare and then forgets the token. It ends disconnected also when Cloudflare
// does not answer: left says what the person has to delete there.
func (m *Manager) Disconnect(ctx context.Context, id string) (left string, err error) {
	p, err := m.person(id)
	if err != nil {
		return "", err
	}
	defer m.hurry()
	if err := m.removeWhere(func(t tunnel) bool { return t.Person == id }); err != nil {
		return "", err
	}
	// Longer than what is going on with the domains of this person can take.
	waiting, cancel := context.WithTimeout(ctx, 2*callWithin)
	defer cancel()
	release, err := p.hold(waiting)
	if err != nil {
		return "", err
	}
	defer release()
	m.sweep(ctx)
	clearing, cancel := context.WithTimeout(ctx, endWithin)
	defer cancel()
	var list []string
	if err := m.clear(clearing, p); err != nil {
		var names, tunnels []string
		for _, r := range m.current().Remains {
			if r.Person == id {
				names, tunnels = append(names, r.Names...), append(tunnels, r.Name)
			}
		}
		if len(names) > 0 {
			list = append(list, "These DNS records may still be at Cloudflare. Delete them there: "+strings.Join(names, ", "))
		}
		if len(tunnels) > 0 {
			list = append(list, "These tunnels may still be at Cloudflare. Delete them there: "+strings.Join(tunnels, ", "))
		}
	}
	rest, err := p.connection.Disconnect(ctx)
	if err != nil {
		return strings.Join(list, ". "), err
	}
	if rest != "" {
		list = append(list, rest)
	}
	return strings.Join(list, ". "), m.forgetRemains(id)
}

func (m *Manager) forgetRemains(id string) error {
	return m.change(func(s *settings) error {
		s.Remains = slices.DeleteFunc(s.Remains, func(r remains) bool { return r.Person == id })
		return nil
	})
}

// RemovePerson is for somebody who was removed from the VPS. Their projects stay, without their names.
func (m *Manager) RemovePerson(ctx context.Context, id string) (left string, err error) {
	left, err = m.Disconnect(ctx, id)
	if err == nil {
		m.mu.Lock()
		delete(m.people, id)
		m.mu.Unlock()
	}
	return left, err
}

// Restore brings back the names from a backup for projects that have none now. The connections are not in there, so they
// wait until their people have connected again. They get a new tunnel: the old one may still run on the VPS of before.
func (m *Manager) Restore(backup Store) error {
	var old settings
	if err := backup.OwnDomains(&old); err != nil {
		return err
	}
	defer m.hurry()
	return m.change(func(s *settings) error {
		for _, t := range old.Tunnels {
			p, ok := m.People.Find(t.Person)
			isUsed := func(n name) bool {
				return slices.ContainsFunc(s.Tunnels, func(o tunnel) bool { return o.index(n.Name) >= 0 })
			}
			t.Names = slices.DeleteFunc(t.Names, isUsed)
			if !ok || !slices.Contains(p.Own, t.Project) || s.at(t.Project) >= 0 || len(t.Names) == 0 {
				continue
			}
			t.Old, t.ID, t.Told, t.Leaving = t.ids(), "", "", nil
			for i := range t.Names {
				t.Names[i].Done, t.Names[i].Since = false, time.Now().UnixMilli()
			}
			suffix := make([]byte, 6)
			rand.Read(suffix)
			t.Name = "vps-control-" + t.Project + "-" + hex.EncodeToString(suffix)
			s.Tunnels = append(s.Tunnels, t)
		}
		return nil
	})
}
