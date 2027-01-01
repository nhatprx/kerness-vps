package server

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"vps-control/internal/domains"
	"vps-control/internal/siteserver"
)

// The name of a project, a site or a function is also its address on the internet, so there is only one of each.

// errNameTaken is what a member hears. It does not say by what: that may be about somebody else.
var errNameTaken = failure{http.StatusConflict, "This name is taken. Choose another one"}

// Names are those of all projects, sites and functions, for domains.Manager.
func Names(projects Projects, sites StaticSites, functions Functions) func(ctx context.Context) ([]string, error) {
	return func(ctx context.Context) (names []string, err error) {
		list, err := projects.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range list.Projects {
			names = append(names, p.Name)
		}
		for _, one := range sites.List() {
			names = append(names, one.Name)
		}
		for _, one := range functions.List("") {
			names = append(names, one.Name)
		}
		return names, nil
	}
}

// naming has the names of what is being made right now. Projects, sites and functions do not know of each other before they exist.
type naming struct {
	mu sync.Mutex
	of map[string]bool
}

func (n *naming) begin(name string) (release func(), ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.of[name] {
		return nil, false
	}
	if n.of == nil {
		n.of = map[string]bool{}
	}
	n.of[name] = true
	return func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		delete(n.of, name)
	}, true
}

// created is the answer when something was made. Note is what could not be found out about its name, or "".
type created struct {
	OK   bool   `json:"ok"`
	Note string `json:"note"`
}

// newName keeps a name until something new has it, and asks whether it is free. release is never nil.
func (s *server) newName(r *http.Request, name string) (note string, release func(), err error) {
	release, ok := s.naming.begin(name)
	if !ok {
		return "", func() {}, errNameTaken
	}
	if !siteserver.ValidName.MatchString(name) { // whoever makes it says what is wrong with it
		return "", release, nil
	}
	note, err = s.Domains.LookUpName(r.Context(), name)
	if err == nil {
		return note, release, nil
	}
	release()
	if errors.As(err, new(domains.TakenError)) && !seesVPS(r) && !domains.IsReserved(name) {
		err = errNameTaken
	}
	return "", func() {}, err
}
