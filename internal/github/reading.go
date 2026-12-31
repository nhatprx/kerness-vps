package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/project"
)

const (
	errGone  = project.InputError("The GitHub account that this repository was chosen with is not connected any more, so new commits do not come. Choose the repository again")
	errOver  = project.InputError("GitHub ended the connection of the account that this repository was chosen with, so new commits do not come. That person connects GitHub again, or somebody else chooses the repository")
	errTaken = project.InputError("Another repository has this name at GitHub now. Choose the repository again")
)

// errWithdrawn is for when the account or the App may not read a repository. GitHub does not say which.
func errWithdrawn(name string) error {
	return project.InputError("GitHub does not let the VPS read " + name + ", so new commits do not come. Choose it at GitHub for the GitHub App of the VPS, and check that your account can still see it there")
}

// Grant says with whose account a repository was chosen. It is worth nothing by itself: each time that the VPS needs a new
// token, GitHub is asked again whether this person can see the repository.
type Grant struct {
	Person     string `json:"person"`
	Repository int64  `json:"repository"` // its ID. Somebody else can get the name of a repository that is gone
}

// access is a token for one repository.
type access struct {
	text, name string // the name of today
	until      time.Time
}

type personKey struct{}

// ForPerson notes who changes an app or a site, because only what this person can see may be read for it.
func ForPerson(ctx context.Context, person string) context.Context {
	return context.WithValue(ctx, personKey{}, person)
}

// Choose returns the grant for a repository that the person of ctx has chosen. An old one for the same repository stays
// while it works, and also when nobody can give a better one: a variable can be changed after GitHub is gone.
func (c *Connection) Choose(ctx context.Context, repository string, old *Grant, isWorking bool) (Grant, error) {
	if c == nil {
		return Grant{}, errNoApp
	}
	if old != nil && isWorking && c.holds(*old) {
		return *old, nil
	}
	person, _ := ctx.Value(personKey{}).(string)
	g, err := c.grant(ctx, person, repository)
	if err != nil && old != nil {
		return *old, nil
	}
	return g, err
}

func (c *Connection) grant(ctx context.Context, person, repository string) (Grant, error) {
	r, err := c.repository(ctx, person, repository)
	if err != nil {
		return Grant{}, err
	}
	g := Grant{person, r.ID}
	_, err = c.access(ctx, g, repository)
	return g, err
}

func (c *Connection) holds(g Grant) bool {
	a, ok := c.account(g.Person)
	return ok && !a.Ended
}

// access returns a token that can read this one repository and nothing else. GitHub ends it after an hour, and it is used
// for almost as long.
func (c *Connection) access(ctx context.Context, g Grant, repository string) (access, error) {
	if !c.holds(g) { // also while a token would still work
		if _, ok := c.account(g.Person); ok {
			return access{}, errOver
		}
		return access{}, errGone
	}
	c.mu.Lock()
	found := c.tokens[g]
	c.mu.Unlock()
	if time.Now().Before(found.until) {
		return found, nil
	}
	r, err := c.repository(ctx, g.Person, repository)
	switch {
	case errors.Is(err, errNoRepository):
		return access{}, errWithdrawn(repository)
	case errors.Is(err, errEnded):
		return access{}, errOver
	case err != nil:
		return access{}, err
	case r.ID != g.Repository:
		return access{}, errTaken
	}
	app, err := c.app()
	if err != nil {
		return access{}, err
	}
	by, err := app.asApp(time.Now())
	if err != nil {
		return access{}, err
	}
	var installation struct {
		ID int64 `json:"id"`
	}
	if err := c.client.call(ctx, by, http.MethodGet, "/repos/"+r.FullName+"/installation", nil, &installation); err != nil {
		return access{}, c.explainApp(err, repository)
	}
	var made struct {
		Token string    `json:"token"`
		Until time.Time `json:"expires_at"`
	}
	err = c.client.call(ctx, by, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", installation.ID),
		map[string]any{"repository_ids": []int64{g.Repository}, "permissions": map[string]string{"contents": "read"}}, &made)
	if err != nil {
		return access{}, c.explainApp(err, repository)
	}
	if !isPlain(made.Token) {
		return access{}, deploykey.ErrUnreachable
	}
	next := access{made.Token, r.FullName, made.Until.Add(-renewEarly)}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.isGone = false
	if _, ok := c.saved.People[g.Person]; ok { // or it was disconnected meanwhile
		c.tokens[g] = next
	}
	return next, nil
}

// explainApp is about what the App itself was refused.
func (c *Connection) explainApp(err error, repository string) error {
	switch {
	case isRefused(err, http.StatusUnauthorized): // it does not know who asks
		c.mu.Lock()
		defer c.mu.Unlock()
		c.isGone = true
		return errAppGone
	case isRefused(err, http.StatusNotFound, http.StatusForbidden, http.StatusUnprocessableEntity):
		return errWithdrawn(repository)
	}
	return err
}

// Reader reads a repository with a grant, as deploykey.Repository does with a key.
type Reader struct {
	from  *Connection
	grant *Grant
	name  string
	MaxMB int // for each file that git writes, as in deploykey.Repository
}

// Reader is for a grant that Choose has given out, or nil when there is none any more.
func (c *Connection) Reader(g *Grant, repository string) Reader {
	return Reader{from: c, grant: g, name: repository}
}

func (r Reader) Newest(ctx context.Context, branch string) (commit string, err error) {
	err = r.read(ctx, func(from deploykey.Repository) error {
		commit, err = from.Newest(ctx, branch)
		return err
	})
	return commit, err
}

func (r Reader) Code(ctx context.Context, dir, branch, folder string) (code deploykey.Code, err error) {
	err = r.read(ctx, func(from deploykey.Repository) error {
		code, err = from.Code(ctx, dir, branch, folder)
		return err
	})
	return code, err
}

// read tries once more with a new token when GitHub refuses the one that is kept. If the permission is gone, asking for
// that token finds out why.
func (r Reader) read(ctx context.Context, work func(deploykey.Repository) error) error {
	if r.from == nil {
		return errNoApp
	}
	if r.grant == nil {
		return errGone
	}
	for try := 1; ; try++ {
		a, err := r.from.access(ctx, *r.grant, r.name)
		if err != nil {
			return err
		}
		from := deploykey.Installed(r.from.client.at.Web, a.name, a.text)
		from.MaxMB = r.MaxMB
		err = work(from)
		if !errors.Is(err, deploykey.ErrRefused) {
			return err
		}
		if try == 2 {
			return errWithdrawn(r.name)
		}
		r.from.mu.Lock()
		delete(r.from.tokens, *r.grant)
		r.from.mu.Unlock()
	}
}

// Repository is for reading a repository once for a person, without an app or a site.
func (c *Connection) Repository(ctx context.Context, person, name string) (Reader, error) {
	if c == nil {
		return Reader{}, errNoApp
	}
	g, err := c.grant(ctx, person, name)
	return c.Reader(&g, name), err
}
