package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"vps-control/internal/accounts"
	"vps-control/internal/cloudflare"
	"vps-control/internal/dyndns"
	"vps-control/internal/owndomains"
	"vps-control/internal/store"
)

// Developers connect a Cloudflare account of their own here. No route names a person: it is always about who asks, so that
// nobody gets to the connection of somebody else, not even the owner of the VPS.

var errOwnersConnection = badRequest("You are the owner of the VPS. Your own connection is on the page Cloudflare, and your names are under Domains")

func (s *server) myCloudflare(_ http.ResponseWriter, r *http.Request) (any, error) {
	if visitor(r).IsOwner() {
		return nil, errOwnersConnection
	}
	return s.OwnDomains.State(visitor(r).ID)
}

func (s *server) connectMyCloudflare(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Token string `json:"token"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p := visitor(r)
	if p.IsOwner() {
		return nil, errOwnersConnection
	}
	if err := s.OwnDomains.Connect(context.WithoutCancel(r.Context()), p.ID, in.Token); err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Connected a Cloudflare account of their own", true)
	return s.OwnDomains.State(p.ID)
}

func (s *server) disconnectMyCloudflare(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		RemoveDomains bool `json:"removeDomains"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p := visitor(r)
	if p.IsOwner() {
		return nil, errOwnersConnection
	}
	state, err := s.OwnDomains.State(p.ID)
	if err != nil {
		return nil, err
	}
	if len(state.Domains) > 0 && !in.RemoveDomains {
		var names []string
		for _, d := range state.Domains {
			names = append(names, d.Name)
		}
		return nil, conflict("These names still lead to your instances: %s", strings.Join(names, ", "))
	}
	var left string
	err = s.logged(r, "Disconnect their own Cloudflare account", func(ctx context.Context) (err error) {
		left, err = s.OwnDomains.Disconnect(ctx, p.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"left": left}, nil
}

// ownDomains are the names of the projects that the visitor may see. Only the person who made one sees what is wrong with it.
func (s *server) ownDomains(_ http.ResponseWriter, r *http.Request) (any, error) {
	p := visitor(r)
	return slices.DeleteFunc(s.OwnDomains.List(), func(d owndomains.Domain) bool { return !p.May(accounts.View, d.Project) }), nil
}

func (s *server) setOwnDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Port int `json:"port"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p := visitor(r)
	if p.IsOwner() { // also for a project of somebody else, whose account the owner must not use
		return nil, errOwnersConnection
	}
	project, domain := r.PathValue("project"), r.PathValue("domain")
	if err := cloudflare.CheckName(domain); err != nil { // before it gets into an event
		return nil, err
	}
	release, err := s.hold(r, project, ownProject)
	if err != nil {
		return nil, err
	}
	defer release()
	return nil, s.logged(r, fmt.Sprintf("Connect their own domain %s to port %d of instance %s", domain, in.Port, project), func(ctx context.Context) error {
		return s.OwnDomains.Set(ctx, p.ID, project, domain, in.Port)
	})
}

// removeOwnDomain is also for the owner of the VPS, who decides what the VPS shows to the internet.
func (s *server) removeOwnDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	project, domain := r.PathValue("project"), r.PathValue("domain")
	if err := cloudflare.CheckName(domain); err != nil {
		return nil, err
	}
	release, err := s.hold(r, project, ownProject)
	if err != nil {
		return nil, err
	}
	defer release()
	return nil, s.logged(r, "Remove own domain "+domain+" of instance "+project, func(ctx context.Context) error {
		return s.OwnDomains.Remove(ctx, project, domain)
	})
}

// forgetOwnCloudflare is for a person who was removed. The owner gets to know what only that person can delete.
func (s *server) forgetOwnCloudflare(r *http.Request, p accounts.Person) {
	left, err := s.OwnDomains.RemovePerson(context.WithoutCancel(r.Context()), p.ID)
	switch {
	case err != nil:
		s.event(r, store.Alert, "The Cloudflare account of "+p.Name+" is not removed yet. The VPS will keep trying: "+err.Error(), false)
	case left != "":
		s.event(r, store.Action, "Removed the Cloudflare account of "+p.Name+". This is for them: "+left, true)
	}
}

// NamesOfOwner tells which names only the owner of the VPS gives away: all in their domains at Cloudflare and below the main
// domain, and those that are in use, also while Cloudflare is not connected.
func NamesOfOwner(cloud interface{ State() cloudflare.State }, webs interface {
	Base() string
	Taken() []string
}, home interface{ State() dyndns.State }) func(name string) bool {
	return func(name string) bool {
		var zones []string
		for _, z := range cloud.State().Zones {
			zones = append(zones, z.Name)
		}
		if base := webs.Base(); base != "" {
			zones = append(zones, base)
		}
		return name == home.State().Name || slices.Contains(webs.Taken(), name) ||
			slices.ContainsFunc(zones, func(zone string) bool { return name == zone || strings.HasSuffix(name, "."+zone) })
	}
}
