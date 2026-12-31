// Package github lets people choose their repositories from a list. The owner makes one GitHub App for the VPS, everybody
// connects their own GitHub account with it, and chooses at GitHub what the App may read.
//
// Two things have to be true before the VPS reads a repository for somebody: GitHub lets the account of that person see it,
// and the App is installed for it. The first is asked with a token of the person, never decided here. So nobody gets at the
// repositories of others by naming them, although all share the App.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"vps-control/internal/disk"
	"vps-control/internal/project"
)

const (
	// File in the data folder. It is not in the backups: with the key in it, whoever gets a copy could read every repository
	// that anybody has allowed, for as long as the App exists. After a restore, the owner makes a new App, and people connect
	// again. Apps and sites then go on by themselves.
	File = "github.json"

	// Via is how a source says that it is read by this package.
	Via = "github"

	// Local is where GitHub sends the browser of a computer with vps-connect. Any other browser that GitHub cannot send back
	// shows an address that does not load, and the person copies it.
	Local      = "http://localhost:8787" + ReturnPath
	ReturnPath = "/github"

	renewEarly  = 5 * time.Minute  // before a token ends
	closeWithin = 15 * time.Second // less than systemd gives the dashboard to stop
)

const (
	errNoApp        = project.InputError("The VPS has no GitHub App yet. The owner of the VPS makes it on the page GitHub")
	errHasApp       = project.InputError("The VPS has a GitHub App already. Remove it first")
	errNotConnected = project.InputError("Connect your GitHub account first")
	errEnded        = project.InputError("GitHub ended the connection. Connect GitHub again")
	errAppGone      = project.InputError("GitHub does not know the App of this VPS any more. The owner of the VPS removes it on the page GitHub, and makes a new one")
	errPaused       = project.InputError("An update of the VPS is not finished yet. Try again in a minute")
)

// Endpoints are where GitHub answers. Only tests use others than Real.
type Endpoints struct{ API, Web string }

var Real = Endpoints{API: "https://api.github.com", Web: "https://github.com"}

// App is the GitHub App of this VPS.
type App struct {
	Slug      string    `json:"slug"` // its name in addresses
	Name      string    `json:"name"`
	Owner     string    `json:"owner"`
	IsOfTeam  bool      `json:"isOfTeam"` // the owner is an organization
	ClientID  string    `json:"clientId"`
	Secret    string    `json:"secret"`
	Key       string    `json:"key"`
	Addresses []string  `json:"addresses"` // where GitHub may send people back to
	Since     time.Time `json:"since"`
}

// account is what a person allowed.
type account struct {
	Login   string    `json:"login"`
	Access  string    `json:"access,omitempty"`
	Expires time.Time `json:"expires,omitzero"` // zero when it does not end
	Refresh string    `json:"refresh,omitempty"`
	Since   time.Time `json:"since"`
	Ended   bool      `json:"ended,omitempty"`
}

// saved is the content of the file.
type saved struct {
	App    *App               `json:"app,omitempty"`
	People map[string]account `json:"people,omitempty"` // by the ID of a person of the VPS
}

// Connection is the one way in which this VPS uses the App.
type Connection struct {
	file     string
	client   *client
	isPaused func() bool
	notice   func(message string, ok bool)

	busy chan struct{} // holds one entry while the file or a token is being changed. A channel, so that waiting can end

	mu       sync.Mutex
	saved    saved
	trouble  error // with the file, or nil
	isGone   bool  // GitHub does not know the App
	isClosed bool
	attempts map[string]attempt // by their state
	tokens   map[Grant]access
	lists    map[string]*list // by person
}

// Open always gives a connection that can be used. When the file is damaged, State says so, and the owner starts again.
// While isPaused, nothing is renewed: an update that fails brings back the data of before, and with it an old refresh token.
func Open(dir string, at Endpoints, isPaused func() bool, notice func(message string, ok bool)) *Connection {
	c := &Connection{file: filepath.Join(dir, File), client: newClient(at), isPaused: isPaused, notice: notice, busy: make(chan struct{}, 1),
		attempts: map[string]attempt{}, tokens: map[Grant]access{}, lists: map[string]*list{}}
	raw, err := os.ReadFile(c.file)
	if err == nil {
		err = json.Unmarshal(raw, &c.saved)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.saved = saved{}
		c.trouble = errors.New("The connection to GitHub could not be read. Make a new GitHub App") // the reason may quote the file
	}
	return c
}

// lock begins a change. It ends with unlock.
func (c *Connection) lock(ctx context.Context) error {
	select {
	case c.busy <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	c.mu.Lock()
	isClosed := c.isClosed
	c.mu.Unlock()
	var err error
	if isClosed {
		err = errors.New("The dashboard is stopping")
	} else if c.isPaused() {
		err = errPaused
	}
	if err != nil {
		c.unlock()
	}
	return err
}

func (c *Connection) unlock() { <-c.busy }

// Close waits for a renewal that is under way, and allows no other.
func (c *Connection) Close() {
	c.mu.Lock()
	c.isClosed = true
	c.mu.Unlock()
	select {
	case c.busy <- struct{}{}:
		c.unlock()
	case <-time.After(closeWithin):
	}
}

func (c *Connection) app() (App, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.saved.App == nil {
		return App{}, errNoApp
	}
	return *c.saved.App, nil
}

func (c *Connection) account(person string) (account, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.saved.People[person]
	return a, ok
}

// change saves what edit did, and uses it only then. It needs the lock.
func (c *Connection) change(edit func(*saved)) error {
	c.mu.Lock()
	next := saved{c.saved.App, maps.Clone(c.saved.People)}
	c.mu.Unlock()
	if next.People == nil {
		next.People = map[string]account{}
	}
	edit(&next)
	if err := disk.WriteNow(c.file, next); err != nil {
		return fmt.Errorf("Could not save the connection to GitHub: %w", err)
	}
	c.use(next)
	return nil
}

func (c *Connection) use(next saved) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.saved, c.trouble = next, nil
}

// keep is for what GitHub has changed. There is no way back from that, so it is used even when saving fails.
func (c *Connection) keep(person string, a account) {
	edit := func(s *saved) { s.People[person] = a }
	if err := c.change(edit); err != nil {
		c.mu.Lock()
		next := saved{c.saved.App, maps.Clone(c.saved.People)}
		c.mu.Unlock()
		edit(&next)
		c.use(next)
		c.notice(err.Error()+". It works until the dashboard restarts. After that, "+a.Login+" has to connect GitHub again", false)
	}
}

// State is what a person sees. It never contains a token or a key.
type State struct {
	IsReady     bool         `json:"isReady"` // there is an App
	Name        string       `json:"name"`
	InstallPage string       `json:"installPage"` // where people choose what the App may read
	Account     *AccountView `json:"account"`     // of this person, or null
	App         *AppView     `json:"app"`         // only for the owner
	Error       *string      `json:"error"`       // only for the owner
}

type AccountView struct {
	Login string `json:"login"`
	Since int64  `json:"since"`
	Ended bool   `json:"ended"`
}

type AppView struct {
	Owner   string   `json:"owner"`
	Page    string   `json:"page"` // its settings at GitHub
	Since   int64    `json:"since"`
	People  int      `json:"people"`  // who have connected their account
	Missing []string `json:"missing"` // addresses of the dashboard that GitHub does not send anybody back to
}

func (a App) installPage(at Endpoints) string {
	return at.Web + "/apps/" + a.Slug + "/installations/new"
}

func (a App) page(at Endpoints) string {
	if a.IsOfTeam {
		return at.Web + "/organizations/" + a.Owner + "/settings/apps/" + a.Slug
	}
	return at.Web + "/settings/apps/" + a.Slug
}

// State needs the addresses of the dashboard of now, see SignIn.
func (c *Connection) State(person string, isOwner bool, addresses []string) State {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := State{}
	if a, ok := c.saved.People[person]; ok {
		s.Account = &AccountView{a.Login, a.Since.UnixMilli(), a.Ended}
	}
	if app := c.saved.App; app != nil {
		s.IsReady, s.Name, s.InstallPage = true, app.Name, app.installPage(c.client.at)
		if isOwner {
			s.App = &AppView{app.Owner, app.page(c.client.at), app.Since.UnixMilli(), len(c.saved.People), []string{}}
			for _, one := range addresses {
				if !slices.Contains(app.Addresses, one) {
					s.App.Missing = append(s.App.Missing, one)
				}
			}
		}
	}
	if err := c.trouble; isOwner && (err != nil || c.isGone) {
		if err == nil {
			err = errAppGone
		}
		text := err.Error()
		s.Error = &text
	}
	return s
}

// AddAddresses is for when the owner has added them to the App at GitHub. Only a person can do that.
func (c *Connection) AddAddresses(ctx context.Context, addresses []string) error {
	app, err := c.app()
	if err != nil {
		return err
	}
	if err := c.lock(ctx); err != nil {
		return err
	}
	defer c.unlock()
	app.Addresses = slices.Compact(slices.Sorted(slices.Values(slices.Concat(app.Addresses, addresses))))
	return c.change(func(s *saved) { s.App = &app })
}

// RemoveApp forgets the App and all accounts. Apps and sites that read their repository with it go on as they are, but get
// no new commits. GitHub lets only a person delete an App, so left says where.
func (c *Connection) RemoveApp(ctx context.Context) (left string, err error) {
	app, err := c.app()
	if err != nil {
		return "", err
	}
	if err := c.lock(ctx); err != nil {
		return "", err
	}
	defer c.unlock()
	if err := disk.RemoveNow(c.file); err != nil {
		return "", fmt.Errorf("Could not remove the connection to GitHub from the disk: %w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.saved, c.trouble, c.isGone = saved{}, nil, false
	c.attempts, c.tokens, c.lists = map[string]attempt{}, map[Grant]access{}, map[string]*list{}
	return app.page(c.client.at) + "/advanced", nil
}

// Disconnect forgets the account of a person, and ends the token at GitHub if that answers. The App stays installed there:
// others of the same organization may use it.
func (c *Connection) Disconnect(ctx context.Context, person string) error {
	old, ok := c.account(person)
	if !ok {
		return nil
	}
	if err := c.lock(ctx); err != nil {
		return err
	}
	defer c.unlock()
	if err := c.change(func(s *saved) { delete(s.People, person) }); err != nil {
		return err
	}
	c.forget(person)
	c.revoke(ctx, old)
	return nil
}

// forget drops what was read with the account of a person.
func (c *Connection) forget(person string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.lists, person)
	maps.DeleteFunc(c.tokens, func(g Grant, _ access) bool { return g.Person == person })
	maps.DeleteFunc(c.attempts, func(_ string, a attempt) bool { return a.person == person })
}
