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
	// The project is not in the path here, so nothing has looked at it yet. And while the rest of the request came, it may
	// have been deleted and made again by somebody else, whose deploy key is not for this person.
	mayUse := func() error {
		err := s.mayStill(r, func(now accounts.Person, r *http.Request) bool {
			return developer(now, r) && (in.Project == "" || now.May(accounts.Manage, in.Project))
		})
		return cmp.Or(err, s.keyStillCovers(r, in.Project))
	}
	if err := mayUse(); err != nil {
		return nil, err
	}
	if agentOf(r) != nil {
		var before []string
		if in.Project != "" {
			before = throughGitHub(s.Apps.Get(in.Project).Config)
		}
		if err := mayRead(r, before, throughGitHub(apps.Config{Repository: in.Repository, Via: in.Via})); err != nil {
			return nil, err
		}
	}
	in.Folder = cmp.Or(in.Folder, ".")
	answer, err := s.Apps.Detect(r.Context(), visitor(r).ID, in.Project, in.Source)
	if err != nil {
		told := appError(r, err)
		if told != err {
			s.event(r, store.Action, "Look into a repository: "+err.Error(), false)
		}
		return nil, told
	}
	return answer, mayUse() // looking takes a while too
}
