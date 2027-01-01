// Package backups protects the owner's data in two ways: snapshots on the VPS against mistakes, and encrypted copies
// at a place outside the VPS against the loss of its disk.
package backups

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // the VPS may not have the time zones

	"vps-control/internal/project"
)

type Projects interface {
	Snapshots(ctx context.Context) ([]project.Snapshots, error)
	TakeSnapshot(ctx context.Context, name string, isAutomatic bool) error
	DeleteSnapshot(ctx context.Context, name, snapshot string) error
	RestoreSnapshot(ctx context.Context, name, snapshot string) error
	CopySnapshot(ctx context.Context, name, snapshot, as string) error
	Space(ctx context.Context) (free, total uint64, err error)
	Read(ctx context.Context, name string, copy func(ctx context.Context, saved project.Saved, snapshot string) error) error
	Write(ctx context.Context, name string, saved project.Saved, start bool, fill func(ctx context.Context, dataset string) error) error
	SetStorage(ctx context.Context, name string, on bool) error
	RemoveUnfinished(ctx context.Context) (names []string, err error)
}

type Store interface {
	Backups(value any) error
	SetBackups(value any) error
	// BackupsIn is what Backups was when the file was made by SaveCopy.
	BackupsIn(path string, value any) error
	BackupResults(value any) error
	SetBackupResults(value any) error
	SaveCopy(path string) error
}

// Folder is data outside the projects. It has no snapshots, only copies outside the VPS.
//
// To back up one more, add it to Parts.Folders. If its files belong to another user than the dashboard's, bringing
// them back needs root: then add its path to restorable in worker.go, with the work that it takes, and to
// ReadWritePaths in vps-control-copy.service.
type Folder struct {
	Name  string // lowercase letters, digits and hyphens. It marks the copies, so it must never change
	Label string // for the owner
	Path  string // copied by root, so it does not matter whose files they are
	// InUse is false as long as there is nothing to copy.
	InUse func() bool
	// Prepare brings the files into a state that can be copied. What it returns is kept with the copy. It is nil when the
	// files can be copied as they are, and then Restore gets no description.
	Prepare func(ctx context.Context) (description any, err error)
	// Restore calls fill, which replaces everything at Path with the files of a copy, and does what is needed before and
	// after it. size is in bytes.
	Restore func(ctx context.Context, size uint64, description json.RawMessage, fill func(ctx context.Context) error) error
}

type Parts struct {
	Store    Store
	Projects Projects
	Dir      string // of the dashboard's data
	Folders  []Folder
	// Alert reports a problem once, and once more when it is over.
	Alert func(key string, isBad bool, message string)
	// Event tells about something that happened while nobody was waiting for it.
	Event func(message string, ok bool)
	// Export writes the files to a directory that the dashboard keeps next to its database.
	Export func(dir string) error
	// Cache is a directory for what can be read again from the place outside.
	Cache string
	// IsPaused is true while the VPS is being updated. Nothing starts by itself then.
	IsPaused func() bool
	// IsFunction says that a function has the name. A project never comes back under it, because both would have one address.
	IsFunction func(name string) bool
	// Import takes over the dashboard's settings from a directory with copies of its files.
	Import func(dir string) error
	// Reconnect leads the domains of a project to it again, and with "" those of all sites and of Storage.
	Reconnect func(ctx context.Context, project string) error
}

// Settings are what the owner chooses.
type Settings struct {
	Time         string `json:"time"` // HH:MM
	Zone         string `json:"zone"` // such as Asia/Tokyo, or "" for the zone of the VPS, until the page tells that of the owner
	SnapshotDays int    `json:"snapshotDays"`
	CopyDays     int    `json:"copyDays"`
	UploadMbit   int    `json:"uploadMbit"` // 0 is no limit
}

type target struct {
	repository
	// Confirmed is true once the owner has shown that the password is kept elsewhere. Nothing is copied before.
	Confirmed bool `json:"confirmed"`
	// Waiting is true when the place already had backups, until the owner has restored them or chosen to go on without.
	// A copy of an empty new VPS would be newer than those, so restoring would take it instead.
	Waiting bool `json:"waiting"`
	// KeepAll is true when the place already had backups, until it is known for how long to keep them: from the settings
	// of the old VPS, or from the owner. The default could delete most of what is there.
	KeepAll bool `json:"keepAll"`
}

type settings struct {
	Settings
	Target *target `json:"target"`
}

// record is how the last try went, in milliseconds since 1970.
type record struct {
	OK    int64  `json:"ok"` // the last one that worked
	Tried int64  `json:"tried"`
	Error string `json:"error"` // of the last one
}

type results struct {
	Snapshots map[string]record `json:"snapshots"` // by subject
	Copies    map[string]record `json:"copies"`
	Upkeep    record            `json:"upkeep"`
	Size      uint64            `json:"size"` // of everything at the place outside, in bytes
	// Unfreed is true when the owner has deleted copies, but not yet what only those needed.
	Unfreed bool `json:"unfreed"`
}

// Working is what is being copied right now.
type Working struct {
	What  string `json:"what"`
	Done  uint64 `json:"done"` // bytes
	Total uint64 `json:"total"`
}

type Manager struct {
	Parts
	program string // restic
	worker  worker
	used    func(ctx context.Context, dataset string) (uint64, error)
	wait    time.Duration // after a start, so that the VPS and its projects come first

	// changing is held while the place outside is set up or left.
	changing sync.Mutex

	mu       sync.Mutex
	settings settings
	results  results
	copies   []Copy    // at the place outside, oldest first
	isListed bool      // copies is known
	problem  string    // why the place cannot be used
	retryAt  time.Time // when to try it again
	freeAt   time.Time // when to try again to free the space of deleted copies
	asked    time.Time // when the owner last wanted a backup of everything at once
	started  time.Time
	placed   time.Time // when copies to the place could begin, if that was after the start
	raised   map[alertKey]bool
	working  *Working

	turn turn
}

// defaults are nobody's choice.
var defaults = Settings{Time: "03:00", SnapshotDays: 7, CopyDays: 30}

func New(parts Parts) (*Manager, error) {
	m := &Manager{Parts: parts, program: Program, worker: &unitWorker{dir: parts.Dir}, used: used, wait: 2 * time.Minute, started: time.Now(), raised: map[alertKey]bool{}, turn: newTurn()}
	m.Folders = append([]Folder{m.dashboard()}, parts.Folders...)
	m.settings.Settings = defaults
	if err := errors.Join(parts.Store.Backups(&m.settings), parts.Store.BackupResults(&m.results)); err != nil {
		return nil, err
	}
	if m.results.Snapshots == nil {
		m.results.Snapshots = map[string]record{}
	}
	if m.results.Copies == nil {
		m.results.Copies = map[string]record{}
	}
	return m, nil
}

func refuse(format string, args ...any) error {
	return project.InputError(fmt.Sprintf(format, args...))
}

func (m *Manager) current() settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

func (m *Manager) save(change func(*settings)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.settings
	change(&next)
	if err := m.Store.SetBackups(next); err != nil {
		return err
	}
	m.settings = next
	return nil
}

func (s Settings) check() error {
	_, badTime := time.Parse("15:04", s.Time)
	_, badZone := time.LoadLocation(s.Zone)
	switch {
	case badTime != nil || len(s.Time) != 5:
		return refuse("The time must look like 03:00")
	case badZone != nil || s.Zone == "Local":
		return refuse("This time zone is not known")
	case s.SnapshotDays < 1 || s.SnapshotDays > 90:
		return refuse("Snapshots can be kept from 1 to 90 days")
	case s.CopyDays < 1 || s.CopyDays > 3650:
		return refuse("Copies can be kept from 1 to 3650 days")
	case s.UploadMbit < 0 || s.UploadMbit > 10000:
		return refuse("The upload limit must be from 0 to 10000 Mbit/s")
	}
	return nil
}

func (m *Manager) SaveSettings(s Settings) error {
	if err := s.check(); err != nil {
		return err
	}
	return m.save(func(now *settings) {
		zoned := now.Settings
		zoned.Zone = s.Zone
		// The page tells the zone by itself, together with the rest as it is. That is no choice of the owner.
		if isChoice := now.Zone != "" || s != zoned; isChoice && now.Target != nil {
			chosen := *now.Target
			chosen.KeepAll = false
			now.Target = &chosen
		}
		now.Settings = s
	})
}

// takeOver brings back the schedule from the dashboard settings in dir, but never the place. Going back must not delete
// anything: backups are only kept for a shorter time than now when nobody has chosen that here yet, but somebody had there.
//
// isLast says that this is the newest copy at the place. An older one does not tell how long copies were kept in the end.
func (m *Manager) takeOver(dir string, isLast bool) error {
	var saved settings
	if err := m.Store.BackupsIn(filepath.Join(dir, databaseFile), &saved); err != nil {
		return err
	}
	old := saved.Settings
	if old == (Settings{}) { // nothing was saved yet
		return nil
	}
	if err := old.check(); err != nil {
		return err
	}
	isAgeKnown := isLast && saved.Target != nil && !saved.Target.KeepAll
	return m.save(func(now *settings) {
		next := old
		next.Zone = cmp.Or(old.Zone, now.Zone)
		next.SnapshotDays, next.CopyDays = max(old.SnapshotDays, now.SnapshotDays), max(old.CopyDays, now.CopyDays)
		if t := now.Target; t != nil && t.KeepAll && isAgeKnown {
			known := *t
			known.KeepAll = false
			now.Target = &known
			if now.SnapshotDays == defaults.SnapshotDays {
				next.SnapshotDays = old.SnapshotDays
			}
			if now.CopyDays == defaults.CopyDays {
				next.CopyDays = old.CopyDays
			}
		}
		now.Settings = next
	})
}

// scheduled is the last moment at which backups were due.
func (s Settings) scheduled(now time.Time) time.Time {
	zone := time.Local
	if s.Zone != "" {
		if found, err := time.LoadLocation(s.Zone); err == nil {
			zone = found
		}
	}
	at, _ := time.Parse("15:04", s.Time) // was checked when it was set
	now = now.In(zone)
	due := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, zone)
	if due.After(now) {
		due = time.Date(now.Year(), now.Month(), now.Day()-1, at.Hour(), at.Minute(), 0, 0, zone)
	}
	return due
}

// Item is a project or folder in the list for the owner. Times are in milliseconds since 1970, and 0 is never.
type Item struct {
	Kind          string  `json:"kind"` // project or folder
	Name          string  `json:"name"`
	Label         string  `json:"label"`
	Exists        bool    `json:"exists"` // false when only copies are left
	Snapshots     int     `json:"snapshots"`
	SnapshotSize  *uint64 `json:"snapshotSize"`
	LastSnapshot  int64   `json:"lastSnapshot"`
	SnapshotError string  `json:"snapshotError"`
	Copies        int     `json:"copies"`
	LastCopy      int64   `json:"lastCopy"`
	CopySize      uint64  `json:"copySize"` // of the files in the last one
	CopyError     string  `json:"copyError"`
}

// Place is the target as the owner sees it. It never contains a secret.
type Place struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Folder    string `json:"folder"`
	Confirmed bool   `json:"confirmed"`
	Waiting   bool   `json:"waiting"` // nothing is copied until the owner decides about the backups that were there
	Size      uint64 `json:"size"`
	CheckedAt int64  `json:"checkedAt"`
	Error     string `json:"error"`
	Listed    bool   `json:"listed"` // the copies are known, which takes a moment after a start
}

type State struct {
	Settings   Settings `json:"settings"`
	NextRun    int64    `json:"nextRun"`
	SpaceFree  uint64   `json:"spaceFree"`
	SpaceTotal uint64   `json:"spaceTotal"`
	Items      []Item   `json:"items"`
	Place      *Place   `json:"place"`
	Working    *Working `json:"working"`
}

func (m *Manager) State(ctx context.Context) (State, error) {
	projects, err := m.Projects.Snapshots(ctx)
	if err != nil {
		return State{}, err
	}
	free, total, err := m.Projects.Space(ctx)
	if err != nil {
		return State{}, err
	}
	own := m.ownSnapshots()
	m.mu.Lock()
	defer m.mu.Unlock()
	s := State{Settings: m.settings.Settings, SpaceFree: free, SpaceTotal: total, Items: []Item{}, Working: m.working}
	// Not simply a day later, because of summer time.
	s.NextRun = m.settings.scheduled(m.settings.scheduled(time.Now()).Add(36 * time.Hour)).UnixMilli()

	add := func(item Item, snapshots []project.Snapshot) {
		subject := item.Kind + ":" + item.Name
		item.SnapshotError, item.CopyError = m.results.Snapshots[subject].Error, m.results.Copies[subject].Error
		if item.Snapshots = len(snapshots); item.Snapshots > 0 {
			item.LastSnapshot = snapshots[len(snapshots)-1].CreatedAt
		}
		for _, c := range m.copies {
			if c.subject == subject {
				item.Copies++
				item.LastCopy, item.CopySize = c.CreatedAt, c.Size
			}
		}
		s.Items = append(s.Items, item)
	}
	known := map[string]bool{}
	for _, p := range projects {
		known[projectTag+p.Project] = true
		add(Item{Kind: "project", Name: p.Project, Label: p.Project, Exists: true, SnapshotSize: p.Size}, p.List)
	}
	for _, c := range m.copies {
		if name, ok := strings.CutPrefix(c.subject, projectTag); ok && !known[c.subject] {
			known[c.subject] = true
			add(Item{Kind: "project", Name: name, Label: name}, nil)
		}
	}
	slices.SortFunc(s.Items, func(a, b Item) int { return cmp.Compare(a.Name, b.Name) })
	for i, f := range m.Folders {
		switch {
		case i == 0:
			add(Item{Kind: "folder", Name: f.Name, Label: f.Label, Exists: true}, own)
		case f.InUse() || slices.ContainsFunc(m.copies, func(c Copy) bool { return c.subject == folderTag+f.Name }):
			add(Item{Kind: "folder", Name: f.Name, Label: f.Label, Exists: f.InUse()}, nil)
		}
	}
	if t := m.settings.Target; t != nil {
		s.Place = &Place{Endpoint: t.Endpoint, Region: t.Region, Bucket: t.Bucket, Folder: t.Folder, Confirmed: t.Confirmed, Waiting: t.Waiting,
			Size: m.results.Size, CheckedAt: m.results.Upkeep.OK, Error: cmp.Or(m.problem, m.results.Upkeep.Error), Listed: m.isListed}
	}
	return s, nil
}

// Versions are the states that a project or folder can go back to, oldest first.
type Versions struct {
	Snapshots []project.Snapshot `json:"snapshots"`
	Copies    []Copy             `json:"copies"`
}

func (m *Manager) Versions(ctx context.Context, kind, name string) (Versions, error) {
	v := Versions{Snapshots: []project.Snapshot{}, Copies: []Copy{}}
	if kind == "project" {
		projects, err := m.Projects.Snapshots(ctx)
		if err != nil {
			return v, err
		}
		for _, p := range projects {
			if p.Project == name {
				v.Snapshots = p.List
			}
		}
	} else if name == dashboardFolder {
		v.Snapshots = m.ownSnapshots()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.copies {
		if c.subject == kind+":"+name {
			v.Copies = append(v.Copies, c)
		}
	}
	return v, nil
}

// restic is the program with the place that is set up.
func (m *Manager) restic(r repository) restic {
	return restic{program: m.program, cache: m.cache(), repository: r, uploadKBps: m.uploadKBps()}
}

func (m *Manager) cache() string { return filepath.Join(m.Cache, "restic") }

// IsBusy says whether a copy, a restore or a check is running.
func (m *Manager) IsBusy() bool { return len(m.turn.taken) > 0 }

func (m *Manager) uploadKBps() int { return m.current().UploadMbit * 1000 / 8 }

// place returns the target, and refuses when it is not ready.
func (m *Manager) place() (target, error) {
	t := m.current().Target
	if t == nil || !t.Confirmed {
		return target{}, refuse("Copies outside the VPS are not set up yet")
	}
	return *t, nil
}

// refresh reads the list of copies.
func (m *Manager) refresh(ctx context.Context, isUrgent bool) error {
	t, err := m.place()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	copies, err := m.restic(t.repository).copies(ctx, isUrgent)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		if ctx.Err() == nil || ctx.Err() == context.DeadlineExceeded {
			m.problem = err.Error()
		}
		return err
	}
	m.copies, m.isListed, m.problem = copies, true, ""
	return nil
}

func (m *Manager) setWorking(w *Working) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.working = w
}

func (m *Manager) progress(what string) func(done, total uint64) {
	return func(done, total uint64) { m.setWorking(&Working{what, done, total}) }
}
