// Package agentkeys knows the keys that people make for their AI coding agents, and for other programs that deploy for
// them. A key works for its person, but only for the little that internal/server opens to keys.
package agentkeys

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/project"
)

const (
	// Prefix lets people and scanners of repositories see what such a text is.
	Prefix = "krn_"
	// MaxOfPerson is how many a person can have at a time.
	MaxOfPerson = 10
	// useEvery is how often the time of the last use goes to the disk.
	useEvery = time.Minute
)

// Lives are the days that a key can work.
var Lives = []int{7, 30, 90}

const (
	errBadName = project.InputError("The name of a key has letters, digits, spaces, dots, hyphens and underscores, starts with a letter or digit, and has at most 30 characters")
	errTaken   = project.InputError("You have a key with this name already")
	errBadLife = project.InputError("A key can work for 7, 30 or 90 days")
	errTooMany = project.InputError("You can have at most 10 keys. Delete one first")
	errNone    = project.InputError("Choose at least one instance for this key, or let it make new ones")
	ErrMissing = project.InputError("This key does not exist")
)

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,29}$`)

type Store interface {
	AgentKeys(value any) error
	SetAgentKeys(value any) error
}

// Key is what is known about one, without the key itself. Times are in milliseconds.
type Key struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Person string `json:"person"` // the ID
	// All is for every project and static site that the person may manage, also later ones. Otherwise Projects names them:
	// a project and a site never have the same name.
	All       bool     `json:"all"`
	Projects  []string `json:"projects"` // replaced as a whole, never changed in place
	MayCreate bool     `json:"mayCreate"`
	// MayReadGitHub is for choosing private repositories through the GitHub account of the person.
	MayReadGitHub bool  `json:"mayReadGitHub"`
	CreatedAt     int64 `json:"createdAt"`
	Until         int64 `json:"until"`
	UsedAt        int64 `json:"usedAt"` // 0 for never
}

// key is never given out.
type key struct {
	Key
	// Hash needs no salt and is not slow: nobody can guess 128 random bits.
	Hash string `json:"hash"`
	// Stamp is that of the password which the person had. See accounts.Manager.Stamp.
	Stamp string `json:"stamp"`
}

type Manager struct {
	store Store
	// stamp changes with the password of a person, and is "" for one who may not sign in.
	stamp func(person string) string
	now   func() time.Time

	mu    sync.Mutex
	keys  []key
	saved map[string]time.Time // the last use that is on the disk, by ID
}

func New(store Store, stamp func(person string) string) (*Manager, error) {
	m := &Manager{store: store, stamp: stamp, now: time.Now, saved: map[string]time.Time{}}
	return m, store.AgentKeys(&m.keys)
}

func hashOf(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (m *Manager) works(k key) bool {
	return m.now().UnixMilli() < k.Until && k.Stamp != "" && k.Stamp == m.stamp(k.Person)
}

// save needs the lock. What is in memory is always what is on disk. Keys that have ended go with the next change.
func (m *Manager) save(next []key) error {
	next = slices.DeleteFunc(slices.Clone(next), func(k key) bool { return !m.works(k) })
	if err := m.store.SetAgentKeys(next); err != nil {
		return err
	}
	m.keys = next
	return nil
}

// Make returns the key itself, which is not kept.
func (m *Manager) Make(want Key, days int) (made Key, secret string, err error) {
	want.Name = strings.TrimSpace(want.Name)
	switch {
	case !validName.MatchString(want.Name):
		return made, "", errBadName
	case !slices.Contains(Lives, days):
		return made, "", errBadLife
	case !want.All && len(want.Projects) == 0 && !want.MayCreate:
		return made, "", errNone
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	theirs := 0
	for _, k := range m.keys {
		if k.Person != want.Person || !m.works(k) {
			continue
		}
		if theirs++; strings.EqualFold(k.Name, want.Name) {
			return made, "", errTaken
		}
	}
	if theirs >= MaxOfPerson {
		return made, "", errTooMany
	}
	now := m.now()
	want.ID, want.CreatedAt, want.Until, want.UsedAt = "k-"+strings.ToLower(rand.Text()), now.UnixMilli(), now.AddDate(0, 0, days).UnixMilli(), 0
	want.Projects = append([]string{}, want.Projects...)
	if want.All {
		want.Projects = []string{}
	}
	secret = Prefix + rand.Text()
	next := append(slices.Clone(m.keys), key{want, hashOf(secret), m.stamp(want.Person)})
	if err := m.save(next); err != nil {
		return made, "", err
	}
	return want, secret, nil
}

// Find returns the key of a request, while it works.
func (m *Manager) Find(secret string) (Key, bool) {
	hash := []byte(hashOf(secret))
	m.mu.Lock()
	defer m.mu.Unlock()
	found := -1
	for i, k := range m.keys { // all of them, so that the time says nothing
		if subtle.ConstantTimeCompare(hash, []byte(k.Hash)) == 1 {
			found = i
		}
	}
	if found < 0 || !m.works(m.keys[found]) {
		return Key{}, false
	}
	return m.keys[found].Key, true
}

// Get returns a key as it is now, while it works.
func (m *Manager) Get(id string) (Key, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.keys {
		if k.ID == id && m.works(k) {
			return k.Key, true
		}
	}
	return Key{}, false
}

// Of returns the keys of a person, the newest first.
func (m *Manager) Of(person string) []Key {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []Key{}
	for _, k := range m.keys {
		if k.Person == person && m.works(k) {
			list = append(list, k.Key)
		}
	}
	slices.SortStableFunc(list, func(a, b Key) int { return cmp.Compare(b.CreatedAt, a.CreatedAt) })
	return list
}

// Used notes that a key was used just now. It is only for the eye, so it may be behind by a moment after a restart.
func (m *Manager) Used(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.keys, func(k key) bool { return k.ID == id })
	if i < 0 {
		return
	}
	now := m.now()
	m.keys[i].UsedAt = now.UnixMilli()
	if now.Sub(m.saved[id]) >= useEvery {
		m.saved[id] = now
		_ = m.save(m.keys)
	}
}

// Remove takes back a key of a person.
func (m *Manager) Remove(person, id string) (Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.keys, func(k key) bool { return k.ID == id && k.Person == person })
	if i < 0 {
		return Key{}, ErrMissing
	}
	gone := m.keys[i].Key
	delete(m.saved, id)
	return gone, m.save(slices.Delete(slices.Clone(m.keys), i, i+1))
}

// EndOf takes back all keys of a person.
func (m *Manager) EndOf(person string) error {
	return m.edit(func(k *key) (isChanged, isGone bool) { return false, k.Person == person })
}

// Include gives a key the project that it has just made.
func (m *Manager) Include(id, name string) error {
	return m.edit(func(k *key) (isChanged, isGone bool) {
		if k.ID != id || k.All || slices.Contains(k.Projects, name) {
			return false, false
		}
		k.Projects = append(slices.Clone(k.Projects), name)
		return true, false
	})
}

// ForgetProject is for one that is gone, so that a later one of the same name is not in any key.
func (m *Manager) ForgetProject(name string) error {
	return m.edit(func(k *key) (isChanged, isGone bool) {
		if !slices.Contains(k.Projects, name) {
			return false, false
		}
		k.Projects = slices.DeleteFunc(slices.Clone(k.Projects), func(one string) bool { return one == name })
		return true, false
	})
}

func (m *Manager) edit(one func(*key) (isChanged, isGone bool)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next, isAny := []key{}, false
	for _, k := range m.keys {
		isChanged, isGone := one(&k)
		isAny = isAny || isChanged || isGone
		if !isGone {
			next = append(next, k)
		}
	}
	if !isAny {
		return nil
	}
	return m.save(next)
}
