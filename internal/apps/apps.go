// Package apps runs what is in a repository at GitHub inside a project: each push is built, with Compose, a Dockerfile or
// Railpack, and visitors get it as soon as it answers.
//
// The repository is not to be trusted, and neither is the project. On the VPS itself only git reads the repository, and
// the code of several ones is put together there. It is built in a machine that is thrown away, and runs in the project,
// with its limits and its network.
package apps

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"vps-control/internal/buildlog"
	"vps-control/internal/deploykey"
	"vps-control/internal/github"
	"vps-control/internal/project"
	"vps-control/internal/sites"
	"vps-control/internal/siteserver"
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
	Railpack  Kind = "railpack" // finds out by itself how the code is built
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
	// Extra are other repositories, whose code goes into folders of the first one.
	Extra []Source `json:"extra"`
	Via   string   `json:"via"` // see Source
	// These are for Railpack, which finds out what is "".
	BuildCommand string `json:"buildCommand"`
	StartCommand string `json:"startCommand"`
	Version      string `json:"version"` // of the language, such as 22 for Node.js
	// Draft is an app whose setup is not finished: it is stored and has its keys, but nothing of it is built.
	Draft bool `json:"draft,omitempty"`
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
	Commits    string `json:"commits"` // those of all repositories that were built, as in app.Seen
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
	Key         string            `json:"key"`       // the public half
	ExtraKeys   []string          `json:"extraKeys"` // those of Extra, in the same order. "" for a public repository
	Seen        string            `json:"seen"`      // the newest commit that got a deployment. With Extra, those of all, with spaces
	Ask         bool              `json:"ask"`       // to build the newest commit, whether it is new or not
	Stale       bool              `json:"stale"`     // changed while a deployment went on, which has the old variables
	Live        int               `json:"live"`      // a version
	Last        int               `json:"last"`
	Deployments []Deployment      `json:"deployments"` // the newest first
	Databases   []database        `json:"databases"`
	// Grants are for the sources that come through the GitHub App, by their names. They are never taken from a request.
	Grants map[string]github.Grant `json:"grants,omitempty"`
}

// wantsCommits says whether to look for new ones.
func (a app) wantsCommits() bool { return a.Repository != "" && !a.Draft && (a.Follow || a.Ask) }

func (a app) clone() app {
	a.Env, a.Deployments, a.Databases = maps.Clone(a.Env), slices.Clone(a.Deployments), slices.Clone(a.Databases)
	a.Extra, a.ExtraKeys, a.Grants = slices.Clone(a.Extra), slices.Clone(a.ExtraKeys), maps.Clone(a.Grants)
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
	ExtraKeys   []string     `json:"extraKeys"` // in the order of Extra
	Live        int          `json:"live"`
	Error       string       `json:"error"` // why the VPS cannot look for new commits
	Deployments []Deployment `json:"deployments"`
	Databases   []Database   `json:"databases"`
}

const (
	errNoApp       = project.InputError("This instance has no app from GitHub")
	errDraft       = project.InputError("Finish the setup of this app first")
	errNoOutput    = project.InputError("The output of this app is being read by others already. Try again in a moment")
	errOldVersion  = project.InputError("This version is not stored any more")
	errManyApps    = project.InputError("There are too many apps on the VPS")
	errPortInUse   = project.InputError("This port is for the VPS itself. Choose another one")
	errBadPort     = project.InputError("A port is a number from 1 to 65535")
	errBadFolder   = project.InputError(`The folder must be one inside the repository, such as api. Use "." for the whole repository`)
	errManyExtra   = project.InputError("At most 5 more repositories are possible")
	errBadCommand  = project.InputError("A command must be one line with at most 1000 characters")
	errBadVersion  = project.InputError("A version looks like 22 or 3.12")
	errBadKind     = project.InputError("Choose how the app is built")
	errNoVariables = project.InputError("There are no variables in this request")
	errRestarted   = "The VPS or its dashboard restarted during this deployment. Deploy again"
	errTooLarge    = project.InputError("The repositories are too large. Together at most 1 GB is possible")
	cannotContinue = "Instance %s: could not save its deployments: %v"
)

type Manager struct {
	store   Store
	machine Machine
	builder Builder
	dir     string // private: keys and logs
	notice  func(message string, ok bool)
	// repository is where git finds a source. Tests replace it.
	repository func(s Source, keyFile string) repository
	GitHub     *github.Connection // nil when there is none, as in many tests
	// OwnerOf says for whom a project is built, so that all people get their turn. It is set before Run, and may be nil.
	OwnerOf func(project string) string

	busy sync.Mutex // one change by people at a time
	wake chan struct{}

	mu      sync.Mutex
	apps    []app
	checks  map[string]check
	working map[string]working
	outputs map[string]int
	looks   looks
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

func New(store Store, machine Machine, builder Builder, dir string, notice func(message string, ok bool)) (*Manager, error) {
	m := &Manager{store: store, machine: machine, builder: builder, dir: dir, notice: notice, wake: make(chan struct{}, 1), checks: map[string]check{}, working: map[string]working{}, outputs: map[string]int{}}
	m.repository = func(s Source, keyFile string) repository {
		if s.Private {
			return deploykey.Private(s.Repository, keyFile)
		}
		return deploykey.Public(s.Repository)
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

func (m *Manager) personOf(name string) string {
	if m.OwnerOf == nil {
		return ""
	}
	return m.OwnerOf(name)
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
	v := View{Config: a.Config, Env: append([]string{}, slices.Sorted(maps.Keys(a.Env))...), Added: []string{}, Key: a.Key, ExtraKeys: append([]string{}, a.ExtraKeys...), Live: a.Live, Deployments: append([]Deployment{}, a.Deployments...), Databases: []Database{}}
	v.Extra = append([]Source{}, a.Extra...)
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
	case checkVia(c.Via) != nil:
		return checkVia(c.Via)
	case !isFolder(c.Folder):
		return errBadFolder
	case !slices.Contains([]Kind{Automatic, Railpack, Docker, Compose}, c.Kind):
		return errBadKind
	case c.Port < 1 || c.Port > 65535:
		return errBadPort
	case slices.Contains([]int{3466, 3900, 61001, 61002}, c.Port): // Agent Pool, Storage, and the two places of a container
		return errPortInUse
	case !isCommand(c.BuildCommand) || !isCommand(c.StartCommand):
		return errBadCommand
	case c.Version != "" && !validVersion.MatchString(c.Version):
		return errBadVersion
	}
	return c.checkExtra()
}

var validVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_-]{0,39}$`)

func isCommand(text string) bool {
	return len(text) <= 1000 && !strings.ContainsFunc(text, func(r rune) bool { return !unicode.IsPrint(r) })
}

func (m *Manager) mustRun(ctx context.Context, name string) error {
	isRunning, err := m.machine.IsRunning(ctx, name)
	if err == nil && !isRunning {
		return errStopped
	}
	return err
}

// Save connects a project with its repositories, or changes that. A nil value of a variable keeps the one that is stored.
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
	c = c.withoutKeys()
	c.Draft = c.Draft && before.Last == 0 // one that ran is no draft any more
	grants, err := m.choose(ctx, before, c)
	if err != nil {
		return err
	}
	for _, s := range c.sources() {
		isKnown := slices.ContainsFunc(before.sources(), func(old Source) bool {
			return old.Repository == s.Repository && old.Branch == s.Branch && old.Private == s.Private && old.Via == s.Via
		})
		if s.Private || isKnown {
			continue
		}
		if _, err := m.head(ctx, s, "", grants); err != nil {
			return c.about(s, err)
		}
	}
	keys, err := m.makeKeys(name, before.Config, c)
	if err != nil {
		return errors.Join(err, m.useKeys(name, false))
	}
	err = m.changeOrAdd(name, func(a *app) error {
		source, old := c, a.Config
		source.Port, source.Follow = old.Port, old.Follow
		switch {
		case !source.equal(old):
			a.Ask = true
		case c.Port != old.Port || !maps.Equal(a.Env, merged):
			a.again()
		}
		a.Ask = a.Ask || c.Follow && !old.Follow
		a.Config, a.Env, a.Key, a.ExtraKeys, a.Grants = c, merged, keys[0], keys[1:], grants
		return nil
	})
	err = errors.Join(err, m.useKeys(name, err == nil))
	m.checkSoon(name)
	return err
}

// SetEnv sets some variables, and leaves all others as they are. A running app starts again with them. It also works before
// there is a repository, so that the first deployment has them.
func (m *Manager) SetEnv(ctx context.Context, name string, env map[string]string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	if len(env) == 0 {
		return errNoVariables
	}
	if _, err := m.machine.IsRunning(ctx, name); err != nil { // also when there is no such project
		return err
	}
	before, _ := m.get(name)
	wanted := map[string]*string{}
	for variable := range before.Env {
		wanted[variable] = nil
	}
	for variable, value := range env {
		wanted[variable] = &value
	}
	merged, err := sites.Merge(before.Env, wanted)
	if err != nil {
		return err
	}
	return m.changeOrAdd(name, func(a *app) error {
		if !maps.Equal(a.Env, merged) {
			a.Env = merged
			a.again()
		}
		return nil
	})
}

// Deploy builds the newest commit, whether it is new or not.
func (m *Manager) Deploy(ctx context.Context, name string) error {
	a, _ := m.get(name)
	if a.Repository == "" {
		return errNoApp
	}
	if a.Draft {
		return errDraft
	}
	if err := m.mustRun(ctx, name); err != nil {
		return err
	}
	commits, err := m.heads(ctx, name, a.Config)
	if err != nil {
		return err
	}
	m.checkSoon(name)
	return m.queue(name, commits, true)
}

// queue adds a deployment of the newest commits, or brings the one that is still waiting up to date.
func (m *Manager) queue(name, commits string, isForced bool) error {
	return m.change(name, func(a *app) error {
		if a.Seen == commits && !a.Ask && !isForced {
			return nil
		}
		a.Seen, a.Ask = commits, false
		commit, _, _ := strings.Cut(commits, " ")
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
		if _, err := (steps{m.machine, name, nil, ""}).run(ctx, stopWithin, nil, "remove"); err != nil {
			return err
		}
	}
	if err := m.builder.ForgetCache(ctx, name); err != nil {
		return err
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
	if !siteserver.ValidName.MatchString(name) {
		return project.ErrBadName // no name, or "..", would take the files of all apps
	}
	m.busy.Lock()
	defer m.busy.Unlock()
	m.mu.Lock()
	i := m.index(name)
	var err error
	if i >= 0 {
		err = m.forget(i)
	}
	m.mu.Unlock()
	m.interrupt(name)
	ctx, cancel := context.WithTimeout(context.Background(), stopWithin)
	defer cancel()
	// The files once more: what was going on may have written a log meanwhile.
	return errors.Join(err, os.RemoveAll(m.private(name)), m.builder.ForgetCache(ctx, name))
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
	text, err := steps{m.machine, name, nil, ""}.run(ctx, quickly, nil, "output", strconv.Itoa(outputLines))
	var clean bytes.Buffer
	log := buildlog.New(&clean, a.secrets())
	_, _ = log.Write([]byte(text))
	_ = log.Close()
	return clean.String(), err
}

func (m *Manager) private(name string) string { return filepath.Join(m.dir, name) }
func (m *Manager) logFile(name string, number int) string {
	return filepath.Join(m.dir, name, strconv.Itoa(number)+".log")
}
