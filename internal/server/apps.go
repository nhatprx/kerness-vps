package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"vps-control/internal/accounts"
	"vps-control/internal/apps"
	"vps-control/internal/deploykey"
	"vps-control/internal/detect"
	"vps-control/internal/project"
)

// Apps are what projects run from GitHub.
type Apps interface {
	Exists(project string) bool
	Get(project string) apps.View
	Save(ctx context.Context, project string, c apps.Config, env map[string]*string) error
	SetEnv(ctx context.Context, project string, env map[string]string) error
	Deploy(ctx context.Context, project string) error
	GoTo(ctx context.Context, project string, version int) error
	Disconnect(ctx context.Context, project string) error
	Forget(project string) error
	Detect(ctx context.Context, person, project string, s apps.Source) (detect.Answer, error)
	Log(project string, deployment int) (string, error)
	Output(ctx context.Context, project string) (string, error)
	AddDatabase(ctx context.Context, project, kind string) error
	DropDatabase(ctx context.Context, project, kind string) error
}

// manager is for what equals a terminal in the project: whoever can push code there has all rights in it.
var manager = onProject(accounts.Manage)

// changeApp keeps the project for one change of its app, and asks the rule again.
func (s *server) changeApp(r *http.Request, label string, work func(ctx context.Context, name string) error) (any, error) {
	name := r.PathValue("project")
	release, err := s.hold(r, name, manager)
	if err != nil {
		return nil, err
	}
	defer release()
	return nil, appError(r, s.logged(r, fmt.Sprintf(label, name), func(ctx context.Context) error { return work(ctx, name) }))
}

// appError keeps what an error says about the VPS away from members. The owner finds it in the events.
func appError(r *http.Request, err error) error {
	if err == nil || seesVPS(r) || errors.As(err, new(project.InputError)) || errors.As(err, new(failure)) {
		return err
	}
	for _, known := range []error{deploykey.ErrDenied, deploykey.ErrRefused, deploykey.ErrNotPublic, deploykey.ErrNotGitHub, deploykey.ErrUnreachable, deploykey.ErrTooLarge} {
		if errors.Is(err, known) {
			return err
		}
	}
	return errors.New("This did not work. Tell the owner of the VPS, who sees why in the events")
}

func (s *server) app(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Apps.Get(r.PathValue("project")), nil
}

func (s *server) saveApp(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		apps.Config
		Env map[string]*string `json:"env"` // null keeps the stored value
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if agentOf(r) != nil {
		now := s.Apps.Get(r.PathValue("project"))
		if err := mayRead(r, throughGitHub(now.Config), throughGitHub(in.Config)); err != nil {
			return nil, err
		}
		in.Env = keepVariables(now.Env, in.Env)
	}
	return s.changeApp(r, "Change the app of instance %s", func(ctx context.Context, name string) error {
		return s.Apps.Save(asVisitor(ctx, r), name, in.Config, in.Env)
	})
}

func (s *server) disconnectApp(_ http.ResponseWriter, r *http.Request) (any, error) {
	if err := confirmed(r, r.PathValue("project"), "The instance name you typed does not match"); err != nil {
		return nil, err
	}
	return s.changeApp(r, "Remove the app of instance %s", s.Apps.Disconnect)
}

func confirmed(r *http.Request, want, otherwise string) error {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Confirm != want {
		return badRequest(otherwise)
	}
	return nil
}

func (s *server) deployApp(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.changeApp(r, "Deploy the app of instance %s", s.Apps.Deploy)
}

func (s *server) goToVersion(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Version int `json:"version"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.changeApp(r, "Go to version "+strconv.Itoa(in.Version)+" of the app of instance %s", func(ctx context.Context, name string) error {
		return s.Apps.GoTo(ctx, name, in.Version)
	})
}

func (s *server) appLog(_ http.ResponseWriter, r *http.Request) (any, error) {
	number, _ := strconv.Atoi(r.FormValue("deployment")) // 0 does not exist
	text, err := s.Apps.Log(r.PathValue("project"), number)
	return logText{text}, appError(r, err)
}

func (s *server) appOutput(_ http.ResponseWriter, r *http.Request) (any, error) {
	text, err := s.Apps.Output(r.Context(), r.PathValue("project"))
	return logText{text}, appError(r, err)
}

func (s *server) addDatabase(_ http.ResponseWriter, r *http.Request) (any, error) {
	kind := r.PathValue("database")
	return s.changeApp(r, "Add a database to instance %s", func(ctx context.Context, name string) error {
		return s.Apps.AddDatabase(ctx, name, kind)
	})
}

func (s *server) dropDatabase(_ http.ResponseWriter, r *http.Request) (any, error) {
	kind := r.PathValue("database")
	if err := confirmed(r, kind, "The name of the database you typed does not match"); err != nil {
		return nil, err
	}
	return s.changeApp(r, "Delete a database of instance %s", func(ctx context.Context, name string) error {
		return s.Apps.DropDatabase(ctx, name, kind)
	})
}
