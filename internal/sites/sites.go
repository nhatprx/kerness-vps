// Package sites publishes static websites from GitHub: each push is built in a container of its own and goes live
// by itself.
package sites

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"vps-control/internal/deploykey"
	"vps-control/internal/github"
	"vps-control/internal/project"
	"vps-control/internal/siteserver"
)

const (
	keptDeployments = 5  // with their files, so that one can go back
	keptHistory     = 20 // with their logs
	maxSites        = 50
)

type Store interface {
	StaticSites(value any) error
	SetStaticSites(value any) error
}

// Builder runs code that is not to be trusted.
type Builder interface {
	Build(ctx context.Context, b project.Build) error
	CleanBuilds(ctx context.Context) error
}

// Config is what the person decides whose site it is.
type Config struct {
	Name       string `json:"name"`
	Repository string `json:"repository"` // OWNER/NAME at GitHub
	Branch     string `json:"branch"`
	Private    bool   `json:"private"`
	Command    string `json:"command"` // "" publishes the files as they are
	Output     string `json:"output"`  // the folder to publish, "." for all
	SinglePage bool   `json:"singlePage"`
	Via        string `json:"via"` // github.Via, or "" for a deploy key or a public repository
}

type State string

const (
	Waiting  State = "waiting"
	Building State = "building"
	Ready    State = "ready"
	Failed   State = "failed"
)

type Deployment struct {
	Number     int    `json:"number"`
	State      State  `json:"state"`
	Commit     string `json:"commit"`
	Message    string `json:"message"`
	CreatedAt  int64  `json:"createdAt"`
	StartedAt  int64  `json:"startedAt"`
	FinishedAt int64  `json:"finishedAt"`
	Error      string `json:"error"`
	Kept       bool   `json:"kept"` // its files are still here
	Size       int64  `json:"size"` // of these files on the disk, in bytes
	Restarted  bool   `json:"restarted"`
}

type site struct {
	Config
	Env         map[string]string `json:"env"`
	Key         string            `json:"key"`  // the public half
	Seen        string            `json:"seen"` // the newest commit that got a deployment, "" to deploy again
	Live        int               `json:"live"`
	Last        int               `json:"last"`
	Deployments []Deployment      `json:"deployments"` // the newest first
	// Grant is for a repository that comes through the GitHub App. It is never taken from a request.
	Grant *github.Grant `json:"grant,omitempty"`
}

func (s site) clone() site {
	s.Env, s.Deployments = maps.Clone(s.Env), slices.Clone(s.Deployments)
	return s
}

func (s *site) deployment(number int) *Deployment {
	if i := slices.IndexFunc(s.Deployments, func(d Deployment) bool { return d.Number == number }); i >= 0 {
		return &s.Deployments[i]
	}
	return nil
}

// View is a site without its secrets.
type View struct {
	Config
	Env         []string     `json:"env"` // only the names
	Key         string       `json:"key"`
	Live        int          `json:"live"`
	Error       string       `json:"error"` // why the VPS cannot look for new commits
	Deployments []Deployment `json:"deployments"`
	DiskGB      int          `json:"diskGB"` // what it counts for, see share.go
}

const (
	errTaken   = project.InputError("A static site with this name already exists")
	ErrMissing = project.InputError("This instance does not exist")
	ErrBadName = project.InputError("An instance name has lowercase letters, digits and hyphens, starts with a letter, and has at most 30 characters")
)

type Manager struct {
	store   Store
	builder Builder
	dir     string // private: keys and logs
	public  string // what the web server reads
	notice  func(site, message string, ok bool)
	ownerOf func(site string) string // see Share
	room    func(ctx context.Context, site string) (int64, error)
	// repository is where git finds a site. Tests replace it.
	repository func(Config) deploykey.Repository
	GitHub     *github.Connection // nil when there is none, as in many tests

	busy sync.Mutex // one change by a person at a time
	work chan struct{}

	mu     sync.Mutex
	sites  []site
	checks map[string]check
	now    running
	built  map[string]time.Time // when the last build of each person ended
}

// check is how looking for new commits goes.
type check struct {
	next     time.Time
	failures int
	err      error
}

type running struct {
	name string
	stop context.CancelFunc
	done chan struct{}
}

func New(store Store, builder Builder, dir, public string, notice func(site, message string, ok bool)) (*Manager, error) {
	m := &Manager{store: store, builder: builder, dir: dir, public: public, notice: notice, work: make(chan struct{}, 1), checks: map[string]check{}, built: map[string]time.Time{}}
	m.Share(func(string) string { return "" }, func(context.Context, string) (int64, error) { return noLimit, nil })
	m.repository = m.atGitHub
	if err := store.StaticSites(&m.sites); err != nil {
		return nil, err
	}
	for i := range m.sites {
		for j := range m.sites[i].Deployments {
			d := &m.sites[i].Deployments[j]
			if d.State != Building {
				continue
			}
			// Once more, but not for ever: perhaps this very build brought the VPS down.
			if d.State = Waiting; d.Restarted {
				d.State, d.Error, d.FinishedAt = Failed, "The VPS or its dashboard restarted during the build", time.Now().UnixMilli()
			}
			d.Restarted = true
		}
	}
	return m, nil
}

func (m *Manager) List() []View {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []View{}
	for _, s := range m.sites {
		v := View{Config: s.Config, Env: append([]string{}, slices.Sorted(maps.Keys(s.Env))...), Key: s.Key, Live: s.Live, Deployments: append([]Deployment{}, s.Deployments...), DiskGB: s.diskGB()}
		if err := m.checks[s.Name].err; err != nil {
			v.Error = err.Error()
		}
		list = append(list, v)
	}
	slices.SortFunc(list, func(a, b View) int { return cmp.Compare(a.Name, b.Name) })
	return list
}

func (m *Manager) get(name string) (site, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.index(name); i >= 0 {
		return m.sites[i].clone(), nil
	}
	return site{}, ErrMissing
}

func (m *Manager) Exists(name string) bool {
	_, err := m.get(name)
	return err == nil
}

func (m *Manager) IsBuilding() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now.name != ""
}

func (m *Manager) index(name string) int {
	return slices.IndexFunc(m.sites, func(s site) bool { return s.Name == name })
}

// change saves what edit did to a site, or nothing if edit fails. Then it lets visitors see the change.
func (m *Manager) change(name string, edit func(*site) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(name)
	if i < 0 {
		return ErrMissing
	}
	s := m.sites[i].clone()
	if err := edit(&s); err != nil {
		return err
	}
	before, next := m.sites, slices.Clone(m.sites)
	next[i] = s
	// Saved first: if the power goes out in between, settle finishes it.
	if err := m.save(next); err != nil {
		return err
	}
	if s.Live == before[i].Live && s.SinglePage == before[i].SinglePage || s.Live == 0 {
		return nil
	}
	if err := m.point(s); err != nil {
		m.sites = before // also if that cannot be saved now
		return errors.Join(err, m.save(before))
	}
	return nil
}

func (m *Manager) save(sites []site) error {
	if err := m.store.SetStaticSites(sites); err != nil {
		return err
	}
	m.sites = sites
	return nil
}

var validVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)

func isPrintable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

func (c Config) check() error {
	switch {
	case !siteserver.ValidName.MatchString(c.Name):
		return ErrBadName
	case deploykey.Check(c.Repository) != nil:
		return project.InputError(deploykey.ErrBadRepository.Error())
	case deploykey.CheckBranch(c.Branch) != nil:
		return project.InputError(deploykey.ErrBadBranch.Error())
	case c.Via != "" && c.Via != github.Via:
		return project.InputError("Choose how the VPS reads the repository")
	case len(c.Command) > 1000 || !isPrintable(c.Command):
		return project.InputError("The build command must be one line with at most 1000 characters")
	case c.Output == "" || len(c.Output) > 200 || !isPrintable(c.Output) || strings.ContainsAny(c.Output, `\:`) || path.Clean(c.Output) != c.Output || !filepath.IsLocal(c.Output):
		return project.InputError(`The output folder must be a folder inside the repository, such as dist. Use "." for the whole repository`)
	}
	return nil
}

// Merge returns the variables that are wanted. A nil value keeps the one that is stored.
func Merge(stored map[string]string, wanted map[string]*string) (map[string]string, error) {
	if len(wanted) > 100 {
		return nil, project.InputError("There can be at most 100 variables")
	}
	merged := map[string]string{}
	for name, value := range wanted {
		old, isStored := stored[name]
		switch {
		case !validVariable.MatchString(name):
			return nil, project.InputError("The name of a variable has letters, digits and underscores, and does not start with a digit")
		case value != nil && strings.Contains(*value, "\x00"):
			return nil, project.InputError("The value of " + name + " is not valid")
		case value != nil:
			merged[name] = *value
		case isStored:
			merged[name] = old
		default:
			return nil, project.InputError("The variable " + name + " needs a value")
		}
	}
	return merged, nil
}

// Create adds a site. The first deployment of a private one starts when its key is known at GitHub.
func (m *Manager) Create(ctx context.Context, c Config, env map[string]*string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	if err := c.check(); err != nil {
		return err
	}
	if m.Exists(c.Name) {
		return errTaken
	}
	if len(m.List()) >= maxSites {
		return project.InputError(fmt.Sprintf("There can be at most %d static sites on this VPS", maxSites))
	}
	c.Private = c.Private && c.Via == ""
	s := site{Config: c}
	var err error
	if s.Env, err = Merge(nil, env); err != nil {
		return err
	}
	if s.Grant, err = m.choose(ctx, site{}, c); err != nil {
		return err
	}
	if !c.Private {
		if _, err := m.head(ctx, s); err != nil {
			return err
		}
	}
	// Left over if the power went out during a deletion.
	err = errors.Join(os.RemoveAll(m.private(c.Name)), os.RemoveAll(m.folder(c.Name)))
	err = errors.Join(err, os.MkdirAll(m.private(c.Name), 0o700), os.MkdirAll(m.folder(c.Name), 0o750))
	if err != nil {
		return err
	}
	if c.Private {
		secret, err := deploykey.Open(m.keyFile(c.Name)) // a new one, since the folder is
		if err != nil {
			return err
		}
		s.Key = secret.Public
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.save(append(slices.Clone(m.sites), s)) // Run finds it at once
}

// Update changes a site. When that can change the result, the site is deployed again.
func (m *Manager) Update(ctx context.Context, c Config, env map[string]*string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	before, err := m.get(c.Name)
	if err != nil {
		return err
	}
	if err := c.check(); err != nil {
		return err
	}
	merged, err := Merge(before.Env, env)
	if err != nil {
		return err
	}
	c.Private = c.Private && c.Via == ""
	grant, err := m.choose(ctx, before, c)
	if err != nil {
		return err
	}
	isMoved := c.Repository != before.Repository || c.Private != before.Private
	if !c.Private && (isMoved || c.Branch != before.Branch || c.Via != before.Via) {
		if _, err := m.head(ctx, site{Config: c, Grant: grant}); err != nil {
			return err
		}
	}
	key, next := before.Key, m.keyFile(c.Name)+".next"
	if isMoved { // GitHub accepts a key for one repository only
		key = ""
		if err := os.RemoveAll(next); err != nil {
			return err
		}
		defer os.Remove(next) // the old key stays in use when the site cannot be saved
		if c.Private {
			secret, err := deploykey.Open(next)
			if err != nil {
				return err
			}
			key = secret.Public
		}
	}
	err = m.change(c.Name, func(s *site) error {
		old := s.Config
		old.SinglePage = c.SinglePage
		if old != c || !maps.Equal(s.Env, merged) {
			s.Seen = ""
		}
		s.Config, s.Env, s.Key, s.Grant = c, merged, key, grant
		return nil
	})
	switch {
	case err != nil || !isMoved:
	case c.Private:
		err = os.Rename(next, m.keyFile(c.Name))
	default:
		err = os.RemoveAll(m.keyFile(c.Name))
	}
	m.checkSoon(c.Name)
	return err
}

// Deploy builds the newest commit, whether it is new or not.
func (m *Manager) Deploy(ctx context.Context, name string) error {
	s, err := m.get(name)
	if err != nil {
		return err
	}
	commit, err := m.head(ctx, s)
	if err != nil {
		return err
	}
	m.checkSoon(name)
	return m.queue(name, commit, true)
}

// queue adds a deployment, or brings the one that is still waiting up to date.
func (m *Manager) queue(name, commit string, isForced bool) error {
	err := m.change(name, func(s *site) error {
		if s.Seen == commit && !isForced {
			return nil
		}
		s.Seen = commit
		if len(s.Deployments) > 0 && s.Deployments[0].State == Waiting {
			s.Deployments[0].Commit = commit
			return nil
		}
		s.Last++
		s.Deployments = slices.Insert(s.Deployments, 0, Deployment{Number: s.Last, State: Waiting, Commit: commit, CreatedAt: time.Now().UnixMilli()})
		return nil
	})
	select {
	case m.work <- struct{}{}:
	default:
	}
	return err
}

// GoTo makes an earlier deployment live again. The next push replaces it as usual.
func (m *Manager) GoTo(name string, number int) error {
	return m.change(name, func(s *site) error {
		if d := s.deployment(number); d == nil || !d.Kept {
			return project.InputError("The files of this deployment are not stored any more")
		}
		s.Live = number
		return nil
	})
}

// Delete takes a site off the VPS, with all its deployments.
func (m *Manager) Delete(ctx context.Context, name string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	m.mu.Lock()
	i := m.index(name)
	if i < 0 {
		m.mu.Unlock()
		return ErrMissing
	}
	err := m.save(slices.Delete(slices.Clone(m.sites), i, i+1))
	delete(m.checks, name)
	now := m.now
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if now.name == name {
		now.stop()
		<-now.done
	}
	return errors.Join(os.RemoveAll(m.folder(name)), os.RemoveAll(m.private(name)))
}

// Log returns the text of a build, also while it goes on.
func (m *Manager) Log(name string, number int) (string, error) {
	s, err := m.get(name)
	if err != nil {
		return "", err
	}
	if s.deployment(number) == nil {
		return "", project.InputError("This deployment does not exist")
	}
	raw, err := os.ReadFile(m.logFile(name, number))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(raw), err
}

func (m *Manager) private(name string) string { return filepath.Join(m.dir, name) }
func (m *Manager) keyFile(name string) string { return filepath.Join(m.dir, name, "key") }
func (m *Manager) logFile(name string, number int) string {
	return filepath.Join(m.dir, name, strconv.Itoa(number)+".log")
}
func (m *Manager) folder(name string) string { return filepath.Join(m.public, name) }
func (m *Manager) files(name string, number int) string {
	return filepath.Join(m.public, name, strconv.Itoa(number))
}

// point switches visitors over to s.Live, from one moment to the next.
func (m *Manager) point(s site) error {
	raw, err := json.Marshal(siteserver.Live{Deployment: s.Live, SinglePage: s.SinglePage})
	if err != nil {
		return err
	}
	file := filepath.Join(m.folder(s.Name), siteserver.LiveFile)
	if err := os.WriteFile(file+".new", raw, 0o640); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}
