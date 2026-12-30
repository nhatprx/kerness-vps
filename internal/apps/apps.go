// Package apps runs what is in a repository at GitHub inside a project: each push is built there, with a Dockerfile or
// with Compose, and visitors get it as soon as it answers.
//
// The repository is not to be trusted, and neither is the project. On the VPS itself only git reads the repository. All
// the rest happens in the project, with its limits and its network.
package apps

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"vps-control/internal/buildlog"
	"vps-control/internal/deploykey"
	"vps-control/internal/project"
	"vps-control/internal/sites"
)

const (
	keptVersions = 5  // with their images, so that one can go back
	keptHistory  = 20 // with their logs
	maxApps      = 100
	maxOutputs   = 3 // of one app at a time, each of which is a program on the VPS
	outputLines  = 500
)

type Store interface {
	Apps(value any) error
	SetApps(value any) error
}

type Kind string

const (
	Automatic Kind = "auto"
	Docker    Kind = "docker"
	Compose   Kind = "compose"
)

// Config is what the person decides whose project it is.
type Config struct {
	Repository string `json:"repository"` // OWNER/NAME at GitHub, "" while there is none
	Branch     string `json:"branch"`
	Private    bool   `json:"private"`
	Folder     string `json:"folder"` // with the Dockerfile or compose.yaml, "." for the whole repository
	Kind       Kind   `json:"kind"`
	Port       int    `json:"port"`   // where the app answers in the project
	Follow     bool   `json:"follow"` // whether each push is deployed
}

type State string

const (
	Waiting  State = "waiting"
	Building State = "building"
	Starting State = "starting"
	Ready    State = "ready"
	Failed   State = "failed"
)

// Deployment is one try to bring a version to visitors. It builds the version whose number is its own, or starts an
// earlier one again.
type Deployment struct {
	Number     int    `json:"number"`
	Version    int    `json:"version"`
	State      State  `json:"state"`
	Commit     string `json:"commit"`
	Message    string `json:"message"`
	Kind       Kind   `json:"kind"` // "" until it is found
	Folder     string `json:"folder"`
	CreatedAt  int64  `json:"createdAt"`
	StartedAt  int64  `json:"startedAt"`
	FinishedAt int64  `json:"finishedAt"`
	Error      string `json:"error"`
	Kept       bool   `json:"kept"`     // the version of this number can still start
	WaitedMS   *int64 `json:"waitedMs"` // how long visitors got no answer, nil if there was nothing before
	Restarted  bool   `json:"restarted"`
}

func (d Deployment) goesOn() bool { return d.State == Building || d.State == Starting }

type app struct {
	Config
	Project     string            `json:"project"`
	Env         map[string]string `json:"env"`
	Key         string            `json:"key"`   // the public half
	Seen        string            `json:"seen"`  // the newest commit that got a deployment
	Ask         bool              `json:"ask"`   // to build the newest commit, whether it is new or not
	Stale       bool              `json:"stale"` // changed while a deployment went on, which has the old variables
	Live        int               `json:"live"`  // a version
	Last        int               `json:"last"`
	Deployments []Deployment      `json:"deployments"` // the newest first
	Databases   []database        `json:"databases"`
}

func (a app) clone() app {
	a.Env, a.Deployments, a.Databases = maps.Clone(a.Env), slices.Clone(a.Deployments), slices.Clone(a.Databases)
	return a
}

func (a *app) deployment(number int) *Deployment {
	if i := slices.IndexFunc(a.Deployments, func(d Deployment) bool { return d.Number == number }); i >= 0 {
		return &a.Deployments[i]
	}
	return nil
}

// add puts a new deployment first. version 0 builds one.
func (a *app) add(d Deployment) {
	a.Last++
	d.Number, d.State, d.CreatedAt = a.Last, Waiting, time.Now().UnixMilli()
	d.Version = cmp.Or(d.Version, a.Last)
	a.Deployments = slices.Insert(a.Deployments, 0, d)
}

// again starts the version that visitors have once more, with the variables of now. A deployment that waits does it too.
func (a *app) again() {
	if slices.ContainsFunc(a.Deployments, Deployment.goesOn) {
		a.Stale = true
		return
	}
	old := a.deployment(a.Live)
	if a.Repository == "" || old == nil || !old.Kept || a.Deployments[0].State == Waiting {
		return
	}
	a.add(Deployment{Version: a.Live, Commit: old.Commit, Message: old.Message, Kind: old.Kind, Folder: old.Folder})
}

// View is an app without its secrets.
type View struct {
	Config
	Env         []string     `json:"env"`   // only the names
	Added       []string     `json:"added"` // the names that come from databases
	Key         string       `json:"key"`
	Live        int          `json:"live"`
	Error       string       `json:"error"` // why the VPS cannot look for new commits
	Deployments []Deployment `json:"deployments"`
	Databases   []Database   `json:"databases"`
}

const (
	errNoApp       = project.InputError("This project has no app from GitHub")
	errNoOutput    = project.InputError("The output of this app is being read by others already. Try again in a moment")
	errOldVersion  = project.InputError("This version is not stored any more")
	errManyApps    = project.InputError("There are too many apps on the VPS")
	errPortInUse   = project.InputError("This port is for the VPS itself. Choose another one")
	errBadPort     = project.InputError("A port is a number from 1 to 65535")
	errBadFolder   = project.InputError(`The folder must be one inside the repository, such as api. Use "." for the whole repository`)
	errBadKind     = project.InputError("Choose how the app is built")
	errRestarted   = "The VPS or its dashboard restarted during this deployment. Deploy again"
	cannotContinue = "Project %s: could not save its deployments: %v"
)

type Manager struct {
	store   Store
	machine Machine
	dir     string // private: keys and logs
	notice  func(message string, ok bool)
	// repository is where git finds an app. Tests replace it.
	repository func(name string, c Config) deploykey.Repository

	busy sync.Mutex // one change by people at a time
	wake chan struct{}

	mu      sync.Mutex
	apps    []app
	checks  map[string]check
	working map[string]working
	outputs map[string]int
}

// check is how looking for new commits goes.
type check struct {
	next      time.Time
	failures  int
	err       error
	isLooking bool
}

type working struct {
	stop context.CancelFunc
	done chan struct{}
}

func New(store Store, machine Machine, dir string, notice func(message string, ok bool)) (*Manager, error) {
	m := &Manager{store: store, machine: machine, dir: dir, notice: notice, wake: make(chan struct{}, 1), checks: map[string]check{}, working: map[string]working{}, outputs: map[string]int{}}
	m.repository = func(name string, c Config) deploykey.Repository {
		if c.Private {
			return deploykey.Private(c.Repository, m.keyFile(name))
		}
		return deploykey.Public(c.Repository)
	}
	if err := store.Apps(&m.apps); err != nil {
		return nil, err
	}
	for i := range m.apps {
		for j := range m.apps[i].Deployments {
			d := &m.apps[i].Deployments[j]
			if !d.goesOn() {
				continue
			}
			// Once more, but not for ever: perhaps this very deployment brought the VPS down.
			if d.State = Waiting; d.Restarted {
				d.State, d.Error, d.FinishedAt = Failed, errRestarted, time.Now().UnixMilli()
			}
			d.Restarted = true
		}
	}
	return m, nil
}

func (m *Manager) index(name string) int {
	return slices.IndexFunc(m.apps, func(a app) bool { return a.Project == name })
}

func (m *Manager) get(name string) (app, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.index(name); i >= 0 {
		return m.apps[i].clone(), true
	}
	return app{Project: name}, false
}

// Exists says whether something is kept for a project of this name, also when the project is gone.
func (m *Manager) Exists(name string) bool {
	_, ok := m.get(name)
	return ok
}

// Get returns what is known about a project, which may be nothing.
func (m *Manager) Get(name string) View {
	a, _ := m.get(name)
	v := View{Config: a.Config, Env: append([]string{}, slices.Sorted(maps.Keys(a.Env))...), Added: []string{}, Key: a.Key, Live: a.Live, Deployments: append([]Deployment{}, a.Deployments...), Databases: []Database{}}
	for variable := range a.variables() {
		if _, isOwn := a.Env[variable]; !isOwn {
			v.Added = append(v.Added, variable)
		}
	}
	slices.Sort(v.Added)
	for _, d := range a.Databases {
		v.Databases = append(v.Databases, d.Database)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checks[name].err; err != nil {
		v.Error = err.Error()
	}
	return v
}

// change saves what edit did to an app, or nothing if edit fails.
func (m *Manager) change(name string, edit func(*app) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(name)
	if i < 0 {
		return errNoApp
	}
	return m.edit(i, edit)
}

func (m *Manager) changeOrAdd(name string, edit func(*app) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(name)
	if i < 0 {
		if len(m.apps) >= maxApps {
			return errManyApps
		}
		before := m.apps
		m.apps = append(slices.Clone(m.apps), app{Project: name, Config: Config{Kind: Automatic, Folder: "."}})
		if err := m.edit(len(m.apps)-1, edit); err != nil {
			m.apps = before
			return err
		}
		return nil
	}
	return m.edit(i, edit)
}

// edit needs the lock.
func (m *Manager) edit(i int, edit func(*app) error) error {
	a := m.apps[i].clone()
	if err := edit(&a); err != nil {
		return err
	}
	next := slices.Clone(m.apps)
	next[i] = a
	if err := m.save(next); err != nil {
		return err
	}
	m.hurry()
	return nil
}

func (m *Manager) save(next []app) error {
	if err := m.store.SetApps(next); err != nil {
		return err
	}
	m.apps = next
	return nil
}

// hurry has Run look at once.
func (m *Manager) hurry() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (c Config) check() error {
	switch {
	case deploykey.Check(c.Repository) != nil:
		return project.InputError(deploykey.ErrBadRepository.Error())
	case deploykey.CheckBranch(c.Branch) != nil:
		return project.InputError(deploykey.ErrBadBranch.Error())
	case c.Folder == "" || len(c.Folder) > 200 || strings.ContainsFunc(c.Folder, func(r rune) bool { return !unicode.IsPrint(r) }) || strings.ContainsAny(c.Folder, `\:`) || path.Clean(c.Folder) != c.Folder || !filepath.IsLocal(c.Folder):
		return errBadFolder
	case c.Kind != Automatic && c.Kind != Docker && c.Kind != Compose:
		return errBadKind
	case c.Port < 1 || c.Port > 65535:
		return errBadPort
	case slices.Contains([]int{3466, 3900, 61001, 61002}, c.Port): // Agent Pool, Storage, and the two places of a container
		return errPortInUse
	}
	return nil
}

func (m *Manager) mustRun(ctx context.Context, name string) error {
	isRunning, err := m.machine.IsRunning(ctx, name)
	if err == nil && !isRunning {
		return errStopped
	}
	return err
}

// Save connects a project with a repository, or changes that. A nil value of a variable keeps the one that is stored.
// The first deployment of a private repository starts when its key is known at GitHub.
func (m *Manager) Save(ctx context.Context, name string, c Config, env map[string]*string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	if err := c.check(); err != nil {
		return err
	}
	if _, err := m.machine.IsRunning(ctx, name); err != nil { // also when there is no such project
		return err
	}
	before, _ := m.get(name)
	merged, err := sites.Merge(before.Env, env)
	if err != nil {
		return err
	}
	isMoved := c.Repository != before.Repository || c.Private != before.Private
	if !c.Private && (isMoved || c.Branch != before.Branch) {
		if _, err := m.head(ctx, name, c); err != nil {
			return err
		}
	}
	key, next := before.Key, m.keyFile(name)+".next"
	if isMoved { // GitHub accepts a key for one repository only
		key = ""
		if err := errors.Join(os.MkdirAll(m.private(name), 0o700), os.RemoveAll(next)); err != nil {
			return err
		}
		defer os.Remove(next) // the old key stays in use when the app cannot be saved
		if c.Private {
			secret, err := deploykey.Open(next)
			if err != nil {
				return err
			}
			key = secret.Public
		}
	}
	err = m.changeOrAdd(name, func(a *app) error {
		source, old := c, a.Config
		source.Port, source.Follow = old.Port, old.Follow
		switch {
		case source != old:
			a.Ask = true
		case c.Port != old.Port || !maps.Equal(a.Env, merged):
			a.again()
		}
		a.Ask = a.Ask || c.Follow && !old.Follow
		a.Config, a.Env, a.Key = c, merged, key
		return nil
	})
	switch {
	case err != nil || !isMoved:
	case c.Private:
		err = os.Rename(next, m.keyFile(name))
	default:
		err = os.RemoveAll(m.keyFile(name))
	}
	m.checkSoon(name)
	return err
}

// Deploy builds the newest commit, whether it is new or not.
func (m *Manager) Deploy(ctx context.Context, name string) error {
	a, _ := m.get(name)
	if a.Repository == "" {
		return errNoApp
	}
	if err := m.mustRun(ctx, name); err != nil {
		return err
	}
	commit, err := m.head(ctx, name, a.Config)
	if err != nil {
		return err
	}
	m.checkSoon(name)
	return m.queue(name, commit, true)
}

// queue adds a deployment of the newest commit, or brings the one that is still waiting up to date.
func (m *Manager) queue(name, commit string, isForced bool) error {
	return m.change(name, func(a *app) error {
		if a.Seen == commit && !a.Ask && !isForced {
			return nil
		}
		a.Seen, a.Ask = commit, false
		if len(a.Deployments) > 0 && a.Deployments[0].State == Waiting && a.Deployments[0].Version == a.Deployments[0].Number {
			a.Deployments[0].Commit = commit
			return nil
		}
		a.add(Deployment{Commit: commit})
		return nil
	})
}

// GoTo starts an earlier version again. The next push replaces it as usual.
func (m *Manager) GoTo(ctx context.Context, name string, version int) error {
	if err := m.mustRun(ctx, name); err != nil {
		return err
	}
	return m.change(name, func(a *app) error {
		old := a.deployment(version)
		if old == nil || !old.Kept {
			return errOldVersion
		}
		if a.Deployments[0].State == Waiting && a.Deployments[0].Version == version {
			return nil
		}
		a.add(Deployment{Version: version, Commit: old.Commit, Message: old.Message, Kind: old.Kind, Folder: old.Folder})
		return nil
	})
}

// Disconnect ends the app and forgets the repository. Databases stay, and so do the data of the app in the project.
func (m *Manager) Disconnect(ctx context.Context, name string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	a, _ := m.get(name)
	if a.Repository == "" {
		return errNoApp
	}
	if a.Last > 0 {
		if err := m.mustRun(ctx, name); err != nil {
			return err
		}
	}
	// First the repository, so that nothing new starts. If the rest fails, the person can do it again.
	end := func(a *app) error {
		for i := range a.Deployments {
			if d := &a.Deployments[i]; d.goesOn() || d.State == Waiting {
				d.State, d.Error, d.FinishedAt = Failed, "The app was disconnected", time.Now().UnixMilli()
			}
		}
		a.Follow, a.Ask, a.Stale = false, false, false
		return nil
	}
	if err := m.change(name, end); err != nil {
		return err
	}
	m.interrupt(name)
	if err := m.change(name, end); err != nil { // the one that was going on until now
		return err
	}
	if a.Last > 0 {
		if _, err := (steps{m.machine, name, nil}).run(ctx, stopWithin, nil, "remove"); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(name)
	if i < 0 {
		return nil
	}
	rest := m.apps[i]
	if len(rest.Databases) == 0 {
		return m.forget(i)
	}
	if err := m.edit(i, func(a *app) error {
		*a = app{Project: name, Config: Config{Kind: Automatic, Folder: "."}, Databases: a.Databases}
		return nil
	}); err != nil {
		return err
	}
	delete(m.checks, name)
	return os.RemoveAll(m.private(name))
}

// interrupt ends what goes on with an app, and waits for that.
func (m *Manager) interrupt(name string) {
	m.mu.Lock()
	now, isWorking := m.working[name]
	m.mu.Unlock()
	if isWorking {
		now.stop()
		<-now.done
	}
}

// Forget is for a project that is gone. A new one of the same name must get nothing of it, least of all its secrets.
func (m *Manager) Forget(name string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	m.mu.Lock()
	i := m.index(name)
	if i < 0 {
		m.mu.Unlock()
		return nil
	}
	err := m.forget(i)
	m.mu.Unlock()
	m.interrupt(name)
	// Once more: what was going on may have written a log meanwhile.
	return errors.Join(err, os.RemoveAll(m.private(name)))
}

// forget needs the lock.
func (m *Manager) forget(i int) error {
	name := m.apps[i].Project
	if err := m.save(slices.Delete(slices.Clone(m.apps), i, i+1)); err != nil {
		return err
	}
	delete(m.checks, name)
	return os.RemoveAll(m.private(name))
}

// Log returns the text of a deployment, also while it goes on.
func (m *Manager) Log(name string, number int) (string, error) {
	a, _ := m.get(name)
	if a.deployment(number) == nil {
		return "", project.InputError("This deployment does not exist")
	}
	raw, err := os.ReadFile(m.logFile(name, number))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(raw), err
}

// Output returns what the app has written lately.
func (m *Manager) Output(ctx context.Context, name string) (string, error) {
	a, _ := m.get(name)
	if a.Repository == "" {
		return "", errNoApp
	}
	if err := m.mustRun(ctx, name); err != nil {
		return "", err
	}
	m.mu.Lock()
	if m.outputs[name] >= maxOutputs {
		m.mu.Unlock()
		return "", errNoOutput
	}
	m.outputs[name]++
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.outputs[name]--; m.outputs[name] == 0 {
			delete(m.outputs, name)
		}
	}()
	text, err := steps{m.machine, name, nil}.run(ctx, quickly, nil, "output", strconv.Itoa(outputLines))
	var clean bytes.Buffer
	log := buildlog.New(&clean, a.secrets())
	_, _ = log.Write([]byte(text))
	_ = log.Close()
	return clean.String(), err
}

func (m *Manager) private(name string) string { return filepath.Join(m.dir, name) }
func (m *Manager) keyFile(name string) string { return filepath.Join(m.dir, name, "key") }
func (m *Manager) logFile(name string, number int) string {
	return filepath.Join(m.dir, name, strconv.Itoa(number)+".log")
}

// head returns the newest commit of the branch.
func (m *Manager) head(ctx context.Context, name string, c Config) (string, error) {
	commit, err := m.repository(name, c).Newest(ctx, c.Branch)
	if err == nil && commit == "" {
		return "", project.InputError(fmt.Sprintf("The repository %s has no branch %s", c.Repository, c.Branch))
	}
	return commit, err
}
