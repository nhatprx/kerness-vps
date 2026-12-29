package update

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vps-control/internal/deploykey"
)

const (
	checkEvery  = 6 * time.Hour
	followEvery = time.Second
	// startsWithin and endsWithin are when an update that says nothing more is no longer waited for. The unit has the
	// same limit for all of it.
	startsWithin = 30 * time.Second
	endsWithin   = 35 * time.Minute
)

type Store interface {
	Update(value any) error
	SetUpdate(value any) error
}

// told remembers across restarts what is in the events already.
type told struct {
	Version string `json:"version"` // the newest one
	Result  int64  `json:"result"`  // the time of Status
}

// Offer is a newer version.
type Offer struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
}

type State struct {
	Current   string  `json:"current"`
	Offer     *Offer  `json:"offer"`
	CheckedAt *int64  `json:"checkedAt"` // the last time that GitHub answered
	Error     *string `json:"error"`     // of the last check
	DeployKey string  `json:"deployKey"` // the public half, "" when there is none
	Run       *Status `json:"run"`       // the last update, or the one going on
	IsRunning bool    `json:"isRunning"`
}

// Updater is the part of the dashboard. Nothing depends on it being honest: root checks everything again.
type Updater struct {
	dir    string
	folder string
	store  Store
	begin  func(ctx context.Context, unit string) error
	notice func(message string, ok bool)
	fetch  fetcher

	checking sync.Mutex // one check at a time
	starts   chan struct{}

	mu        sync.Mutex
	told      told
	offer     *Offer
	checkedAt time.Time
	err       error
	asked     Status // the update that was asked for last
}

// New needs begin to start a unit without waiting for it.
func New(dir string, store Store, begin func(ctx context.Context, unit string) error, notice func(message string, ok bool)) (*Updater, error) {
	u := &Updater{dir: dir, folder: folder, store: store, begin: begin, notice: notice, starts: make(chan struct{}, 1)}
	u.fetch = func(ctx context.Context, version string, out io.Writer) error { return Fetch(ctx, dir, version, out) }
	return u, store.Update(&u.told)
}

func (u *Updater) State() (State, error) {
	public := ""
	if exists(u.keyFile()) {
		key, err := deploykey.Open(u.keyFile())
		if err != nil {
			return State{}, err
		}
		public = key.Public
	}
	run, isRunning, err := u.progress()
	if err != nil {
		return State{}, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	s := State{Current: Version, Offer: u.offer, DeployKey: public, Run: run, IsRunning: isRunning}
	if !u.checkedAt.IsZero() {
		at := u.checkedAt.UnixMilli()
		s.CheckedAt = &at
	}
	if u.err != nil {
		text := u.err.Error()
		s.Error = &text
	}
	return s, nil
}

// progress puts together what was asked for and what root has written since.
func (u *Updater) progress() (run *Status, isRunning bool, err error) {
	run, err = readStatus(u.folder)
	if err != nil {
		return nil, false, err
	}
	u.mu.Lock()
	asked := u.asked
	u.mu.Unlock()
	if asked.At != 0 && (run == nil || run.At < asked.At) {
		if isRunning = time.Since(time.UnixMilli(asked.At)) < startsWithin; !isRunning {
			asked.Stage, asked.Error = Refused, "The update did not start"
		}
		return &asked, isRunning, nil
	}
	return run, run != nil && !run.ended() && time.Since(time.UnixMilli(run.At)) < endsWithin, nil
}

// IsRunning says that changes have to wait. Work that has begun would be cut off when the dashboard stops. And if the new
// version does not work, the data goes back too: a device that was just deleted would be let in again.
func (u *Updater) IsRunning() bool {
	_, isRunning, err := u.progress()
	return err == nil && isRunning
}

// WaitForEnd returns when no update is running, or when ctx ends.
func (u *Updater) WaitForEnd(ctx context.Context) {
	for u.IsRunning() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(followEvery):
		}
	}
}

// Check looks for a new version now.
func (u *Updater) Check(ctx context.Context) error {
	u.checking.Lock()
	defer u.checking.Unlock()
	release, err := u.fetch.latest(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.err = err; err != nil {
		return err
	}
	u.checkedAt, u.offer = time.Now(), nil
	if !release.isNews(Version) {
		return nil
	}
	u.offer = &Offer{release.Version, release.Notes}
	if release.Version != u.told.Version {
		next := u.told
		next.Version = release.Version
		if err := u.store.SetUpdate(next); err != nil {
			return err
		}
		u.told = next
		go u.notice("Version "+release.Version+" is available. See Settings", true)
	}
	return nil
}

// Start asks for an update to version, which has to be the one on offer.
func (u *Updater) Start(ctx context.Context, version string) error {
	_, isRunning, err := u.progress()
	if err != nil {
		return err
	}
	if isRunning {
		return ErrRunning
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.offer == nil || u.offer.Version != version {
		return ErrNoOffer
	}
	before := u.asked
	u.asked = Status{Stage: Starting, Version: version, From: Version, At: time.Now().UnixMilli()}
	if err := u.begin(ctx, "vps-control-update@"+version+".service"); err != nil {
		u.asked = before
		return err
	}
	select {
	case u.starts <- struct{}{}:
	default:
	}
	return nil
}

var (
	ErrRunning = errors.New("An update is running already")
	ErrNoOffer = errors.New("This version is not on offer. Check for new versions first")
	ErrHasKey  = errors.New("There is a deploy key already")
)

func (u *Updater) keyFile() string { return filepath.Join(u.dir, keyFile) }

// CreateKey makes the deploy key that opens the repository while that is private.
func (u *Updater) CreateKey() error {
	u.checking.Lock()
	defer u.checking.Unlock()
	if exists(u.keyFile()) {
		return ErrHasKey
	}
	_, err := deploykey.Open(u.keyFile())
	return err
}

func (u *Updater) DeleteKey() error {
	u.checking.Lock()
	defer u.checking.Unlock()
	if err := os.Remove(u.keyFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Run looks for new versions, and tells how updates ended, until ctx does.
func (u *Updater) Run(ctx context.Context) {
	go u.follow(ctx)
	if _, err := PublicKey(); err != nil {
		u.mu.Lock()
		u.err = err
		u.mu.Unlock()
		return
	}
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		if err := u.Check(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Could not look for a new version: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// follow also runs in the new version: the update ends only after that has worked for a while.
func (u *Updater) follow(ctx context.Context) {
	for {
		run, isRunning, err := u.progress()
		if err != nil {
			log.Printf("Could not read how the update went: %v", err)
		}
		if isRunning {
			select {
			case <-ctx.Done():
				return
			case <-time.After(followEvery):
			}
			continue
		}
		if run != nil {
			u.tell(*run)
		}
		select {
		case <-ctx.Done():
			return
		case <-u.starts:
		}
	}
}

func (u *Updater) tell(s Status) {
	u.mu.Lock()
	isTold := s.At == u.told.Result
	next := u.told
	next.Result = s.At
	u.told = next
	u.mu.Unlock()
	if isTold {
		return
	}
	if err := u.store.SetUpdate(next); err != nil {
		log.Printf("Could not save how the update went: %v", err)
	}
	reason := strings.TrimRight(s.Error, ".")
	switch s.Stage {
	case Done:
		u.notice("Updated to version "+s.Version, true)
	case Undone:
		u.notice("The update to version "+s.Version+" did not work, so the VPS went back to version "+s.From+": "+reason, false)
	case Refused:
		u.notice("The update to version "+s.Version+" did not start, and nothing was changed: "+reason, false)
	default:
		u.notice("The update to version "+s.Version+" did not end. The log of vps-control-update says why", false)
	}
}
