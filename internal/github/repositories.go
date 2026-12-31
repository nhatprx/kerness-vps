package github

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/project"
)

const (
	perCall      = 100 // the most that GitHub gives at once
	perPage      = 30  // of our own list
	mostPages    = 30  // of repositories, over all accounts of a person
	mostBranches = 3   // pages. Who has more can search
	listLasts    = 5 * time.Minute
	listRests    = 3 * time.Second // even when a new one is asked for
)

const errNoRepository = project.InputError("GitHub shows no repository with this name to your account. Check the name, and choose the repository for the GitHub App")

// Repository is one that a person can choose.
type Repository struct {
	ID       int64  `json:"-"`
	Name     string `json:"name"` // OWNER/NAME
	Private  bool   `json:"private"`
	Branch   string `json:"branch"` // the main one
	PushedAt int64  `json:"pushedAt"`
}

// Page is a part of the list, the one with the latest push first.
type Page struct {
	Repositories []Repository `json:"repositories"`
	Total        int          `json:"total"` // that fit the search
	Page         int          `json:"page"`  // from 1
	Pages        int          `json:"pages"`
	IsPartial    bool         `json:"isPartial"` // there are more than the VPS reads
}

// list is what a person can choose from. Reading it takes one request for every 100 repositories.
type list struct {
	mu        sync.Mutex // held while it is read, so that typing in the search does that only once
	at        time.Time
	all       []Repository
	isPartial bool
}

type answerRepository struct {
	ID       int64     `json:"id"`
	FullName string    `json:"full_name"`
	Private  bool      `json:"private"`
	Default  string    `json:"default_branch"`
	PushedAt time.Time `json:"pushed_at"`
}

// Repositories returns those that a person can see at GitHub and that the App may read. isFresh asks GitHub again, for
// somebody who has just changed that there.
func (c *Connection) Repositories(ctx context.Context, person, search string, page int, isFresh bool) (Page, error) {
	if _, err := c.usable(person); err != nil {
		return Page{}, err
	}
	c.mu.Lock()
	l := c.lists[person]
	if l == nil {
		l = &list{}
		c.lists[person] = l
	}
	c.mu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if age := time.Since(l.at); age > listLasts || isFresh && age > listRests {
		all, isPartial, err := c.read(ctx, person)
		if err != nil {
			return Page{}, err
		}
		l.at, l.all, l.isPartial = time.Now(), all, isPartial
	}
	found, search := []Repository{}, strings.ToLower(strings.TrimSpace(search))
	for _, one := range l.all {
		if strings.Contains(strings.ToLower(one.Name), search) {
			found = append(found, one)
		}
	}
	pages := max(1, (len(found)+perPage-1)/perPage)
	page = min(max(page, 1), pages)
	from := (page - 1) * perPage
	return Page{slices.Clone(found[from:min(from+perPage, len(found))]), len(found), page, pages, l.isPartial}, nil
}

func (c *Connection) read(ctx context.Context, person string) (all []Repository, isPartial bool, err error) {
	var installed struct {
		Total int `json:"total_count"`
		List  []struct {
			ID        int64   `json:"id"`
			Suspended *string `json:"suspended_at"`
		} `json:"installations"`
	}
	if err := c.ask(ctx, person, fmt.Sprintf("/user/installations?per_page=%d", perCall), &installed); err != nil {
		return nil, false, err
	}
	isPartial = installed.Total > len(installed.List)
	left := mostPages
	for _, one := range installed.List {
		for page := 1; one.Suspended == nil; page++ {
			if left--; left < 0 {
				isPartial = true
				break
			}
			var part struct {
				List []answerRepository `json:"repositories"`
			}
			err := c.ask(ctx, person, fmt.Sprintf("/user/installations/%d/repositories?per_page=%d&page=%d", one.ID, perCall, page), &part)
			if isRefused(err, http.StatusForbidden, http.StatusNotFound) { // gone meanwhile, or the organization wants a sign-in of its own
				break
			}
			if err != nil {
				return nil, false, err
			}
			for _, r := range part.List {
				if deploykey.Check(r.FullName) == nil {
					all = append(all, Repository{ID: r.ID, Name: r.FullName, Private: r.Private, Branch: r.Default, PushedAt: r.PushedAt.UnixMilli()})
				}
			}
			if len(part.List) < perCall {
				break
			}
		}
	}
	slices.SortFunc(all, func(a, b Repository) int {
		return cmp.Or(cmp.Compare(b.PushedAt, a.PushedAt), strings.Compare(a.Name, b.Name))
	})
	return all, isPartial, nil
}

// Branches are those of one repository.
type Branches struct {
	Main      string   `json:"main"`
	Names     []string `json:"names"`
	IsPartial bool     `json:"isPartial"`
}

// Branches returns the branches of a repository, or only those that begin with search.
func (c *Connection) Branches(ctx context.Context, person, repository, search string) (Branches, error) {
	if deploykey.Check(repository) != nil {
		return Branches{}, project.InputError(deploykey.ErrBadRepository.Error())
	}
	if search != "" && deploykey.CheckBranch(search) != nil {
		return Branches{}, project.InputError(deploykey.ErrBadBranch.Error())
	}
	repo, err := c.repository(ctx, person, repository)
	if err != nil {
		return Branches{}, err
	}
	b := Branches{Main: repo.Default, Names: []string{}}
	add := func(name string) {
		if deploykey.CheckBranch(name) == nil {
			b.Names = append(b.Names, name)
		}
	}
	if search != "" {
		var refs []struct {
			Ref string `json:"ref"`
		}
		err := c.ask(ctx, person, "/repos/"+repo.FullName+"/git/matching-refs/heads/"+strings.ReplaceAll(url.PathEscape(search), "%2F", "/")+fmt.Sprintf("?per_page=%d", perCall), &refs)
		if err != nil && !isRefused(err, http.StatusConflict) { // it is empty
			return b, explainRepository(err)
		}
		for _, one := range refs {
			add(strings.TrimPrefix(one.Ref, "refs/heads/"))
		}
		b.IsPartial = len(refs) >= perCall
		return b, nil
	}
	for page := 1; ; page++ {
		var part []struct {
			Name string `json:"name"`
		}
		if err := c.ask(ctx, person, fmt.Sprintf("/repos/%s/branches?per_page=%d&page=%d", repo.FullName, perCall, page), &part); err != nil {
			return b, explainRepository(err)
		}
		for _, one := range part {
			add(one.Name)
		}
		if len(part) < perCall {
			return b, nil
		}
		if page == mostBranches {
			b.IsPartial = true
			return b, nil
		}
	}
}

// repository asks GitHub with the token of a person, so it answers only about what this person can see.
func (c *Connection) repository(ctx context.Context, person, name string) (answerRepository, error) {
	var r answerRepository
	if err := c.ask(ctx, person, "/repos/"+name, &r); err != nil {
		return r, explainRepository(err)
	}
	if deploykey.Check(r.FullName) != nil {
		return r, errNoRepository
	}
	return r, nil
}

func explainRepository(err error) error {
	if isRefused(err, http.StatusNotFound, http.StatusForbidden, http.StatusUnauthorized, http.StatusUnavailableForLegalReasons) {
		return errNoRepository
	}
	return err
}
