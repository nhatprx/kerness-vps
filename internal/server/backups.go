package server

import (
	"context"
	"net/http"

	"vps-control/internal/backups"
	"vps-control/internal/store"
)

// Backups are snapshots on the VPS and copies outside it.
type Backups interface {
	State(ctx context.Context) (backups.State, error)
	SaveSettings(s backups.Settings) error
	RunNow()
	IsBusy() bool
	Versions(ctx context.Context, kind, name string) (backups.Versions, error)
	TakeSnapshot(ctx context.Context, project string) error
	DeleteSnapshot(ctx context.Context, project, snapshot string) error
	RestoreSnapshot(ctx context.Context, project, snapshot, as string) error
	RestoreCopy(ctx context.Context, project, id, as string) error
	RestoreFolder(ctx context.Context, name, snapshot, id string) error
	RestoreEverything(ctx context.Context) error
	DeleteCopies(ctx context.Context, project string) error
	DeleteFolderCopies(ctx context.Context, name string) error
	Connect(ctx context.Context, p backups.NewPlace) (password string, err error)
	Confirm(ctx context.Context, password string) error
	StartHere() error
	Password() (string, error)
	Test(ctx context.Context) error
	Disconnect(ctx context.Context) error
}

func (s *server) backups(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Backups.State(r.Context())
}

func (s *server) saveBackupSettings(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in backups.Settings
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return nil, s.logged(r, "Change backup settings", func(context.Context) error { return s.Backups.SaveSettings(in) })
}

func (s *server) runBackups(_ http.ResponseWriter, r *http.Request) (any, error) {
	s.Backups.RunNow()
	s.event(r, store.Action, "Start a backup of everything", true)
	return nil, nil
}

func (s *server) projectVersions(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Backups.Versions(r.Context(), "project", r.PathValue("project"))
}

func (s *server) folderVersions(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Backups.Versions(r.Context(), "folder", r.PathValue("name"))
}

func (s *server) takeSnapshot(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("project")
	return nil, s.logged(r, "Take a snapshot of instance "+name, func(ctx context.Context) error { return s.Backups.TakeSnapshot(ctx, name) })
}

func (s *server) deleteSnapshot(_ http.ResponseWriter, r *http.Request) (any, error) {
	name, snapshot := r.PathValue("project"), r.PathValue("snapshot")
	return nil, s.logged(r, "Delete snapshot "+snapshot+" of instance "+name, func(ctx context.Context) error {
		return s.Backups.DeleteSnapshot(ctx, name, snapshot)
	})
}

// version says what to restore from: a snapshot on the VPS or a copy outside.
type version struct {
	Snapshot string `json:"snapshot"`
	Copy     string `json:"copy"`
}

func (v version) check() error {
	if (v.Snapshot == "") == (v.Copy == "") {
		return badRequest("Choose what to restore")
	}
	return nil
}

func (s *server) restoreProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		version
		As      string `json:"as"`      // the same name puts the project back
		Confirm string `json:"confirm"` // the name again, when data that exists now will be lost
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	name := r.PathValue("project")
	if in.Snapshot != "" && in.As == name && in.Confirm != name {
		return nil, badRequest("The instance name you typed does not match")
	}
	label := "Restore instance " + name
	if in.As != name {
		label += " as " + in.As
	}
	note := ""
	err := s.logged(r, label, func(ctx context.Context) (err error) {
		if in.As != name { // a project that comes back under its own name also gets its people back
			var release func()
			if note, release, err = s.newName(r, in.As); err != nil {
				return err
			}
			defer release()
			if err := s.forgetMissing(ctx, in.As); err != nil {
				return err
			}
		}
		restore := func() error {
			if in.Snapshot != "" {
				return s.Backups.RestoreSnapshot(ctx, name, in.Snapshot, in.As)
			}
			return s.Backups.RestoreCopy(ctx, name, in.Copy, in.As)
		}
		if in.As != name {
			return s.PoolAccess.Copy(ctx, name, in.As, in.Copy != "", restore)
		}
		err = restore()
		if err == nil && in.Copy != "" {
			s.PoolAccess.CameBack(ctx, name)
		}
		return err
	})
	return created{true, note}, err
}

func (s *server) restoreFolder(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in version
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	name := r.PathValue("name")
	return nil, s.logged(r, "Restore "+name, func(ctx context.Context) error {
		defer s.PoolAccess.Check(ctx) // the dashboard brings people with it, who have rights on projects
		return s.Backups.RestoreFolder(ctx, name, in.Snapshot, in.Copy)
	})
}

func (s *server) restoreEverything(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.logged(r, "Restore everything from outside the VPS", func(ctx context.Context) error {
		defer s.PoolAccess.AllCameBack(ctx)
		return s.Backups.RestoreEverything(ctx)
	})
}

func (s *server) deleteCopies(_ http.ResponseWriter, r *http.Request) (any, error) {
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
	return nil, s.logged(r, "Delete all outside copies of "+name, func(ctx context.Context) error { return s.Backups.DeleteCopies(ctx, name) })
}

// deleteFolderCopies is for a folder that is not in use any more, such as that of Agent Pool with its sign-ins.
func (s *server) deleteFolderCopies(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Confirm != "delete" {
		return nil, badRequest("Type delete to agree")
	}
	name := r.PathValue("name")
	return nil, s.logged(r, "Delete all outside copies of "+name, func(ctx context.Context) error { return s.Backups.DeleteFolderCopies(ctx, name) })
}

type passwordText struct {
	// Password is "" when the place had backups already, because then the owner has it.
	Password string `json:"password"`
}

func (s *server) connectPlace(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in backups.NewPlace
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	var shown passwordText
	err := s.logged(r, "Connect the place for outside copies", func(ctx context.Context) (err error) {
		shown.Password, err = s.Backups.Connect(ctx, in)
		return err
	})
	return shown, err
}

func (s *server) confirmPassword(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in passwordText
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return nil, s.logged(r, "Confirm the backup password", func(ctx context.Context) error { return s.Backups.Confirm(ctx, in.Password) })
}

func (s *server) startCopies(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.logged(r, "Start new backups at a place that has some", func(context.Context) error { return s.Backups.StartHere() })
}

func (s *server) showPassword(_ http.ResponseWriter, r *http.Request) (any, error) {
	password, err := s.Backups.Password()
	if err == nil {
		s.event(r, store.Auth, "Showed the backup password", true)
	}
	return passwordText{password}, err
}

func (s *server) testPlace(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.Backups.Test(r.Context())
}

func (s *server) disconnectPlace(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.logged(r, "Disconnect the place for outside copies", s.Backups.Disconnect)
}
