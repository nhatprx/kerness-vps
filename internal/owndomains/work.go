package owndomains

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/cloudflare"
	"vps-control/internal/domains"
	"vps-control/internal/project"
)

const tunnelHost = ".cfargotunnel.com"

// check is what is known about the tunnel of a project since the last look.
type check struct {
	next     time.Time
	failures int

	isKnown, isConnected bool  // at Cloudflare
	cloud                error // why Cloudflare did not do all
	inside               error // why the tunnel does not run in the project
	names                map[string]error
	ran                  string // what cloudflared in the project was started with, since the dashboard runs
}

func (c check) of(n name) (state, problem string) {
	switch {
	case c.names[n.Name] != nil:
		return failed, c.names[n.Name].Error()
	case errors.Is(c.inside, project.ErrStopped):
		return off, ""
	case c.inside != nil && !errors.Is(c.inside, project.ErrBusy):
		return failed, c.inside.Error()
	case !n.Done && c.cloud != nil:
		return failed, c.cloud.Error()
	case n.Done && c.isKnown && c.isConnected:
		return connected, ""
	case n.Done && c.cloud != nil && !c.isKnown:
		return unknown, ""
	}
	return connecting, ""
}

func (c check) isGood(t tunnel) bool {
	return c.isConnected && c.cloud == nil && c.inside == nil && len(c.names) == 0 && len(t.Leaving) == 0
}

func (m *Manager) forgetCheck(called string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.checks, called)
}

// Run keeps all of it as it should be, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	var working sync.WaitGroup
	defer working.Wait()
	working.Go(func() { m.follow(ctx) })
	for {
		m.round(ctx, &working)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-m.wake:
		}
	}
}

// round begins what is due for each person. One whose project answers slowly holds nobody else up.
func (m *Manager) round(ctx context.Context, working *sync.WaitGroup) {
	m.mu.Lock()
	isSweeping := m.isSweeping
	m.isSweeping = true
	m.mu.Unlock()
	if !isSweeping {
		working.Go(func() {
			m.sweep(ctx)
			m.mu.Lock()
			defer m.mu.Unlock()
			m.isSweeping = false
		})
	}
	for _, id := range m.known() {
		p, err := m.person(id)
		if err != nil {
			continue
		}
		m.mu.Lock()
		isWorking := p.isWorking
		p.isWorking = true
		m.mu.Unlock()
		if isWorking {
			continue
		}
		working.Go(func() {
			defer func() {
				m.mu.Lock()
				defer m.mu.Unlock()
				p.isWorking = false
			}()
			m.work(ctx, p)
		})
	}
}

// known are all people of whom there is something here, also those who are gone.
func (m *Manager) known() (ids []string) {
	s := m.current()
	for _, t := range s.Tunnels {
		ids = append(ids, t.Person)
	}
	for _, r := range s.Remains {
		ids = append(ids, r.Person)
	}
	files, _ := filepath.Glob(m.path("m-*.json"))
	for _, file := range files {
		ids = append(ids, strings.TrimSuffix(filepath.Base(file), ".json"))
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (m *Manager) work(ctx context.Context, p *person) {
	who, isHere := m.People.Find(p.id)
	if !isHere { // the power went out halfway
		if left, err := m.RemovePerson(ctx, p.id); err == nil && left != "" {
			m.Notice("The Cloudflare account of somebody who was removed: "+left, true)
		}
		return
	}
	if err := m.removeWhere(func(t tunnel) bool { return t.Person == p.id && !slices.Contains(who.Own, t.Project) }); err != nil {
		return
	}
	release, err := p.hold(ctx)
	if err != nil {
		return
	}
	defer release()
	if time.Since(p.looked) >= lookEvery {
		p.looked = time.Now()
		p.connection.Look(ctx, p.connection.State().Error != nil)
	}
	m.mu.Lock()
	isDue := !time.Now().Before(p.next)
	m.mu.Unlock()
	if isDue {
		within, cancel := context.WithTimeout(ctx, callWithin)
		err := m.clear(within, p)
		cancel()
		m.mu.Lock()
		p.next = time.Time{}
		if err != nil {
			p.next = time.Now().Add(restEvery)
		}
		m.mu.Unlock()
	}
	for _, t := range m.current().Tunnels {
		m.mu.Lock()
		c := m.checks[t.Name]
		m.mu.Unlock()
		isMoved := c.isGood(t) && c.ran != fmt.Sprint(t.ID, t.ports(), m.ways(t)) // visitors must not wait for the next look
		if t.Person != p.id || time.Now().Before(c.next) && !isMoved || ctx.Err() != nil {
			continue
		}
		within, cancel := context.WithTimeout(ctx, callWithin)
		m.settle(within, p, t.Name)
		cancel()
	}
}

// explain has the page of the person say it soon when a token does not work any more.
func (m *Manager) explain(ctx context.Context, p *person, err error) error {
	if errors.As(err, new(cloudflare.InputError)) && !errors.Is(err, cloudflare.ErrNoZone) {
		p.connection.Look(ctx, true)
	}
	return err
}

// settle makes Cloudflare and the project fit to what is here. It can be cut off anywhere, and goes on the next time. It goes
// from the inside out: visitors only find a name when all the rest is ready. The person has to be held.
func (m *Manager) settle(ctx context.Context, p *person, called string) (c check) {
	c.names = map[string]error{}
	client, err := p.connection.Client(ctx)
	if err == nil {
		c.isConnected, err = m.prepare(ctx, client, called)
		c.isKnown = err == nil
	}
	c.cloud = err
	t, gone := m.tunnel(called)
	if gone != nil {
		c.cloud = gone
		return c
	}
	m.mu.Lock()
	before := m.checks[called]
	m.mu.Unlock()
	wanted := fmt.Sprint(t.ID, t.ports(), m.ways(t))
	c.ran = before.ran
	// A tunnel that has its token goes on also when the token of the person has ended.
	if _, missing := os.Stat(m.keyFile(t.ID)); t.ID != "" && missing == nil && (!c.isConnected || c.ran != wanted) {
		c.ran = wanted
		if c.inside = m.Projects.SetOwnTunnel(ctx, t.Project, project.OwnTunnel{ID: t.ID, Program: domains.Program, Key: m.keyFile(t.ID), Ports: t.ports()}); c.inside != nil {
			c.ran = ""
		}
	}
	if c.cloud == nil {
		c.cloud = m.unpublish(ctx, client, called)
	}
	if c.cloud == nil && (c.inside == nil || errors.Is(c.inside, project.ErrStopped)) {
		c.cloud = m.publish(ctx, client, called, c.names)
	}
	if c.cloud != nil {
		c.cloud = m.explain(ctx, p, c.cloud)
	}
	if t, gone = m.tunnel(called); gone != nil {
		c.cloud = gone
		return c
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case c.isGood(t):
		c.next = time.Now().Add(restEvery)
	case errors.Is(c.inside, project.ErrStopped): // goes on soon after its start
		c.next = time.Now().Add(checkEvery)
	default:
		c.failures = before.failures + 1
		c.next = time.Now().Add(min(mostPause, checkEvery<<min(c.failures-1, 6)))
	}
	m.checks[called] = c
	return c
}

func (m *Manager) ways(t tunnel) (list []string) {
	if m.Way == nil {
		return nil
	}
	for _, port := range t.ports() {
		list = append(list, m.Way(t.Project, port))
	}
	return list
}

type rule struct {
	Hostname string `json:"hostname,omitempty"`
	Service  string `json:"service"`
}

func (m *Manager) rules(t tunnel) string {
	rules := []rule{}
	for _, n := range t.Names {
		rules = append(rules, rule{n.Name, m.Projects.TunnelAddress(n.Port)})
	}
	raw, _ := json.Marshal(append(rules, rule{Service: "http_status:404"})) // cannot fail
	return string(raw)
}

func tunnelPath(account, id string) string {
	return "/accounts/" + url.PathEscape(account) + "/cfd_tunnel/" + url.PathEscape(id)
}

// prepare brings the tunnel, its rules and its token.
func (m *Manager) prepare(ctx context.Context, client cloudflare.Client, called string) (isConnected bool, err error) {
	t, err := m.tunnel(called)
	if err != nil {
		return false, err
	}
	if t.ID != "" {
		now, err := client.Tunnel(ctx, t.Account, t.ID)
		if cloudflare.IsMissing(err) { // deleted at Cloudflare
			if err := m.changeTunnel(called, func(t *tunnel) { t.lose() }); err != nil {
				return false, err
			}
			t, err = m.tunnel(called)
			if err != nil {
				return false, err
			}
		} else if err != nil {
			return false, cloudflare.Lacks(cloudflare.TunnelRight, err)
		}
		isConnected = now.Status == "healthy" || now.Status == "degraded"
	}
	if t.ID == "" {
		if t.ID, err = m.create(ctx, client, t); err != nil {
			return false, err
		}
		if err := m.changeTunnel(called, func(now *tunnel) { now.ID = t.ID }); err != nil {
			return false, err
		}
	}
	if rules := m.rules(t); t.Told != rules {
		body := map[string]any{"config": map[string]any{"ingress": json.RawMessage(rules)}}
		if err := client.Call(ctx, http.MethodPut, tunnelPath(t.Account, t.ID)+"/configurations", body, nil); err != nil {
			return false, cloudflare.Lacks(cloudflare.TunnelRight, err)
		}
		if err := m.changeTunnel(called, func(t *tunnel) { t.Told = rules }); err != nil {
			return false, err
		}
	}
	if _, err := os.Stat(m.keyFile(t.ID)); err == nil {
		return isConnected, nil
	}
	var token string
	if err := client.Call(ctx, http.MethodGet, tunnelPath(t.Account, t.ID)+"/token", nil, &token); err != nil {
		return false, cloudflare.Lacks(cloudflare.TunnelRight, err)
	}
	return false, m.writeKey(t.ID, token)
}

// lose keeps the ID of a tunnel that is not there any more, because the records still name it.
func (t *tunnel) lose() {
	t.Old, t.ID, t.Told = t.ids(), "", ""
	for i := range t.Names {
		t.Names[i].Done = false
	}
}

func (m *Manager) writeKey(id, token string) error {
	if token == "" {
		return errors.New("Cloudflare did not give the token of the tunnel")
	}
	file := m.keyFile(id)
	if err := os.WriteFile(file+".new", []byte(token), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(file+".new", 0o644); err != nil { // see keyFile
		return err
	}
	return os.Rename(file+".new", file)
}

func (m *Manager) create(ctx context.Context, client cloudflare.Client, t tunnel) (id string, err error) {
	id, err = find(ctx, client, t.Account, t.Name, t.Old)
	if err == nil && id == "" {
		var made cloudflare.Tunnel
		err = client.Call(ctx, http.MethodPost, "/accounts/"+url.PathEscape(t.Account)+"/cfd_tunnel", map[string]string{"name": t.Name, "config_src": "cloudflare"}, &made)
		id = made.ID
	}
	if err != nil {
		return "", cloudflare.Lacks(cloudflare.TunnelRight, err)
	}
	if !validTunnel.MatchString(id) {
		return "", errors.New("Cloudflare did not say which tunnel it made")
	}
	return id, nil
}

// find looks for a tunnel that was made when the answer got lost.
func find(ctx context.Context, client cloudflare.Client, account, called string, old []string) (id string, err error) {
	var found []cloudflare.Tunnel
	err = client.Call(ctx, http.MethodGet, "/accounts/"+url.PathEscape(account)+"/cfd_tunnel?is_deleted=false&name="+url.QueryEscape(called), nil, &found)
	for _, t := range found {
		if t.Name == called && !slices.Contains(old, t.ID) && (t.DeletedAt == nil || *t.DeletedAt == "") {
			id = t.ID
		}
	}
	return id, err
}

// unpublish deletes the records of names that are leaving.
func (m *Manager) unpublish(ctx context.Context, client cloudflare.Client, called string) error {
	t, err := m.tunnel(called)
	if err != nil {
		return err
	}
	for _, leaving := range t.Leaving {
		if err := deleteRecord(ctx, client, leaving, t.ids()); err != nil {
			return err
		}
		if err := m.changeTunnel(called, func(now *tunnel) {
			now.Leaving = slices.DeleteFunc(now.Leaving, func(n string) bool { return n == leaving })
		}); err != nil {
			return err
		}
	}
	return nil
}

// publish writes the records that are missing. problems get what is wrong with single names, which does not hold up the
// others.
func (m *Manager) publish(ctx context.Context, client cloudflare.Client, called string, problems map[string]error) error {
	t, err := m.tunnel(called)
	if err != nil {
		return err
	}
	for _, n := range t.Names {
		if n.Done {
			continue
		}
		err := m.putRecord(ctx, client, t, n.Name)
		if err == nil {
			err = m.changeTunnel(called, func(now *tunnel) {
				if i := now.index(n.Name); i >= 0 && now.ID == t.ID {
					now.Names[i].Done = true
					if now.Names[i].Since != 0 { // what came before it was no matter of the DNS servers
						now.Names[i].Since = time.Now().UnixMilli()
					}
				}
			})
		}
		if errors.As(err, new(project.InputError)) || errors.Is(err, cloudflare.ErrNoZone) {
			problems[n.Name] = err
		} else if err != nil {
			return err
		}
	}
	if len(t.Old) == 0 || len(problems) > 0 {
		return nil
	}
	// No record leads there any more.
	for _, old := range t.Old {
		if err := domains.DeleteTunnel(ctx, client, t.Account, old); err != nil {
			return err
		}
		m.deleteKey(old)
	}
	return m.changeTunnel(called, func(now *tunnel) { now.Old = nil })
}

func isOurs(r cloudflare.Record, ids []string) bool {
	id, ok := strings.CutSuffix(r.Content, tunnelHost)
	return ok && r.Type == "CNAME" && r.Comment == cloudflare.OwnMark && slices.Contains(ids, id)
}

// putRecord never changes a record that was not made here for this project.
func (m *Manager) putRecord(ctx context.Context, client cloudflare.Client, t tunnel, domain string) error {
	zone, err := domains.FindZone(ctx, client, domain)
	if err != nil {
		return err
	}
	if zone.Account.ID != t.Account {
		return refuse("%s is in another Cloudflare account than the tunnel of this instance", domain)
	}
	now, err := m.record(ctx, client, zone.ID, domain, t.Person)
	if err != nil {
		return err
	}
	want := cloudflare.Record{Type: "CNAME", Name: domain, Content: t.ID + tunnelHost, TTL: 1, Proxied: true, Comment: cloudflare.OwnMark}
	id := now.ID
	if now.ID = ""; now == want {
		return nil
	}
	err = client.Put(ctx, zone.ID, id, want)
	var refusal cloudflare.Refusal
	if id == "" && errors.As(err, &refusal) && refusal.Code == alreadyThere { // made by somebody else since
		return inUse(domain)
	}
	return cloudflare.Lacks(cloudflare.DNSRight, err)
}

const alreadyThere = 81053 // Cloudflare's number for a name that has a record

func inUse(domain string) error {
	return refuse("%s is already used for something else at Cloudflare. Choose another name, or delete its record there first", domain)
}

// record finds the record of a name that may be replaced: one that leads to a tunnel which was made here for this person.
// Without an ID there is none. It refuses a name with another use.
func (m *Manager) record(ctx context.Context, client cloudflare.Client, zone, domain, person string) (cloudflare.Record, error) {
	found, err := client.Records(ctx, zone, domain)
	if err != nil {
		return cloudflare.Record{}, cloudflare.Lacks(cloudflare.DNSRight, err)
	}
	// These go together with a website.
	found = slices.DeleteFunc(found, func(r cloudflare.Record) bool { return r.Type == "MX" || r.Type == "TXT" || r.Type == "CAA" })
	var ids []string
	s := m.current()
	for _, t := range s.Tunnels {
		if t.Person == person {
			ids = append(ids, t.ids()...)
		}
	}
	for _, r := range s.Remains {
		if r.Person == person {
			ids = append(ids, r.IDs...)
		}
	}
	switch {
	case len(found) == 0:
		return cloudflare.Record{}, nil
	case len(found) > 1 || !isOurs(found[0], ids):
		return cloudflare.Record{}, inUse(domain)
	}
	return found[0], nil
}

func deleteRecord(ctx context.Context, client cloudflare.Client, domain string, ids []string) error {
	zone, err := client.Zone(ctx, domain)
	if errors.Is(err, cloudflare.ErrNoZone) { // the domain is not in the account any more, and what is left leads nowhere
		return nil
	}
	if err != nil {
		return cloudflare.Lacks(cloudflare.ZoneRight, err)
	}
	found, err := client.Records(ctx, zone.ID, domain)
	if err != nil {
		return cloudflare.Lacks(cloudflare.DNSRight, err)
	}
	for _, r := range found {
		if isOurs(r, ids) {
			if err := client.Delete(ctx, zone.ID, r.ID); err != nil && !cloudflare.IsMissing(err) {
				return cloudflare.Lacks(cloudflare.DNSRight, err)
			}
		}
	}
	return nil
}

// clear removes what is left at Cloudflare of tunnels that are not needed any more. It goes on after a failure. The person
// has to be held.
func (m *Manager) clear(ctx context.Context, p *person) (first error) {
	for _, r := range m.current().Remains {
		if r.Person != p.id {
			continue
		}
		client, err := p.connection.Client(ctx)
		if err != nil {
			return cmp.Or(first, err)
		}
		if err := m.clearOne(ctx, client, r); err != nil {
			first = cmp.Or(first, m.explain(ctx, p, err))
		}
	}
	return first
}

func (m *Manager) clearOne(ctx context.Context, client cloudflare.Client, r remains) error {
	made, err := find(ctx, client, r.Account, r.Name, r.IDs)
	if err != nil {
		return cloudflare.Lacks(cloudflare.TunnelRight, err)
	}
	ids := r.IDs
	if made != "" {
		ids = append(slices.Clone(ids), made)
	}
	for _, domain := range r.Names {
		if err := deleteRecord(ctx, client, domain, ids); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if err := domains.DeleteTunnel(ctx, client, r.Account, id); err != nil {
			return err
		}
		m.deleteKey(id)
	}
	return m.change(func(s *settings) error {
		s.Remains = slices.DeleteFunc(s.Remains, func(o remains) bool { return o.Name == r.Name })
		return nil
	})
}

func (m *Manager) deleteKey(id string) {
	if validTunnel.MatchString(id) {
		_ = os.Remove(m.keyFile(id))
	}
}

// sweep takes tunnels from projects that should not have them: their names are gone, or somebody has copied or renamed
// the project without the dashboard, and two of them would run the same tunnel.
func (m *Manager) sweep(ctx context.Context) {
	s := m.current()
	m.mu.Lock()
	isClean := m.isClean
	m.isClean = true // before looking, because it can become wrong meanwhile
	m.mu.Unlock()
	if isClean && len(s.Tunnels) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*callWithin)
	defer cancel()
	found, err := m.Projects.OwnTunnels(ctx)
	for name, key := range found {
		if m.Has(name) {
			continue
		}
		if failed := m.Projects.DropOwnTunnel(ctx, name); !errors.Is(failed, project.ErrMissing) {
			err = errors.Join(err, failed)
		}
		if id, ok := strings.CutPrefix(key, "tunnel-"); ok && !m.uses(id) {
			m.deleteKey(id)
		}
	}
	if err != nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.isClean = false
	}
}

func (m *Manager) uses(id string) bool {
	return slices.ContainsFunc(m.current().Tunnels, func(t tunnel) bool { return t.ID == id })
}
