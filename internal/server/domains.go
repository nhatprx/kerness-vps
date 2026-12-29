package server

import (
	"context"
	"fmt"
	"net/http"

	"vps-control/internal/domains"
	"vps-control/internal/sites"
)

// Domains leads domain names to the web apps in projects and to the static sites.
type Domains interface {
	State() domains.State
	Set(ctx context.Context, d domains.Domain, token string) error
	Remove(ctx context.Context, name string) error
	RemoveProject(ctx context.Context, project string) error
	RemoveSite(ctx context.Context, site string) error
	Disconnect(ctx context.Context) error
}

func (s *server) domains(http.ResponseWriter, *http.Request) (any, error) {
	return s.Domains.State(), nil
}

func (s *server) setDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Project string `json:"project"`
		Port    int    `json:"port"`
		Site    string `json:"site"`  // instead of a project and its port
		Token   string `json:"token"` // empty keeps the stored one
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	d := domains.Domain{Name: r.PathValue("name"), Project: in.Project, Port: in.Port, Site: in.Site}
	label := fmt.Sprintf("Connect %s to port %d of project %s", d.Name, d.Port, d.Project)
	if d.Site != "" {
		if d.Project != "" || d.Port != 0 {
			return nil, badRequest("A domain leads to a project or to a site, not to both")
		}
		if !s.StaticSites.Exists(d.Site) {
			return nil, sites.ErrMissing
		}
		label = fmt.Sprintf("Connect %s to site %s", d.Name, d.Site)
	}
	return nil, s.logged(r, label, func(ctx context.Context) error {
		return s.Domains.Set(ctx, d, in.Token)
	})
}

func (s *server) removeDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("name")
	return nil, s.logged(r, "Remove domain "+name, func(ctx context.Context) error { return s.Domains.Remove(ctx, name) })
}

func (s *server) disconnectDomains(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.logged(r, "Disconnect Cloudflare", s.Domains.Disconnect)
}
