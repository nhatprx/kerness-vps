package server

import (
	"context"
	"errors"
	"net/http"

	"vps-control/internal/accounts"
	"vps-control/internal/domains"
	"vps-control/internal/project"
	"vps-control/internal/store"
	"vps-control/internal/system"
	"vps-control/internal/traffic"
)

type Projects interface {
	List(ctx context.Context) (project.List, error)
	IsBusy() bool
	Create(ctx context.Context, name, image string, limits project.Limits) error
	Configure(ctx context.Context, name string, limits project.Limits) error
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
	Restart(ctx context.Context, name string) error
	Delete(ctx context.Context, name string) error
	SetStorage(ctx context.Context, name string, on bool) error
	SetPool(ctx context.Context, name string, on bool) error
	Shell(ctx context.Context, name string) (command []string, err error)
	Put(ctx context.Context, name string, part project.Part) error
	OpenView(ctx context.Context, name string, port int) error
}

func (s *server) listProjects(_ http.ResponseWriter, r *http.Request) (any, error) {
	list, err := s.Projects.List(r.Context())
	if err != nil {
		return nil, err
	}
	if key := agentOf(r); key != nil {
		return s.viewForAgent(*key, visitor(r), list), nil
	}
	return s.viewProjects(visitor(r), list), nil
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
	if err := s.mayStill(r, developer); err != nil {
		return nil, err
	}
	if err := checkName(in.Name, project.ErrBadName); err != nil {
		return nil, err
	}
	note := ""
	err := s.logged(r, "Create instance "+in.Name, func(ctx context.Context) (err error) {
		if !visitor(r).IsOwner() {
			note, err = s.createOwn(r, in.Name, in.Image, in.Limits)
			return err
		}
		var release func()
		if note, release, err = s.newName(r, in.Name); err != nil {
			return err
		}
		defer release()
		if err := s.forgetMissing(ctx, in.Name); err != nil {
			return err
		}
		return s.Projects.Create(ctx, in.Name, in.Image, in.Limits)
	})
	if key := agentOf(r); err == nil && key != nil {
		err = s.AgentKeys.Include(key.ID, in.Name)
	}
	return created{true, note}, forAgent(r, err)
}

func (s *server) configureProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in project.Limits
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name := r.PathValue("project")
	return nil, s.logged(r, "Change resources of instance "+name, func(ctx context.Context) error {
		if !visitor(r).IsOwner() {
			return s.configureOwn(r, name, in)
		}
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
	if !ok || agentOf(r) != nil && in.Verb == "stop" { // that takes a website away, and nobody needs it to deploy
		return nil, badRequest("This action is not valid")
	}
	if err := s.mayStill(r, onProject(accounts.Manage)); err != nil {
		return nil, err
	}
	name := r.PathValue("project")
	return nil, forAgent(r, s.logged(r, verbLabel[in.Verb]+" instance "+name, func(ctx context.Context) error { return act(ctx, name) }))
}

func (s *server) deleteProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name := r.PathValue("project")
	if in.Confirm != name {
		return nil, badRequest("The instance name you typed does not match")
	}
	release, err := s.hold(r, name, ownProject)
	if err != nil {
		return nil, err
	}
	defer release() // when nothing of it is left that a new one of this name could get
	if err := s.logged(r, "Delete instance "+name, func(ctx context.Context) error { return s.Projects.Delete(ctx, name) }); err != nil {
		return nil, err
	}
	if err := s.Accounts.ForgetProject(name); err != nil {
		s.event(r, store.Alert, "Permissions on "+name+": "+err.Error(), false)
	}
	if err := s.AgentKeys.ForgetProject(name); err != nil {
		s.event(r, store.Alert, "Keys for agents of "+name+": "+err.Error(), false)
	}
	if err := s.Apps.Forget(name); err != nil {
		s.event(r, store.Alert, "The app of "+name+": "+err.Error(), false)
	}
	if err := s.Stats.Forget(traffic.OfProject, name); err != nil {
		s.event(r, store.Alert, "The statistics of "+name+": "+err.Error(), false)
	}
	if err := s.OwnDomains.RemoveProject(name); err != nil {
		s.event(r, store.Alert, "The domains of "+name+": "+err.Error(), false)
	}
	s.requests.checkAgain()
	// The project is gone either way, so these are reported on their own.
	if err := s.PoolAccess.Gone(context.WithoutCancel(r.Context()), name); err != nil {
		s.event(r, store.Alert, err.Error(), false)
	}
	if err := s.Domains.RemoveAll(context.WithoutCancel(r.Context()), domains.Domain{Project: name}); err != nil {
		s.event(r, store.Alert, "Domains of "+name+": "+err.Error(), false)
	}
	return nil, nil
}

// setProjectPool also makes the key, which is in the answer and nowhere else.
func (s *server) setProjectPool(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		On *bool `json:"on"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.On == nil {
		return nil, badRequest("The data sent is not valid")
	}
	name := r.PathValue("project")
	label := "Turn off Agent Pool in instance " + name
	if *in.On {
		label = "Turn on Agent Pool in instance " + name
	}
	var key string
	err := s.logged(r, label, func(ctx context.Context) (err error) {
		key, err = s.PoolAccess.Use(ctx, name, *in.On)
		return err
	})
	if err != nil || key == "" {
		return nil, err
	}
	return map[string]string{"key": key}, nil
}

// forgetMissing makes sure that a new project does not start with the rights on a former one of the same name, its app or its statistics, for
// example one that was deleted outside of the dashboard.
func (s *server) forgetMissing(ctx context.Context, name string) error {
	if err := checkName(name, project.ErrBadName); err != nil {
		return err // the name is about to be a part of the path of files that go
	}
	list, err := s.Projects.List(ctx)
	if err != nil || list.Has(name) {
		return err
	}
	return errors.Join(s.Accounts.ForgetProject(name), s.Apps.Forget(name), s.OwnDomains.RemoveProject(name), s.Stats.Forget(traffic.OfProject, name), s.AgentKeys.ForgetProject(name))
}
