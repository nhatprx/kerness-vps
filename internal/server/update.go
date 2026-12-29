package server

import (
	"context"
	"net/http"

	"vps-control/internal/store"
	"vps-control/internal/update"
)

// Updates brings the VPS to a new version. All of this is for the owner only.
type Updates interface {
	State() (update.State, error)
	IsRunning() bool
	Check(ctx context.Context) error
	Start(ctx context.Context, version string) error
	CreateKey() error
	DeleteKey() error
}

func (s *server) updateState(http.ResponseWriter, *http.Request) (any, error) {
	return s.Updates.State()
}

// checkUpdate answers with the state even when the check failed, because that says why.
func (s *server) checkUpdate(_ http.ResponseWriter, r *http.Request) (any, error) {
	_ = s.Updates.Check(r.Context())
	return s.Updates.State()
}

func (s *server) startUpdate(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Version string `json:"version"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if s.Projects.IsBusy() {
		return nil, failure{http.StatusConflict, "The VPS is working on a project. Wait until it is done, then update"}
	}
	if s.StaticSites.IsBuilding() {
		return nil, failure{http.StatusConflict, "The VPS is building a site. Wait until it is done, then update"}
	}
	if s.Backups.IsBusy() {
		return nil, failure{http.StatusConflict, "A backup or restore is running. Wait until it is done, then update"}
	}
	if s.PoolSetup.State(r.Context()).Step != "" {
		return nil, failure{http.StatusConflict, "The VPS is working on Agent Pool. Wait until it is done, then update"}
	}
	// Not logged when it is refused: the page shows the reason, and the version may be any text.
	if err := s.Updates.Start(context.WithoutCancel(r.Context()), in.Version); err != nil {
		return nil, err
	}
	s.event(r, store.Action, "Started the update to version "+in.Version, true)
	return s.Updates.State()
}

func (s *server) createUpdateKey(_ http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.Updates.CreateKey(); err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Created the deploy key for updates", true)
	return s.Updates.State()
}

func (s *server) deleteUpdateKey(_ http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.Updates.DeleteKey(); err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Deleted the deploy key for updates", true)
	return s.Updates.State()
}

// unlessUpdating holds changes back until the update has ended, see Updater.IsRunning.
func (s *server) unlessUpdating(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.URL.Path != "/api/logout" && s.Updates.IsRunning() {
			fail(w, failure{http.StatusServiceUnavailable, "The update is not finished yet. Try again in a minute"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
