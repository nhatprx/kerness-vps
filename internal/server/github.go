package server

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"vps-control/internal/domains"
	"vps-control/internal/github"
	"vps-control/internal/store"
	"vps-control/internal/tunnel"
)

// The GitHub App belongs to the owner, and the account that is connected with it to each person. What a person may choose
// is decided at GitHub, by asking with their own account, see package github.

// gitHubForms goes into the policy where the owner is: the App is made by sending a form to GitHub.
const gitHubForms = " https://github.com"

// gitHubReturn is where GitHub sends the browser, see passOn.
func gitHubReturn(w http.ResponseWriter, r *http.Request) {
	passOn(w, r, "/#github/return?", "code", "state", "error")
}

// passOn gives the answer of another website on to our own page. The strict cookie does not come along from there, so there
// is no session, and this can do nothing else.
func passOn(w http.ResponseWriter, r *http.Request, page string, names ...string) {
	answer, known := url.Values{}, r.URL.Query()
	for _, name := range names {
		if value := known.Get(name); value != "" && len(value) <= 2<<10 {
			answer.Set(name, value)
		}
	}
	// Not http.Redirect, which also writes the address into a page.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", page+answer.Encode())
	w.WriteHeader(http.StatusSeeOther)
}

// gitHubAddresses are all to which GitHub may send somebody back: vps-connect, and the doors that are on.
func (s *server) gitHubAddresses() []string {
	list := []string{github.Local}
	for _, door := range []string{domains.OwnerDoor, domains.DevDoor} {
		if name := s.Domains.DoorName(door); name != "" {
			list = append(list, "https://"+name+github.ReturnPath)
		}
	}
	return list
}

// gitHubAddress is the one of the page that sent a request, or "" when GitHub cannot know it.
func gitHubAddress(r *http.Request) string {
	if _, ok := visitOf(r); ok {
		return "https://" + r.Host + github.ReturnPath
	}
	if r.Host == tunnel.LocalHost {
		return github.Local
	}
	return ""
}

func (s *server) gitHubState(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.GitHub.State(visitor(r).ID, visitor(r).IsOwner(), s.gitHubAddresses()), nil
}

func (s *server) makeGitHubApp(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Organization string `json:"organization"` // "" for the owner's own account
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.GitHub.MakeApp(visitor(r).ID, currentSession(r).key, strings.TrimSpace(in.Organization), gitHubAddress(r), s.gitHubAddresses())
}

func (s *server) removeGitHubApp(_ http.ResponseWriter, r *http.Request) (any, error) {
	left := ""
	err := s.logged(r, "Remove the GitHub App", func(ctx context.Context) (err error) {
		left, err = s.GitHub.RemoveApp(ctx)
		return err
	})
	return map[string]string{"page": left}, err
}

// gitHubAddressesAdded is for the owner, who has added the missing ones at GitHub.
func (s *server) gitHubAddressesAdded(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.GitHub.AddAddresses(context.WithoutCancel(r.Context()), s.gitHubAddresses()); err != nil {
		return nil, err
	}
	return s.gitHubState(w, r)
}

func (s *server) signInToGitHub(_ http.ResponseWriter, r *http.Request) (any, error) {
	address, returns, err := s.GitHub.SignIn(visitor(r).ID, currentSession(r).key, gitHubAddress(r))
	if err != nil {
		return nil, err
	}
	return map[string]any{"url": address, "returns": returns}, nil
}

// finishGitHub ends both ways to GitHub. The one for the App only begins at a route of the owner, in the same session.
func (s *server) finishGitHub(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Address string `json:"address"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	person := visitor(r).ID
	isApp, err := s.GitHub.Finish(r.Context(), person, currentSession(r).key, in.Address)
	if err != nil {
		return nil, err
	}
	if _, ok := s.Accounts.Find(person); !ok { // removed while GitHub answered, and nobody else would end this
		return nil, cmp.Or(s.GitHub.Disconnect(context.WithoutCancel(r.Context()), person), error(errNotSignedIn))
	}
	message := "Made the GitHub App of the VPS"
	if state := s.GitHub.State(person, false, nil); !isApp && state.Account != nil {
		message = "Connected the GitHub account " + state.Account.Login
	}
	s.event(r, store.Auth, message, true)
	return s.gitHubState(w, r)
}

func (s *server) disconnectGitHub(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.logged(r, "Disconnect GitHub account", func(ctx context.Context) error {
		return s.GitHub.Disconnect(ctx, visitor(r).ID)
	})
}

func (s *server) gitHubRepositories(_ http.ResponseWriter, r *http.Request) (any, error) {
	page, _ := strconv.Atoi(r.FormValue("page")) // 0 is the first
	return s.GitHub.Repositories(r.Context(), visitor(r).ID, r.FormValue("search"), page, r.FormValue("refresh") != "")
}

func (s *server) gitHubBranches(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.GitHub.Branches(r.Context(), visitor(r).ID, r.FormValue("repository"), r.FormValue("search"))
}

// asVisitor notes for apps and sites whose repositories may be chosen.
func asVisitor(ctx context.Context, r *http.Request) context.Context {
	return github.ForPerson(ctx, visitor(r).ID)
}
