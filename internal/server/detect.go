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
