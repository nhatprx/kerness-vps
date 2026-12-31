package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"vps-control/internal/accounts"
	"vps-control/internal/cloudflare"
	"vps-control/internal/domains"
	"vps-control/internal/sites"
)

// Domains leads domain names to the web apps in projects, to the static sites and more.
type Domains interface {
	State() domains.State
	Set(ctx context.Context, d domains.Domain, takeOver bool) error
	Remove(ctx context.Context, d domains.Domain) error
	RemoveAll(ctx context.Context, of domains.Domain) error
	Publish(ctx context.Context, base string, of domains.Domain, others []string) (name, wanted string, err error)
	Unpublish(ctx context.Context, of domains.Domain) error
	MoveAutomatic(ctx context.Context, base string, others []string) error
	Accepts(ctx context.Context, client cloudflare.Client, zones []cloudflare.Zone) error
	Repair(ctx context.Context) error
	Disconnect(ctx context.Context) (left []string, err error)
	Doors
}

// takeOver is the answer to the question whether a name of another VPS shall lead here.
type takeOver struct {
	TakeOver bool `json:"takeOver"`
}

func (s *server) domains(_ http.ResponseWriter, r *http.Request) (any, error) {
	state := s.Domains.State()
	if p := visitor(r); !p.IsOwner() {
		state.Domains = slices.DeleteFunc(state.Domains, func(d domains.Domain) bool { return !maySee(p, d) })
		if state.Error != nil { // names the parts of the VPS, and perhaps the domains of others
			state.Error = new("Domains do not work right now. Tell the owner of the VPS")
		}
	}
	return state, nil
}

func maySee(p accounts.Person, d domains.Domain) bool {
	return d.Project != "" && p.May(accounts.View, d.Project) || d.Site != "" && p.MaySite(accounts.View, d.Site)
}

func (s *server) setDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Port int `json:"port"`
		takeOver
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	d := domains.Domain{Name: r.PathValue("domain"), Project: r.PathValue("project"), Port: in.Port}
	return nil, s.logged(r, fmt.Sprintf("Connect %s to port %d of project %s", d.Name, d.Port, d.Project), func(ctx context.Context) error {
		return s.Domains.Set(ctx, d, in.TakeOver)
	})
}

func (s *server) removeDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	project, name := r.PathValue("project"), r.PathValue("domain")
	return nil, s.logged(r, "Remove domain "+name+" of project "+project, func(ctx context.Context) error {
		return s.Domains.Remove(ctx, domains.Domain{Name: name, Project: project})
	})
}

func (s *server) setSiteDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in takeOver
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	d := domains.Domain{Name: r.PathValue("domain"), Site: r.PathValue("name")}
	if !s.StaticSites.Exists(d.Site) {
		return nil, sites.ErrMissing
	}
	return nil, s.logged(r, fmt.Sprintf("Connect %s to site %s", d.Name, d.Site), func(ctx context.Context) error {
		return s.Domains.Set(ctx, d, in.TakeOver)
	})
}

func (s *server) removeSiteDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	site, name := r.PathValue("name"), r.PathValue("domain")
	return nil, s.logged(r, "Remove domain "+name+" of site "+site, func(ctx context.Context) error {
		return s.Domains.Remove(ctx, domains.Domain{Name: name, Site: site})
	})
}
