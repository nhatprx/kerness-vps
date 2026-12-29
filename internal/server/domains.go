package server

import (
	"context"
	"fmt"
	"net/http"

	"vps-control/internal/domains"
)

// Domains leads domain names to the web apps in projects.
type Domains interface {
	State() domains.State
	Set(ctx context.Context, d domains.Domain, token string) error
	Remove(ctx context.Context, name string) error
	RemoveProject(ctx context.Context, project string) error
	Disconnect(ctx context.Context) error
}

func (s *server) domains(http.ResponseWriter, *http.Request) (any, error) {
	return s.Domains.State(), nil
}

func (s *server) setDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Project string `json:"project"`
		Port    int    `json:"port"`
		Token   string `json:"token"` // empty keeps the stored one
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	d := domains.Domain{Name: r.PathValue("name"), Project: in.Project, Port: in.Port}
	return nil, s.logged(r, fmt.Sprintf("Connect %s to port %d of project %s", d.Name, d.Port, d.Project), func(ctx context.Context) error {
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
