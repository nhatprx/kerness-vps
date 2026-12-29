package server

import (
	"context"
	"net/http"

	"vps-control/internal/project"
	"vps-control/internal/store"
	"vps-control/internal/system"
)

type Projects interface {
	List(ctx context.Context) (project.List, error)
	Create(ctx context.Context, name, image string, limits project.Limits) error
	Configure(ctx context.Context, name string, limits project.Limits) error
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
	Restart(ctx context.Context, name string) error
	Delete(ctx context.Context, name string) error
	SetStorage(ctx context.Context, name string, on bool) error
	Shell(ctx context.Context, name string) (command []string, err error)
}

func (s *server) listProjects(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Projects.List(r.Context())
}

func (s *server) createProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name   string         `json:"name"`
		Image  string         `json:"image"`
		Limits project.Limits `json:"limits"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return nil, s.logged(r, "Create project "+in.Name, func(ctx context.Context) error {
		return s.Projects.Create(ctx, in.Name, in.Image, in.Limits)
	})
}

func (s *server) configureProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in project.Limits
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name := r.PathValue("name")
	return nil, s.logged(r, "Change resources of project "+name, func(ctx context.Context) error {
		return s.Projects.Configure(ctx, name, in)
	})
}

func (s *server) setProjectState(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Verb system.Verb `json:"verb"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	act, ok := map[system.Verb]func(context.Context, string) error{
		"start": s.Projects.Start, "stop": s.Projects.Stop, "restart": s.Projects.Restart,
	}[in.Verb]
	if !ok {
		return nil, badRequest("This action is not valid")
	}
	name := r.PathValue("name")
	return nil, s.logged(r, verbLabel[in.Verb]+" project "+name, func(ctx context.Context) error { return act(ctx, name) })
}

func (s *server) deleteProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name := r.PathValue("name")
	if in.Confirm != name {
		return nil, badRequest("The project name you typed does not match")
	}
	if err := s.logged(r, "Delete project "+name, func(ctx context.Context) error { return s.Projects.Delete(ctx, name) }); err != nil {
		return nil, err
	}
	// The project is gone either way, so this is reported on its own.
	if err := s.Domains.RemoveProject(context.WithoutCancel(r.Context()), name); err != nil {
		s.Monitor.Event(store.Alert, "Domains of "+name+": "+err.Error(), false)
	}
	return nil, nil
}
