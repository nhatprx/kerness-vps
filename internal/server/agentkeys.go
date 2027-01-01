package server

import (
	"context"
	"net/http"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/agentkeys"
	"vps-control/internal/sites"
	"vps-control/internal/store"
)

// These are for people. No key can see, make or take back keys.

func (s *server) agentKeys(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.AgentKeys.Of(visitor(r).ID), nil
}

// makeAgentKey asks for the password, because a key can outlive the session. The answer is the only place where the key is.
func (s *server) makeAgentKey(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name          string   `json:"name"`
		Days          int      `json:"days"`
		All           bool     `json:"all"`
		Projects      []string `json:"projects"`
		MayCreate     bool     `json:"mayCreate"`
		MayReadGitHub bool     `json:"mayReadGitHub"`
		Password      string   `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.MayCreate && !developer(visitor(r), r) && !visitor(r).IsMaker() {
		return nil, badRequest("You cannot make instances, so your keys cannot either. Ask the owner of the VPS")
	}
	want := agentkeys.Key{Name: in.Name, Person: visitor(r).ID, All: in.All, Projects: in.Projects, MayCreate: in.MayCreate, MayReadGitHub: in.MayReadGitHub}
	if err := s.checkProjects(r, want); err != nil {
		return nil, err
	}
	if _, err := s.verifyAgain(r, in.Password); err != nil {
		return nil, err
	}
	made, secret, err := s.AgentKeys.Make(want, in.Days)
	if err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Made the key "+made.Name+" for an agent, until "+time.UnixMilli(made.Until).UTC().Format(time.DateOnly), true)
	return map[string]any{"key": secret, "made": made}, nil
}

// checkProjects refuses names of projects, sites and functions that the key could not be used for.
func (s *server) checkProjects(r *http.Request, want agentkeys.Key) error {
	if len(want.Projects) == 0 {
		return nil
	}
	list, err := s.Projects.List(r.Context())
	if err != nil {
		return err
	}
	for _, name := range want.Projects {
		p := visitor(r)
		isTheirs := list.Has(name) && p.May(accounts.Manage, name) || s.StaticSites.Exists(name) && p.MaySite(accounts.Manage, name) || s.Functions.Exists(name) && p.OwnsFunction(s.Functions.PersonOf(name))
		if !isTheirs || !s.covers(want, p, name) {
			return badRequest("A key can only be for instances of yours, or those that you may manage")
		}
	}
	return nil
}

func (s *server) removeAgentKey(_ http.ResponseWriter, r *http.Request) (any, error) {
	gone, err := s.AgentKeys.Remove(visitor(r).ID, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	s.requests.checkAgain()
	s.event(r, store.Auth, "Deleted the key "+gone.Name+" for an agent", true)
	return nil, nil
}

// keyView is what an agent learns about its key.
type keyView struct {
	Name          string           `json:"name"`
	Person        string           `json:"person"`
	Until         time.Time        `json:"until"`
	MayCreate     bool             `json:"mayCreate"`
	MayReadGitHub bool             `json:"mayReadGitHub"`
	All           bool             `json:"all"`
	Projects      []string         `json:"projects"`
	Limits        *accounts.Limits `json:"limits"` // null for none
	Used          *accounts.Limits `json:"used"`
	// FunctionLimits are apart from those. FunctionsUsed is how many there are.
	FunctionLimits *accounts.FunctionLimits `json:"functionLimits"`
	FunctionsUsed  int                      `json:"functionsUsed"`
}

func (s *server) ownKey(_ http.ResponseWriter, r *http.Request) (any, error) {
	key, p := agentOf(r), visitor(r)
	if key == nil {
		return nil, badRequest("This is only for keys of agents")
	}
	v := keyView{Name: key.Name, Person: p.Name, Until: time.UnixMilli(key.Until).UTC(), MayCreate: key.MayCreate && (developer(p, r) || p.IsMaker()), MayReadGitHub: key.MayReadGitHub, All: key.All, Projects: key.Projects}
	v.Limits, v.Used = s.myLimits(r.Context(), p)
	if v.FunctionsUsed = s.Functions.Count(p.ID); !p.IsOwner() {
		v.FunctionLimits = new(p.MayFunctions())
	}
	return v, nil
}

// setVariables only adds and changes. What is not named stays, and no value ever comes back.
func (s *server) setVariables(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Env map[string]string `json:"env"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.changeApp(r, "Set variables of the app of instance %s", func(ctx context.Context, name string) error {
		return s.Apps.SetEnv(ctx, name, in.Env)
	})
}

// keepVariables adds the variables that a key has left out: it may not delete any, and would do so by accident.
func keepVariables(there []string, env map[string]*string) map[string]*string {
	all := map[string]*string{}
	for _, variable := range there {
		all[variable] = nil
	}
	for variable, value := range env {
		if _, isThere := all[variable]; value != nil || !isThere {
			all[variable] = value
		}
	}
	return all
}

func (s *server) siteNow(name string) sites.View {
	for _, one := range s.StaticSites.List() {
		if one.Name == name {
			return one
		}
	}
	return sites.View{}
}

func readByGitHub(c sites.Config) []string {
	if c.Via == "" {
		return nil
	}
	return []string{c.Repository}
}
