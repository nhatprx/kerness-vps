package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"vps-control/internal/accounts"
	"vps-control/internal/domains"
)

// Domains leads domain names to the web apps in projects.
type Domains interface {
	State() domains.State
	Set(ctx context.Context, d domains.Domain, token string) error
	Remove(ctx context.Context, project, name string) error
	RemoveProject(ctx context.Context, project string) error
	Disconnect(ctx context.Context) error
}

func (s *server) domains(_ http.ResponseWriter, r *http.Request) (any, error) {
	state := s.Domains.State()
	if p := visitor(r); !p.IsOwner() {
		state.Domains = slices.DeleteFunc(state.Domains, func(d domains.Domain) bool { return !p.May(accounts.View, d.Project) })
		if state.Error != nil { // names the parts of the VPS, and perhaps the domains of others
			state.Error = new("Domains do not work right now. Tell the owner of the VPS")
		}
	}
	return state, nil
}

func (s *server) setDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Port  int    `json:"port"`
		Token string `json:"token"` // empty keeps the stored one
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Token != "" && !visitor(r).IsOwner() { // it is the same one for all projects
		return nil, errNotAllowed
	}
	d := domains.Domain{Name: r.PathValue("domain"), Project: r.PathValue("project"), Port: in.Port}
	return nil, s.logged(r, fmt.Sprintf("Connect %s to port %d of project %s", d.Name, d.Port, d.Project), func(ctx context.Context) error {
		return s.Domains.Set(ctx, d, in.Token)
	})
}

func (s *server) removeDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	project, name := r.PathValue("project"), r.PathValue("domain")
	return nil, s.logged(r, "Remove domain "+name+" of project "+project, func(ctx context.Context) error {
		return s.Domains.Remove(ctx, project, name)
	})
}

func (s *server) disconnectDomains(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.logged(r, "Disconnect Cloudflare", s.Domains.Disconnect)
}
