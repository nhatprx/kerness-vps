package server

import (
	"cmp"
	"net/http"

	"vps-control/internal/accounts"
	"vps-control/internal/apps"
	"vps-control/internal/store"
)

// detect says how the code of a repository can be built, before there is anything to build it for.
func (s *server) detect(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		apps.Source
		Project string `json:"project"` // whose deploy key to use
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	person := visitor(r)
	if in.Project != "" && !person.May(accounts.Manage, in.Project) {
		return nil, errNotAllowed
	}
	if key := agentOf(r); key != nil {
		// The project is not in the path here, so nothing has looked at it yet.
		var before []string
		if in.Project != "" {
			if !s.covers(*key, person, in.Project) {
				return nil, errNotForKeys
			}
			before = throughGitHub(s.Apps.Get(in.Project).Config)
		}
		if err := mayRead(r, before, throughGitHub(apps.Config{Repository: in.Repository, Via: in.Via})); err != nil {
			return nil, err
		}
	}
	in.Folder = cmp.Or(in.Folder, ".")
	answer, err := s.Apps.Detect(r.Context(), person.ID, in.Project, in.Source)
	if err != nil {
		told := appError(r, err)
		if told != err {
			s.event(r, store.Action, "Look into a repository: "+err.Error(), false)
		}
		return nil, told
	}
	return answer, nil
}
