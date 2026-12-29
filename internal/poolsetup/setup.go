package poolsetup

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/system"
)

const (
	usualRepository = "Rokotix/agent-pool"

	checkEvery     = 12 * time.Hour
	askWithin      = time.Minute
	downloadWithin = 15 * time.Minute
	installWithin  = 35 * time.Minute // a little more than the unit allows
	lookEvery      = 500 * time.Millisecond
	// toleratedRestarts keeps one crash from looking like a program that does not work.
	toleratedRestarts = 2
)

// ErrBusy asks for patience.
var ErrBusy = errors.New("The VPS is still working on Agent Pool. Wait until it is done")

type Store interface {
	Pool(value any) error
	SetPool(value any) error
}

type Machine interface {
	ServiceAction(ctx context.Context, name string, verb system.Verb) error
	ServiceState(ctx context.Context, name string) (active string, restarts int, err error)
}

type settings struct {
	Repository string `json:"repository"` // "" until GitHub let the VPS read it
	Latest     string `json:"latest"`     // the newest release that is known
}

type Condition string

const (
	Missing  Condition = "missing"
	Stopped  Condition = "stopped"
	Starting Condition = "starting"
	Failing  Condition = "failing" // starts again and again
	Running  Condition = "running"
)

// State is what the owner sees.
type State struct {
	Condition Condition `json:"condition"`
	Version   string    `json:"version"` // "" while it is missing
	Newer     string    `json:"newer"`   // a release to update to, or ""
	// HasData says that accounts are on the VPS. They stay when only the program is removed.
	HasData bool `json:"hasData"`
	// Step is what the VPS is doing right now, or "".
	Step  string `json:"step"`
	Error string `json:"error"` // of the last work
	// Repository is the usual one as long as IsConnected is false.
	Repository  string `json:"repository"`
	IsConnected bool   `json:"isConnected"`
	PublicKey   string `json:"publicKey"`
}

type Setup struct {
	store   Store
	machine Machine
	running func(context.Context) bool
	notice  func(message string, ok bool)
	folder  string

	program, accounts, status string
	fetch                     fetcher

	mu       sync.Mutex
	key      deploykey.Key
	settings settings
	step     string
	err      error
}

// fetcher gets releases of a repository.
type fetcher interface {
	newest(ctx context.Context, key deploykey.Key, repository string) (tag string, err error)
	download(ctx context.Context, key deploykey.Key, repository, tag, file string) error
}

// New needs the data directory of the dashboard, and a way to see whether Agent Pool answers.
func New(dir string, store Store, machine Machine, running func(context.Context) bool, notice func(message string, ok bool)) (*Setup, error) {
	s := &Setup{store: store, machine: machine, running: running, notice: notice, folder: filepath.Join(dir, Folder),
		program: program, accounts: accounts, status: statusFile, fetch: github{}}
	var err error
	if s.key, err = deploykey.Open(s.keyFile()); err != nil {
		return nil, err
	}
	return s, store.Pool(&s.settings)
}

func (s *Setup) keyFile() string { return filepath.Join(s.folder, "deploy-key") }

func (s *Setup) State(ctx context.Context) State {
	condition, installed := s.look(ctx)
	root := s.root()
	s.mu.Lock()
	defer s.mu.Unlock()
	state := State{Condition: condition, Version: installed, Step: s.step, Error: root.Error,
		Repository: s.settings.Repository, IsConnected: s.settings.Repository != "", PublicKey: s.key.Public}
	if root.Step != "" { // it knows better, and goes on when the dashboard restarts
		state.Step = root.Step
	}
	if s.err != nil {
		state.Error = s.err.Error()
	}
	if state.Step != "" {
		state.Error = ""
	}
	if !state.IsConnected {
		state.Repository = usualRepository
	}
	if latest, ok := parseVersion(s.settings.Latest); ok && condition != Missing {
		if now, ok := parseVersion(installed); !ok || latest.isAfter(now) {
			state.Newer = s.settings.Latest
		}
	}
	_, err := os.Lstat(s.accounts)
	state.HasData = err == nil
	return state
}

func (v version) isAfter(other version) bool {
	for i := range v {
		if v[i] != other[i] {
			return v[i] > other[i]
		}
	}
	return false
}

func (s *Setup) look(ctx context.Context) (c Condition, installed string) {
	raw, err := os.ReadFile(filepath.Join(s.program, "package.json"))
	if err != nil {
		return Missing, ""
	}
	var about struct{ Version string }
	_ = json.Unmarshal(raw, &about)
	installed = "v" + about.Version // the releases of Agent Pool are named after it
	if s.running(ctx) {
		return Running, installed
	}
	active, restarts, err := s.machine.ServiceState(ctx, service)
	switch {
	case err != nil || active == "inactive" || active == "deactivating":
		return Stopped, installed
	case active == "failed" || restarts >= toleratedRestarts:
		return Failing, installed
	}
	return Starting, installed
}

// root reads what the installer says. There is nothing before its first work.
func (s *Setup) root() (now status) {
	if raw, err := os.ReadFile(s.status); err == nil {
		_ = json.Unmarshal(raw, &now)
	}
	return now
}

// begin starts work that outlives the request. State tells how it goes.
func (s *Setup) begin(step, done string, work func(context.Context) error) error {
	isRootBusy := s.root().Step != ""
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.step != "" || isRootBusy {
		return ErrBusy
	}
	s.step, s.err = step, nil
	go func() {
		err := work(context.Background())
		s.mu.Lock()
		s.step, s.err = "", err
		s.mu.Unlock()
		if err != nil {
			s.notice("Agent Pool: "+err.Error(), false)
		} else {
			s.notice(done, true)
		}
	}()
	return nil
}

func (s *Setup) setStep(step string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.step = step
}

func (s *Setup) current() (settings, deploykey.Key) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings, s.key
}

func (s *Setup) save(next settings) error {
	if err := s.store.SetPool(next); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = next
	return nil
}

// Install puts the newest release on the VPS, whether there is an older one or none.
func (s *Setup) Install(repository string) error {
	if err := deploykey.Check(repository); err != nil {
		return err
	}
	return s.begin("Asking GitHub for the newest version", "Installed the newest version of Agent Pool", func(ctx context.Context) error {
		tag, err := s.ask(ctx, repository)
		if err != nil {
			return err
		}
		s.setStep("Downloading Agent Pool " + tag)
		_, key := s.current()
		file := filepath.Join(s.folder, codeFile)
		defer os.Remove(file)
		downloading, cancel := context.WithTimeout(ctx, downloadWithin)
		defer cancel()
		if err := s.fetch.download(downloading, key, repository, tag, file); err != nil {
			return err
		}
		s.setStep("Installing Agent Pool " + tag)
		return s.handOver(ctx, request{Action: install})
	})
}

// Check looks for a newer release. State has the answer.
func (s *Setup) Check(ctx context.Context, repository string) error {
	if err := deploykey.Check(repository); err != nil {
		return err
	}
	_, err := s.ask(ctx, repository)
	return err
}

func (s *Setup) ask(ctx context.Context, repository string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, askWithin)
	defer cancel()
	_, key := s.current()
	tag, err := s.fetch.newest(ctx, key, repository)
	if err != nil {
		return "", err
	}
	if _, now := s.current(); now != key {
		return "", errors.New("Agent Pool was removed in the meantime")
	}
	return tag, s.save(settings{Repository: repository, Latest: tag})
}

// Remove takes the program away. The accounts stay unless they are to go too.
func (s *Setup) Remove(withAccounts bool) error {
	_, err := os.Lstat(s.program)
	wasInstalled := err == nil
	done := "Removed Agent Pool"
	switch {
	case !wasInstalled:
		done = "Deleted the accounts of Agent Pool"
	case withAccounts:
		done += " and its accounts"
	}
	return s.begin("Removing Agent Pool", done, func(ctx context.Context) error {
		if err := s.handOver(ctx, request{Action: remove, DeleteAccounts: withAccounts}); err != nil || !wasInstalled {
			return err
		}
		return s.forget()
	})
}

// forget throws the key away, since nothing needs it any more. The next installation starts with a new one.
func (s *Setup) forget() error {
	if err := os.Remove(s.keyFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	key, err := deploykey.Open(s.keyFile())
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.key = key
	s.mu.Unlock()
	return s.save(settings{})
}

// handOver lets root do its part, and waits for the outcome.
func (s *Setup) handOver(ctx context.Context, r request) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	file := filepath.Join(s.folder, requestFile)
	if err := writeWhole(file, raw, 0o600); err != nil {
		return err
	}
	isTaken := func() bool {
		_, err := os.Lstat(file)
		return errors.Is(err, fs.ErrNotExist)
	}
	// systemctl waits for the end, but not for as long as an installation may take. So its answer only counts when
	// the installer never saw the request. It may also have been running already, for the start of the VPS.
	for range 3 {
		if err = s.machine.ServiceAction(ctx, installer, "start"); isTaken() {
			break
		}
	}
	if !isTaken() {
		return errors.Join(errors.New("The installer of Agent Pool did not start"), err, os.Remove(file))
	}
	ctx, cancel := context.WithTimeout(ctx, installWithin)
	defer cancel()
	for {
		if now := s.root(); now.Error != "" {
			return errors.New(now.Error)
		} else if now.Step == "" {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("The installation takes too long. Restart the VPS, then try again")
		case <-time.After(lookEvery):
		}
	}
}

// Run looks for new releases until ctx ends.
func (s *Setup) Run(ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		// Quietly: the owner did not ask, and the internet may be gone for a while.
		if now, _ := s.current(); now.Repository != "" {
			_, _ = s.ask(ctx, now.Repository)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// github is the real fetcher.
type github struct{}

func (github) newest(ctx context.Context, key deploykey.Key, repository string) (string, error) {
	out, err := key.Git(ctx, "ls-remote", "--tags", "--refs", "--", deploykey.Address(repository), "v*")
	if err != nil {
		return "", err
	}
	return newestIn(out)
}

func newestIn(list string) (newest string, err error) {
	var best version
	for line := range strings.Lines(list) {
		_, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		tag := strings.TrimPrefix(name, "refs/tags/")
		if v, ok := parseVersion(tag); ok && (newest == "" || v.isAfter(best)) {
			newest, best = tag, v
		}
	}
	if newest == "" {
		return "", errNoRelease
	}
	return newest, nil
}

// download writes the parts of a release that a VPS needs into a tar file. Git checks nothing out, so nothing from
// the repository is ever run or followed here.
func (github) download(ctx context.Context, key deploykey.Key, repository, tag, file string) error {
	folder := filepath.Join(filepath.Dir(file), "download")
	if err := os.RemoveAll(folder); err != nil { // left by a download that was cut short
		return err
	}
	defer os.RemoveAll(folder)
	in := func(args ...string) error {
		_, err := key.Git(ctx, append([]string{"--git-dir=" + folder}, args...)...)
		return err
	}
	ref := "refs/tags/" + tag
	if err := in("init", "--quiet", "--bare", "--template="); err != nil {
		return err
	}
	if err := in("fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules", "--", deploykey.Address(repository), ref+":"+ref); err != nil {
		return err
	}
	err := in(append([]string{"archive", "--format=tar", "--output=" + file, ref, "--"}, contents...)...)
	if err != nil && strings.Contains(err.Error(), "pathspec") {
		return errNotAgentPool
	}
	return err
}
