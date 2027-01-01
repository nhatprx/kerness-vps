package functions

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"vps-control/internal/buildlog"
	"vps-control/internal/deploykey"
	"vps-control/internal/disk"
	"vps-control/internal/github"
	"vps-control/internal/project"
)

const (
	idleSeconds  = 300 // until a function that nobody calls ends
	maxFunctions = 500 // on the VPS
	maxSeen      = 3   // doors of one person for the dashboard, see OpenView
	maxAsked     = 4   // calls and outputs of one person at a time, each of which is a program on the VPS
	outputLines  = 500
	maxShown     = 1 << 20 // of an answer
)

type Store interface {
	Functions(value any) error
	SetFunctions(value any) error
}

// Limits is what all functions of a person may take together. A Count below 0 is for no limit. The others are
// ceilings for project.EnsureFunctions.
type Limits struct {
	Count int
	project.Limits
	// IsGone is for somebody who was removed. Their functions keep the last limits of that person, and these are only for when
	// nobody knows them.
	IsGone bool
}

type Manager struct {
	store    Store
	machine  Machine
	dir      string // private: keys and logs
	limitsOf func(person string) Limits
	notice   func(name, message string, ok bool)
	// repository is where git finds a function. Tests replace it.
	repository func(f function) deploykey.Repository
	GitHub     *github.Connection // nil when there is none, as in many tests

	fetches *project.Turns
	space   func(path string) (disk.Space, error) // tests replace it

	wake chan struct{}

	mu        sync.Mutex
	functions []function
	people    map[string]*person
	checks    map[string]check
	runs      map[string][]Run
	isFailing map[string]bool // whether the last call of a schedule failed
}

// person is what goes on for somebody now.
type person struct {
	busy    lock // one change by the person at a time
	machine lock // one change of the machine at a time
	calls   chan struct{}
	asked   int
	// These are under the lock of the manager, as asked is.
	isWorking bool
	now       *working
	leaving   string // the function that is being deleted
	isReady   bool   // the machine has the scripts of this version, and its doors
	seen      []string
	doors     []project.Door
	failures  int // of keeping the machine ready
}

type working struct {
	name string
	stop context.CancelFunc
	done chan struct{}
}

// lock is a mutex that one can stop waiting for.
type lock chan struct{}

func (l lock) take(ctx context.Context) (release func(), err error) {
	select {
	case l <- struct{}{}:
		return func() { <-l }, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

// check is how looking for new commits goes.
type check struct {
	next     time.Time
	failures int
	err      error
}

// New gets what all functions of each person may take together from limitsOf, and says through notice what has happened.
func New(store Store, machine Machine, dir string, limitsOf func(person string) Limits, notice func(name, message string, ok bool)) (*Manager, error) {
	m := &Manager{store: store, machine: machine, dir: dir, limitsOf: limitsOf, notice: notice, wake: make(chan struct{}, 1),
		fetches: project.NewTurns(maxFetches), space: disk.Of,
		people: map[string]*person{}, checks: map[string]check{}, runs: map[string][]Run{}, isFailing: map[string]bool{}}
	m.repository = func(f function) deploykey.Repository {
		if f.Private {
			return deploykey.Private(f.Repository, m.keyFile(f.Name))
		}
		return deploykey.Public(f.Repository)
	}
	if err := store.Functions(&m.functions); err != nil {
		return nil, err
	}
	for i := range m.functions {
		for j := range m.functions[i].Deployments {
			d := &m.functions[i].Deployments[j]
			if d.State != Building {
				continue
			}
			// Once more, but not for ever: perhaps this very deployment brought the VPS down.
			if d.State = Waiting; d.Restarted {
				d.State, d.Error = Failed, errRestarted
			}
			d.Restarted = true
		}
	}
	return m, nil
}

// limits is what all functions of a person may take together. It keeps the sizes with the functions, for when the person is
// gone: what they have left must not get more of the VPS than they could ever have.
func (m *Manager) limits(id string) (Limits, error) {
	l := m.limitsOf(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if l.IsGone {
		for _, f := range m.functions { // the first one: a later one can come from an old backup
			if f.Person == id && f.Room != (project.Limits{}) {
				l.Limits = f.Room
				break
			}
		}
		return l, nil
	}
	next := slices.Clone(m.functions)
	for i := range next {
		if next[i].Person == id {
			next[i].Room = l.Limits
		}
	}
	if slices.EqualFunc(next, m.functions, func(a, b function) bool { return a.Room == b.Room }) {
		return l, nil
	}
	return l, m.save(next)
}

// of needs the lock.
func (m *Manager) of(id string) *person {
	p := m.people[id]
	if p == nil {
		p = &person{busy: make(lock, 1), machine: make(lock, 1), calls: make(chan struct{}, maxAsked)}
		m.people[id] = p
	}
	return p
}

func (m *Manager) person(id string) *person {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.of(id)
}

func (m *Manager) index(name string) int {
	return slices.IndexFunc(m.functions, func(f function) bool { return f.Name == name })
}

func (m *Manager) get(name string) (function, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.index(name); i >= 0 {
		return m.functions[i].clone(), nil
	}
	return function{}, errMissing
}

// all returns the functions of one person, or of everybody for "".
func (m *Manager) all(person string) (found []function) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.functions {
		if person == "" || f.Person == person {
			found = append(found, f.clone())
		}
	}
	return found
}

func (m *Manager) Exists(name string) bool {
	_, err := m.get(name)
	return err == nil
}

// PersonOf says whose function it is, or "" when there is none of this name.
func (m *Manager) PersonOf(name string) string {
	f, _ := m.get(name)
	return f.Person
}

// Count is how many functions a person has.
func (m *Manager) Count(person string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.count(person)
}

func (m *Manager) count(person string) (n int) {
	for _, f := range m.functions {
		if f.Person == person {
			n++
		}
	}
	return n
}

func (m *Manager) view(f function) View {
	v := View{Name: f.Name, Owner: f.Person, Config: f.Config, State: f.state(), Live: f.Live, Deployments: append([]Deployment{}, f.Deployments...),
		LastRuns: append([]Run{}, m.runs[f.Name]...), Env: append([]string{}, slices.Sorted(maps.Keys(f.Env))...), Key: f.Key}
	v.Config.Schedules = append([]Schedule{}, f.Schedules...)
	if err := m.checks[f.Name].err; err != nil {
		v.Error = err.Error()
	}
	return v
}

// List returns the functions of one person, or of everybody for "".
func (m *Manager) List(person string) []View {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []View{}
	for _, f := range m.functions {
		if person == "" || f.Person == person {
			list = append(list, m.view(f))
		}
	}
	slices.SortFunc(list, func(a, b View) int { return cmp.Compare(a.Name, b.Name) })
	return list
}

func (m *Manager) Get(name string) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.index(name); i >= 0 {
		return m.view(m.functions[i]), nil
	}
	return View{}, errMissing
}

// change saves what edit did to a function, or nothing if edit fails.
func (m *Manager) change(name string, edit func(*function) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(name)
	if i < 0 {
		return errMissing
	}
	f := m.functions[i].clone()
	if err := edit(&f); err != nil {
		return err
	}
	next := slices.Clone(m.functions)
	next[i] = f
	return m.save(next)
}

// save needs the lock.
func (m *Manager) save(next []function) error {
	if err := m.store.SetFunctions(next); err != nil {
		return err
	}
	m.functions = next
	select { // Run looks at once
	case m.wake <- struct{}{}:
	default:
	}
	return nil
}

// fits has nothing to say about limits of 0, which are those of the VPS.
func (c Config) fits(l Limits) error {
	if l.MemoryGB > 0 && c.MemoryMB > l.MemoryGB<<10 {
		return project.InputError(fmt.Sprintf("All your functions together have %d GB of memory, so one cannot have more", l.MemoryGB))
	}
	return nil
}

// Create adds a function and deploys it. The first deployment of a private repository starts when its key is known at GitHub.
// Whether something else has the same name is for the caller to see.
func (m *Manager) Create(ctx context.Context, person, name string, c Config, env map[string]*string) error {
	release, err := m.person(person).busy.take(ctx)
	if err != nil {
		return err
	}
	defer release()
	c = c.complete()
	limits, err := m.limits(person)
	if err != nil {
		return err
	}
	if err := cmp.Or(checkName(name), c.check(), c.fits(limits)); err != nil {
		return err
	}
	if m.Exists(name) {
		return errTaken
	}
	if limits.Count >= 0 && m.Count(person) >= limits.Count {
		return project.InputError(fmt.Sprintf("You can have at most %d functions", limits.Count))
	}
	f := function{Config: c, Name: name, Person: person, Room: limits.Limits}
	if f.Env, err = merge(nil, env); err != nil {
		return err
	}
	if f.Grant, err = m.choose(ctx, function{}, c); err != nil {
		return err
	}
	if c.Repository != "" && !c.Private {
		if _, err := m.head(ctx, f); err != nil {
			return err
		}
	}
	f.fresh()
	return m.insert(f, nil)
}

// insert adds a function that is new here. keys brings files into its private folder, if that is not nil.
func (m *Manager) insert(f function, keys func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.index(f.Name) >= 0 {
		return errTaken
	}
	if len(m.functions) >= maxFunctions {
		return project.InputError("There are too many functions on the VPS")
	}
	// Something can be left over if the power went out during a deletion.
	if err := errors.Join(os.RemoveAll(m.private(f.Name)), os.MkdirAll(m.private(f.Name), 0o700)); err != nil {
		return err
	}
	if keys != nil {
		if err := keys(); err != nil {
			return err
		}
	}
	if f.Key = ""; f.Private {
		secret, err := deploykey.Open(m.keyFile(f.Name))
		if err != nil {
			return err
		}
		f.Key = secret.Public
	}
	return m.save(append(slices.Clone(m.functions), f))
}

// take begins a change that a person makes to a function.
func (m *Manager) take(ctx context.Context, name string) (f function, release func(), err error) {
	if f, err = m.get(name); err != nil {
		return f, nil, err
	}
	if release, err = m.person(f.Person).busy.take(ctx); err != nil {
		return f, nil, err
	}
	if f, err = m.get(name); err != nil { // it can have been deleted meanwhile
		release()
	}
	return f, release, err
}

// Update changes a function. When that changes what visitors get, it is deployed again.
func (m *Manager) Update(ctx context.Context, name string, c Config) error {
	before, release, err := m.take(ctx, name)
	if err != nil {
		return err
	}
	defer release()
	c = c.complete()
	if err := c.check(); err != nil {
		return err
	}
	if c.MemoryMB != before.MemoryMB {
		limits, err := m.limits(before.Person)
		if err := cmp.Or(err, c.fits(limits)); err != nil {
			return err
		}
	}
	grant, err := m.choose(ctx, before, c)
	if err != nil {
		return err
	}
	isMoved := c.Repository != before.Repository || c.Private != before.Private
	if c.Repository != "" && !c.Private && (!c.isSameSource(before.Config) || c.Branch != before.Branch) {
		if _, err := m.head(ctx, function{Config: c, Name: name, Grant: grant}); err != nil {
			return err
		}
	}
	key, next := before.Key, m.keyFile(name)+".next"
	if isMoved { // GitHub accepts a key for one repository only
		key = ""
		if err := os.RemoveAll(next); err != nil {
			return err
		}
		defer os.Remove(next) // the old key stays in use when the function cannot be saved
		if c.Private {
			secret, err := deploykey.Open(next)
			if err != nil {
				return err
			}
			key = secret.Public
		}
	}
	err = m.change(name, func(f *function) error {
		old := f.Config
		f.Config, f.Key, f.Grant = c, key, grant
		switch {
		case !old.isSameCode(c):
			f.fresh()
		case !old.isSameLimits(c):
			f.renew()
		}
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

// SetEnv replaces all variables. A nil value keeps the one that is stored.
func (m *Manager) SetEnv(ctx context.Context, name string, env map[string]*string) error {
	f, release, err := m.take(ctx, name)
	if err != nil {
		return err
	}
	defer release()
	merged, err := merge(f.Env, env)
	if err != nil {
		return err
	}
	return m.change(name, func(f *function) error {
		if !maps.Equal(f.Env, merged) {
			f.Env = merged
			f.renew()
		}
		return nil
	})
}

// AddEnv sets some variables, and leaves all others as they are.
func (m *Manager) AddEnv(ctx context.Context, name string, env map[string]string) error {
	if len(env) == 0 {
		return errNoVariables
	}
	f, err := m.get(name)
	if err != nil {
		return err
	}
	wanted := map[string]*string{}
	for variable := range f.Env {
		wanted[variable] = nil
	}
	for variable, value := range env {
		wanted[variable] = &value
	}
	return m.SetEnv(ctx, name, wanted)
}

// Deploy brings the newest code to visitors, whether it is new or not.
func (m *Manager) Deploy(ctx context.Context, name string) error {
	f, err := m.get(name)
	if err != nil {
		return err
	}
	if f.Repository == "" {
		return m.change(name, func(f *function) error { f.fresh(); return nil })
	}
	commit, err := m.head(ctx, f)
	if err != nil {
		return err
	}
	m.checkSoon(name)
	return m.queue(name, commit, true)
}

// Back brings the code of an earlier deployment to visitors, with the settings and variables of now. The next push, or the
// next change of the code, replaces it as usual.
func (m *Manager) Back(name string, number int) error {
	return m.change(name, func(f *function) error { return f.goTo(number) })
}

// Delete ends a function and deletes all of it. With the last one of a person, their machine goes too.
func (m *Manager) Delete(ctx context.Context, name string) error {
	f, release, err := m.take(ctx, name)
	if err != nil {
		return err
	}
	defer release()
	// From now on nothing new starts. If the rest fails, the person can do it again.
	end := func(f *function) error {
		for i := range f.Deployments {
			if d := &f.Deployments[i]; d.goesOn() {
				d.State, d.Error = Failed, errDeleted
			}
		}
		return nil
	}
	p := m.person(f.Person)
	m.mu.Lock()
	p.leaving = name
	now := p.now
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		p.leaving = ""
	}()
	if now != nil && now.name == name {
		now.stop()
		<-now.done
	}
	if err := m.change(name, end); err != nil {
		return err
	}
	if err := m.takeOut(ctx, name); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.save(slices.DeleteFunc(slices.Clone(m.functions), func(f function) bool { return f.Name == name })); err != nil {
		return err
	}
	delete(m.checks, name)
	delete(m.runs, name)
	delete(m.isFailing, name)
	p.seen = slices.DeleteFunc(p.seen, func(seen string) bool { return seen == name })
	return os.RemoveAll(m.private(name))
}

// takeOut takes a function out of the machine.
func (m *Manager) takeOut(ctx context.Context, name string) error {
	f, err := m.get(name)
	if err != nil || f.Last == 0 {
		return err
	}
	p := m.person(f.Person)
	release, err := p.machine.take(ctx)
	if err != nil {
		return err
	}
	defer release()
	if m.Count(f.Person) == 1 {
		m.forget(p)
		return m.machine.DeleteFunctions(ctx, f.Person)
	}
	people, err := m.machine.PeopleWithFunctions(ctx)
	if err != nil || !slices.Contains(people, f.Person) { // none was ever made, or it is gone
		return err
	}
	if err := m.openDoors(ctx, f.Person, name); err != nil {
		return err
	}
	_, err = steps{m.machine, f.Person, nil}.run(ctx, quickly, nil, "remove", name)
	return err
}

// forget is for a machine that has to be looked at again.
func (m *Manager) forget(p *person) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.isReady, p.doors = false, nil
}

// DeletePerson deletes all functions of somebody.
func (m *Manager) DeletePerson(ctx context.Context, person string) (err error) {
	for _, f := range m.all(person) {
		if f.Person == person {
			err = errors.Join(err, m.Delete(ctx, f.Name))
		}
	}
	return err
}

// Log returns the text of a deployment, also while it goes on.
func (m *Manager) Log(name string, number int) (string, error) {
	f, err := m.get(name)
	if err != nil {
		return "", err
	}
	if f.deployment(number) == nil {
		return "", project.InputError("This deployment does not exist")
	}
	raw, err := os.ReadFile(m.logFile(name, number))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(raw), err
}

// ask counts what the dashboard asks the functions of a person at the same time.
func (m *Manager) ask(id string) (done func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.of(id)
	if p.asked >= maxAsked {
		return nil, errBusy
	}
	p.asked++
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		p.asked--
	}, nil
}

// Output returns what a function has printed lately, and what systemd says about it.
func (m *Manager) Output(ctx context.Context, name string) (string, error) {
	f, err := m.get(name)
	if err != nil || f.Live == 0 {
		return "", err
	}
	done, err := m.ask(f.Person)
	if err != nil {
		return "", err
	}
	defer done()
	text, err := steps{m.machine, f.Person, nil}.run(ctx, quickly, nil, "output", name, strconv.Itoa(outputLines))
	var clean bytes.Buffer
	log := buildlog.New(&clean, f.Env)
	_, _ = log.Write([]byte(text))
	_ = log.Close()
	return clean.String(), err
}

func (m *Manager) private(name string) string { return filepath.Join(m.dir, name) }
func (m *Manager) keyFile(name string) string { return filepath.Join(m.dir, name, "key") }
func (m *Manager) logFile(name string, number int) string {
	return filepath.Join(m.dir, name, strconv.Itoa(number)+".log")
}
