// Package accounts knows the people who may use the dashboard, and what each of them may do.
package accounts

import (
	"cmp"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"vps-control/internal/config"
)

const (
	// Owner is the ID and the name of the owner. IDs of members never look like this.
	Owner = "owner"

	// temporaryLife is how long a password that the owner passes on opens the first sign-in.
	temporaryLife = 3 * 24 * time.Hour
	maxMembers    = 100
)

// Right is what a member may do with one project or static site. Everything else belongs to the owner.
type Right string

const (
	// View shows the state, the usage and the domains.
	View Right = "view"
	// Manage also starts, stops and restarts, and opens a root terminal inside.
	Manage Right = "manage"
)

// Person is somebody who signs in. The zero value may do nothing.
type Person struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Disabled bool             `json:"disabled,omitempty"`
	Rights   map[string]Right `json:"rights,omitempty"` // by project; replaced as a whole, never changed in place
	// Limits are for the projects that the person makes, and Own names those. An own project is in Rights too.
	Limits Limits   `json:"limits,omitzero"`
	Own    []string `json:"own,omitempty"` // replaced as a whole too
	// SiteRights and OwnSites are the same for static sites, see sites.go.
	SiteRights map[string]Right `json:"siteRights,omitempty"`
	OwnSites   []string         `json:"ownSites,omitempty"`
	// FunctionLimits is nil when nobody has chosen them, see MayFunctions. Each function knows by itself whose it is.
	FunctionLimits *FunctionLimits `json:"functionLimits,omitempty"`
	// Temporary is when the password that the owner passed on ends. It is zero once the person has chosen their own.
	Temporary time.Time `json:"temporary,omitzero"`
	CreatedAt time.Time `json:"createdAt,omitzero"`
	// Epoch grows whenever all sessions of the person have to end. Sessions do not outlive the program, so it is not kept.
	Epoch int `json:"-"`
}

func (p Person) IsOwner() bool { return p.ID == Owner }

// MustChoosePassword is true until a new member has a password that only they know. Until then they can do nothing else.
func (p Person) MustChoosePassword() bool { return !p.Temporary.IsZero() }

func (p Person) May(right Right, project string) bool { return p.may(right, p.Rights[project]) }

func (p Person) may(right, given Right) bool {
	switch {
	case p.IsOwner():
		return true
	case p.ID == "" || p.Disabled || p.MustChoosePassword():
		return false
	}
	return given == Manage && (right == View || right == Manage) || given == View && right == View
}

var (
	ErrNoPerson      = errors.New("This person does not exist")
	ErrNameTaken     = errors.New("There is already a person with this name")
	ErrBadName       = errors.New("A name can only have lowercase letters a to z, numbers and hyphens. It starts with a letter or number and has at most 31 characters")
	ErrBadRight      = errors.New("This permission is not valid")
	ErrBadPassword   = fmt.Errorf("The password must have %d to %d characters", config.MinPasswordLength, config.MaxPasswordLength)
	ErrSamePassword  = errors.New("Choose a password that is different from the current one")
	ErrTooMany       = fmt.Errorf("There can be at most %d people", maxMembers)
	ErrWrongPassword = errors.New("Wrong password")
	ErrExpired       = errors.New("This temporary password is too old. Ask the owner for a new one")
)

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

type Store interface {
	People(value any) error
	SetPeople(value any) error
}

// account is never given out, because of the hash. Only the owner's goes to one place, see OwnerHash.
type account struct {
	Person
	PasswordHash string `json:"passwordHash"`
}

type Manager struct {
	store     Store
	saveOwner func(hash string) error

	// One at a time: argon2 is made to be expensive. It is never held together with mu.
	hashing sync.Mutex

	mu      sync.Mutex
	owner   account
	members []account
}

// New takes the owner's password from the configuration file, where "vps-control setup" can replace it.
func New(store Store, ownerHash string, saveOwner func(hash string) error) (*Manager, error) {
	m := &Manager{store: store, saveOwner: saveOwner, owner: account{Person{ID: Owner, Name: Owner}, ownerHash}}
	return m, store.People(&m.members)
}

func (m *Manager) find(id string) (account, bool) {
	if id == Owner {
		return m.owner, true
	}
	if i := m.index(id); i >= 0 {
		return m.members[i], true
	}
	return account{}, false
}

func (m *Manager) index(id string) int {
	return slices.IndexFunc(m.members, func(a account) bool { return a.ID == id })
}

func (m *Manager) Find(id string) (Person, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.find(id)
	return a.Person, ok
}

// People starts with the owner.
func (m *Manager) People() []Person {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []Person{m.owner.Person}
	for _, a := range m.members {
		list = append(list, a.Person)
	}
	slices.SortFunc(list[1:], func(a, b Person) int { return cmp.Compare(a.Name, b.Name) })
	return list
}

func (m *Manager) verify(password, hash string) bool {
	m.hashing.Lock()
	defer m.hashing.Unlock()
	return config.VerifyPassword(password, hash)
}

func (m *Manager) hash(password string) string {
	m.hashing.Lock()
	defer m.hashing.Unlock()
	return config.HashPassword(password)
}

// Verify checks the name and the password of one person. A wrong name takes as long as a wrong password and gets the
// same answer. The person comes from before the check, so that a change of password in between makes it outdated.
func (m *Manager) Verify(id, name, password string) (Person, error) {
	m.mu.Lock()
	a, ok := m.find(id)
	m.mu.Unlock()
	isName := subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(name))), []byte(a.Name)) == 1
	isPassword := m.verify(password, a.PasswordHash)
	switch {
	case !ok || a.Disabled || !isName || !isPassword:
		return Person{}, ErrWrongPassword
	case a.MustChoosePassword() && time.Now().After(a.Temporary):
		return Person{}, ErrExpired
	}
	return a.Person, nil
}

// change saves a copy first, so that what is in memory is always what is on disk.
func (m *Manager) change(id string, edit func(*account)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return ErrNoPerson
	}
	next := slices.Clone(m.members)
	edit(&next[i])
	return m.save(next)
}

func (m *Manager) save(next []account) error {
	if err := m.store.SetPeople(next); err != nil {
		return err
	}
	m.members = next
	return nil
}

// Add makes a member with these limits and no rights. functions can be nil, see MayFunctions. The temporary password that
// it returns is not kept.
func (m *Manager) Add(name string, limits Limits, functions *FunctionLimits) (p Person, password string, err error) {
	switch {
	case !validName.MatchString(name):
		return p, "", ErrBadName
	case !limits.isValid() || functions != nil && !functions.isValid():
		return p, "", ErrBadLimits
	}
	password = rand.Text()
	hash := m.hash(password)
	m.mu.Lock()
	defer m.mu.Unlock()
	if name == Owner || slices.ContainsFunc(m.members, func(a account) bool { return a.Name == name }) {
		return p, "", ErrNameTaken
	}
	if len(m.members) >= maxMembers {
		return p, "", ErrTooMany
	}
	now := time.Now()
	// The ID is new each time: somebody who gets the name of a former member gets nothing else of theirs.
	p = Person{ID: "m-" + strings.ToLower(rand.Text()), Name: name, Limits: limits, FunctionLimits: functions, Temporary: now.Add(temporaryLife), CreatedAt: now}
	if err := m.save(append(slices.Clone(m.members), account{p, hash})); err != nil {
		return Person{}, "", err
	}
	return p, password, nil
}

// Restore adds the members from a backup who are not here. Those who are here stay as they are, because what the
// owner has decided since then counts. Nobody gets a device with it, so the owner still has to let each of them in.
func (m *Manager) Restore(backup Store) error {
	var old []account
	if err := backup.People(&old); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := slices.Clone(m.members)
	for _, a := range old {
		isTaken := a.Name == Owner || slices.ContainsFunc(next, func(b account) bool { return a.ID == b.ID || a.Name == b.Name })
		if !isTaken && strings.HasPrefix(a.ID, "m-") && validName.MatchString(a.Name) && len(next) < maxMembers {
			a.Own = slices.DeleteFunc(a.Own, func(project string) bool { // one project never has two owners
				return slices.ContainsFunc(next, func(b account) bool { return slices.Contains(b.Own, project) })
			})
			a.OwnSites = slices.DeleteFunc(a.OwnSites, func(site string) bool {
				return slices.ContainsFunc(next, func(b account) bool { return slices.Contains(b.OwnSites, site) })
			})
			// Those who are here already may have made something new with the name of what this person had, or saw.
			for _, b := range m.members {
				a.Rights, a.SiteRights = leaveOut(a.Rights, b.Own), leaveOut(a.SiteRights, b.OwnSites)
			}
			next = append(next, a)
		}
	}
	return m.save(next)
}

func leaveOut(rights map[string]Right, names []string) map[string]Right {
	rights = maps.Clone(rights)
	maps.DeleteFunc(rights, func(name string, _ Right) bool { return slices.Contains(names, name) })
	return rights
}

func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.index(id) < 0 {
		return ErrNoPerson
	}
	return m.save(slices.DeleteFunc(slices.Clone(m.members), func(a account) bool { return a.ID == id }))
}

func (m *Manager) SetRights(id string, rights map[string]Right) error {
	p, _ := m.Find(id)
	if err := checkRights(rights, p.Own, ErrOwnProject); err != nil {
		return err
	}
	return m.change(id, func(a *account) {
		a.Rights = maps.Clone(rights)
		for _, project := range a.Own { // also one that was made while the owner had the page open
			a.Rights = with(a.Rights, project)
		}
	})
}

func checkRights(rights map[string]Right, own []string, ownError error) error {
	for name, right := range rights {
		if name == "" || (right != View && right != Manage) {
			return ErrBadRight
		}
		if right != Manage && slices.Contains(own, name) {
			return ownError
		}
	}
	return nil
}

// ForgetProject takes the rights on a project from everyone, so that a later one with the same name starts without them.
func (m *Manager) ForgetProject(project string) error {
	return m.forget(func(a *account) bool {
		if _, ok := a.Rights[project]; !ok {
			return false
		}
		a.Rights = maps.Clone(a.Rights)
		delete(a.Rights, project)
		a.Own = without(a.Own, project)
		return true
	})
}

// forget saves what edit did to the members, if it did anything.
func (m *Manager) forget(edit func(*account) (changed bool)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := slices.Clone(m.members)
	changed := false
	for i := range next {
		changed = edit(&next[i]) || changed
	}
	if !changed {
		return nil
	}
	return m.save(next)
}

func (m *Manager) SetDisabled(id string, disabled bool) error {
	return m.change(id, func(a *account) { a.Disabled = disabled; a.Epoch++ })
}

// ResetPassword returns a new temporary password for a member.
func (m *Manager) ResetPassword(id string) (password string, err error) {
	if _, ok := m.Find(id); !ok || id == Owner { // the owner has "vps-control setup"
		return "", ErrNoPerson
	}
	password = rand.Text()
	hash := m.hash(password)
	err = m.change(id, func(a *account) { a.PasswordHash = hash; a.Temporary = time.Now().Add(temporaryLife); a.Epoch++ })
	if err != nil {
		return "", err
	}
	return password, nil
}

// SetPassword is for the person's own choice. It returns the person as they are from now on.
func (m *Manager) SetPassword(p Person, password string) (Person, error) {
	if n := utf8.RuneCountInString(password); n < config.MinPasswordLength || n > config.MaxPasswordLength {
		return Person{}, ErrBadPassword
	}
	return m.setHash(p, m.hash(password))
}

// SetOwnerHash is for a new password that the computer that runs the VPS sends as a hash, see internal/host.
func (m *Manager) SetOwnerHash(hash string) error {
	if !config.IsHash(hash) {
		return ErrBadPassword
	}
	p, _ := m.Find(Owner)
	_, err := m.setHash(p, hash)
	return err
}

// OwnerHash is for that same computer, which checks the password while the VPS is off. It must not go anywhere else.
func (m *Manager) OwnerHash() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.owner.PasswordHash
}

func (m *Manager) setHash(p Person, hash string) (Person, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now, ok := m.find(p.ID); !ok || now.Disabled || now.Epoch != p.Epoch {
		return Person{}, ErrWrongPassword // changed or taken away since the current password was checked
	}
	if p.ID == Owner {
		if err := m.saveOwner(hash); err != nil {
			return Person{}, err
		}
		m.owner.PasswordHash = hash
		m.owner.Epoch++
		return m.owner.Person, nil
	}
	next := slices.Clone(m.members)
	a := &next[m.index(p.ID)]
	a.PasswordHash, a.Temporary = hash, time.Time{}
	a.Epoch++
	return a.Person, m.save(next)
}

// SignOut makes all sessions of a person outdated.
func (m *Manager) SignOut(id string) error {
	if id == Owner {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.owner.Epoch++
		return nil
	}
	return m.change(id, func(a *account) { a.Epoch++ })
}
