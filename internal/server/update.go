package server

import (
	"context"
	"net/http"
	"slices"

	"vps-control/internal/host"
	"vps-control/internal/store"
	"vps-control/internal/update"
)

// Updates brings the VPS to a new version. All of this is for the owner only.
type Updates interface {
	State() (update.State, error)
	IsRunning() bool
	Check(ctx context.Context) error
	Start(ctx context.Context, version string) error
	NewVersion() string
}

// updateView is the state of the VPS, and of the programs on the computer that runs it: null if there never was an agent.
type updateView struct {
	update.State
	Programs *host.Programs `json:"programs"`
}

func (s *server) updateState(http.ResponseWriter, *http.Request) (any, error) {
	state, err := s.Updates.State()
	return updateView{state, s.Windows.Programs()}, err
}

// version is what the devices should have too. It is "" while an update may still go back, because a program on a device
// does not.
func (s *server) version() string {
	state, err := s.Updates.State()
	if err != nil || state.IsRunning {
		return ""
	}
	if state.Run != nil && !slices.Contains([]update.Stage{update.Done, update.Refused, update.Undone}, state.Run.Stage) {
		return "" // cut off, and not taken back yet
	}
	return state.Current
}

// updatePrograms has the computer that runs the VPS look for a new version of its programs. It finds and checks that
// itself. How it went comes with updateState, and as an event.
func (s *server) updatePrograms(_ http.ResponseWriter, r *http.Request) (any, error) {
	err := s.Windows.UpdatePrograms(context.WithoutCancel(r.Context()))
	if err == nil {
		s.event(r, store.Action, "Started the update of the programs on the host computer", true)
	}
	return nil, err
}

// checkUpdate answers with the state even when the check failed, because that says why.
func (s *server) checkUpdate(w http.ResponseWriter, r *http.Request) (any, error) {
	_ = s.Updates.Check(r.Context())
	return s.updateState(w, r)
}

func (s *server) startUpdate(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Version string `json:"version"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.beginUpdate(r.Context(), in.Version); err != nil {
		return nil, err
	}
	s.event(r, store.Action, "Started the update to version "+in.Version, true)
	return s.updateState(w, r)
}

func (s *server) beginUpdate(ctx context.Context, version string) error {
	if s.Projects.IsBusy() {
		return failure{http.StatusConflict, "The VPS is working on an instance. Wait until it is done, then update"}
	}
	if s.StaticSites.IsBuilding() {
		return failure{http.StatusConflict, "The VPS is building a static site. Wait until it is done, then update"}
	}
	// Not for the apps of projects and for functions, which anybody could keep busy who may push there: their deployment begins again.
	if s.Backups.IsBusy() {
		return failure{http.StatusConflict, "A backup or restore is running. Wait until it is done, then update"}
	}
	// Not logged when it is refused: the page shows the reason, and the version may be any text.
	return s.Updates.Start(context.WithoutCancel(ctx), version)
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
