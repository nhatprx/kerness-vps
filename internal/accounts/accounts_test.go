package accounts

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"vps-control/internal/config"
)

const ownerPassword = "a long test password"

var ownerHash = sync.OnceValue(func() string { return config.HashPassword(ownerPassword) })

// memory keeps JSON, as the real store does.
type memory struct {
	raw    []byte
	broken error
}

func (m *memory) People(value any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, value)
}
func (m *memory) SetPeople(value any) (err error) {
	if m.broken != nil {
		return m.broken
	}
	m.raw, err = json.Marshal(value)
	return err
}

func newManager(t *testing.T) (*Manager, *memory, *string) {
	t.Helper()
	store, saved := &memory{}, new(string)
	m, err := New(store, ownerHash(), func(hash string) error { *saved = hash; return nil })
	if err != nil {
		t.Fatal(err)
	}
	return m, store, saved
}

func add(t *testing.T, m *Manager, name string) (Person, string) {
	t.Helper()
	p, password, err := m.Add(name, Limits{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p, password
}

func TestMay(t *testing.T) {
	rights := map[string]Right{"shop": Manage, "blog": View, "odd": "admin"}
	member := Person{ID: "m-1", Rights: rights}
	for _, tc := range []struct {
		name    string
		who     Person
		right   Right
		project string
		want    bool
	}{
		{"owner", Person{ID: Owner}, Manage, "anything", true},
		{"nobody", Person{Rights: rights}, View, "shop", false},
		{"manage", member, Manage, "shop", true},
		{"manage includes view", member, View, "shop", true},
		{"view", member, View, "blog", true},
		{"view is not manage", member, Manage, "blog", false},
		{"other instance", member, View, "bank", false},
		{"no instance", member, View, "", false},
		{"unknown right given", member, View, "odd", false},
		{"unknown right asked", member, "admin", "shop", false},
		{"empty right asked", member, "", "bank", false},
		{"disabled", Person{ID: "m-1", Rights: rights, Disabled: true}, View, "shop", false},
		{"temporary password", Person{ID: "m-1", Rights: rights, Temporary: time.Now()}, View, "shop", false},
	} {
		if got := tc.who.May(tc.right, tc.project); got != tc.want {
			t.Errorf("%s: May = %v", tc.name, got)
		}
	}
}

func TestFirstSignIn(t *testing.T) {
	ownerHash()
	synctest.Test(t, func(t *testing.T) {
		m, store, _ := newManager(t)
		lan, temporary := add(t, m, "lan")
		if strings.Contains(string(store.raw), temporary) {
			t.Error("the password was stored")
		}
		for _, tc := range []struct{ id, name, password string }{
			{lan.ID, "lan", "wrong"}, {lan.ID, "minh", temporary}, {lan.ID, "", temporary}, {"m-none", "lan", temporary}, {"", "", ""},
			{Owner, "lan", temporary}, {lan.ID, Owner, ownerPassword}, {lan.ID, "lan", ownerPassword},
		} {
			if _, err := m.Verify(tc.id, tc.name, tc.password); !errors.Is(err, ErrWrongPassword) {
				t.Errorf("Verify(%q, %q) = %v, want a wrong password", tc.id, tc.name, err)
			}
		}
		p, err := m.Verify(lan.ID, " Lan ", temporary)
		if err != nil || !p.MustChoosePassword() {
			t.Fatalf("the temporary password: %+v, %v", p, err)
		}
		time.Sleep(temporaryLife + time.Second)
		if _, err := m.Verify(lan.ID, "lan", temporary); !errors.Is(err, ErrExpired) {
			t.Errorf("an old temporary password: %v", err)
		}
		if _, err := m.Verify(lan.ID, "lan", "wrong"); !errors.Is(err, ErrWrongPassword) {
			t.Errorf("a wrong password learns that the account is new: %v", err)
		}

		if temporary, err = m.ResetPassword(lan.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := m.SetPassword(p, "a password of lan"); err == nil {
			t.Error("somebody who signed in before the reset could still choose the password")
		}
		p, err = m.Verify(lan.ID, "lan", temporary)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.SetPassword(p, "short"); !errors.Is(err, ErrBadPassword) {
			t.Errorf("a short password: %v", err)
		}
		after, err := m.SetPassword(p, "a password of lan")
		if err != nil || after.MustChoosePassword() || after.Epoch == p.Epoch {
			t.Errorf("after choosing a password: %+v, %v", after, err)
		}
		if _, err := m.Verify(lan.ID, "lan", temporary); err == nil {
			t.Error("the temporary password still works")
		}
	})
}

func TestOwner(t *testing.T) {
	m, _, saved := newManager(t)
	owner, err := m.Verify(Owner, Owner, ownerPassword)
	if err != nil || !owner.IsOwner() {
		t.Fatalf("owner: %+v, %v", owner, err)
	}
	_, reset := m.ResetPassword(Owner)
	for what, err := range map[string]error{
		"disable": m.SetDisabled(Owner, true), "remove": m.Remove(Owner), "rights": m.SetRights(Owner, nil), "reset": reset,
	} {
		if !errors.Is(err, ErrNoPerson) {
			t.Errorf("%s the owner: %v", what, err)
		}
	}
	if _, _, err := m.Add(Owner, Limits{}, nil); !errors.Is(err, ErrNameTaken) {
		t.Errorf("a member took the owner's name: %v", err)
	}
	if _, err := m.SetPassword(owner, "another long password"); err != nil {
		t.Fatal(err)
	}
	if !config.VerifyPassword("another long password", *saved) {
		t.Error("the owner's new password was not saved in the configuration")
	}
	if _, err := m.Verify(Owner, Owner, ownerPassword); err == nil {
		t.Error("the owner's old password still works")
	}
}

func TestMembers(t *testing.T) {
	m, store, _ := newManager(t)
	for _, name := range []string{"", "Lan", "a b", "-a", "a/b", "a\n", strings.Repeat("a", 32)} {
		if _, _, err := m.Add(name, Limits{}, nil); !errors.Is(err, ErrBadName) {
			t.Errorf("Add(%q) = %v", name, err)
		}
	}
	lan, _ := add(t, m, "lan")
	if _, _, err := m.Add("lan", Limits{}, nil); !errors.Is(err, ErrNameTaken) {
		t.Errorf("the same name twice: %v", err)
	}
	for _, rights := range []map[string]Right{{"shop": "root"}, {"shop": ""}, {"": View}} {
		if err := m.SetRights(lan.ID, rights); !errors.Is(err, ErrBadRight) {
			t.Errorf("SetRights(%v) = %v", rights, err)
		}
	}
	if err := errors.Join(m.SetRights(lan.ID, map[string]Right{"shop": Manage, "blog": View}), m.ForgetProject("shop"), m.SetDisabled(lan.ID, true)); err != nil {
		t.Fatal(err)
	}
	again, err := New(store, ownerHash(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := again.Find(lan.ID); !ok || !p.Disabled || len(p.Rights) != 1 || p.Rights["blog"] != View {
		t.Errorf("after a restart: %+v", p)
	}
	store.broken = errors.New("disk full")
	if err := m.SetDisabled(lan.ID, false); err == nil {
		t.Error("a change that was not saved counts")
	}
	if p, _ := m.Find(lan.ID); !p.Disabled {
		t.Error("memory and disk differ")
	}
	store.broken = nil
	if err := m.Remove(lan.ID); err != nil {
		t.Fatal(err)
	}
	if next, _ := add(t, m, "lan"); next.ID == lan.ID || len(next.Rights) > 0 {
		t.Errorf("a new person inherits from a former one: %+v", next)
	}
}

func TestRestoreAddsTheMissingAndKeepsTheRest(t *testing.T) {
	old, backup, _ := newManager(t)
	anna, _ := add(t, old, "anna")
	ben, password := add(t, old, "ben")
	if err := errors.Join(old.SetRights(anna.ID, map[string]Right{"shop": Manage}), old.SetRights(ben.ID, map[string]Right{"shop": View})); err != nil {
		t.Fatal(err)
	}
	m, _, _ := newManager(t)
	here, _ := add(t, m, "anna") // was added again, with less
	if err := m.Restore(backup); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.Find(here.ID); !ok || len(got.Rights) != 0 {
		t.Errorf("anna became %+v", got)
	}
	if _, ok := m.Find(anna.ID); ok {
		t.Error("the old anna came back next to the new one")
	}
	if got, ok := m.Find(ben.ID); !ok || got.Rights["shop"] != View || password == "" {
		t.Errorf("ben is %+v", got)
	}
	evil := &memory{raw: []byte(`[{"id":"owner","name":"eve"},{"id":"m-9","name":"owner"}]`)}
	if err := m.Restore(evil); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.Find("m-9"); ok {
		t.Errorf("a second owner: %+v", got)
	}
}

func TestOwnProjects(t *testing.T) {
	m, store, _ := newManager(t)
	lan, _ := add(t, m, "lan")
	minh, _ := add(t, m, "minh")
	for id, project := range map[string]string{lan.ID: "app", minh.ID: "web"} {
		if err := errors.Join(m.SetLimits(id, Limits{1, 2, 3, 4}), m.Give(id, project), m.change(id, func(a *account) { a.Temporary = time.Time{} })); err != nil {
			t.Fatal(err)
		}
	}
	find := func(m *Manager, id string) Person { p, _ := m.Find(id); return p }
	if p := find(m, lan.ID); !p.Owns("app") || p.Owns("web") || !p.IsDeveloper() || !p.May(Manage, "app") {
		t.Errorf("%+v", p)
	}
	if err := m.SetLimits(lan.ID, Limits{DiskGB: -1}); !errors.Is(err, ErrBadLimits) {
		t.Errorf("negative limits: %v", err)
	}
	if err := errors.Join(m.SetDisabled(lan.ID, true)); err != nil || find(m, lan.ID).Owns("app") || find(m, lan.ID).IsDeveloper() {
		t.Errorf("a disabled person still has something: %v", err)
	}

	// A backup does not make a project belong to two people.
	fresh, _, _ := newManager(t)
	now, _ := add(t, fresh, "now")
	if err := errors.Join(fresh.Give(now.ID, "app"), fresh.Restore(store)); err != nil {
		t.Fatal(err)
	}
	if got := find(fresh, lan.ID).Own; len(got) != 0 {
		t.Errorf("lan came back with %v", got)
	}
	if got := find(fresh, minh.ID); !got.Owns("web") || got.Limits != (Limits{1, 2, 3, 4}) {
		t.Errorf("minh came back as %+v", got)
	}

	// Version 1.0 knows neither limits nor own projects. What it writes takes them away, and never gives anything.
	var old []struct {
		ID, Name, PasswordHash string
		Rights                 map[string]Right
	}
	if err := store.People(&old); err != nil || old[0].Rights["app"] != Manage {
		t.Fatalf("read by the old version: %+v, %v", old, err)
	}
	if err := m.ForgetProject("app"); err != nil || len(find(m, lan.ID).Own)+len(find(m, lan.ID).Rights) != 0 {
		t.Errorf("a deleted project is still there: %+v, %v", find(m, lan.ID), err)
	}
}

func TestOwnSites(t *testing.T) {
	m, store, _ := newManager(t)
	lan, _ := add(t, m, "lan")
	minh, _ := add(t, m, "minh")
	ready := func(a *account) { a.Temporary = time.Time{} }
	if err := errors.Join(m.change(lan.ID, ready), m.change(minh.ID, ready), m.GiveSite(lan.ID, "docs"), m.SetSiteRights(minh.ID, map[string]Right{"docs": View}), m.Give(minh.ID, "docs")); err != nil {
		t.Fatal(err)
	}
	find := func(m *Manager, id string) Person { p, _ := m.Find(id); return p }
	// A project of the same name is something else.
	if p := find(m, lan.ID); !p.OwnsSite("docs") || p.Owns("docs") || p.May(View, "docs") || m.SiteOwner("docs").ID != lan.ID || m.SiteOwner("other").ID != Owner {
		t.Errorf("lan: %+v", p)
	}
	if p := find(m, minh.ID); p.OwnsSite("docs") || p.MaySite(Manage, "docs") || !p.MaySite(View, "docs") || !p.Owns("docs") {
		t.Errorf("minh: %+v", p)
	}
	if err := m.SetSiteRights(lan.ID, map[string]Right{"docs": View}); !errors.Is(err, ErrOwnSite) {
		t.Errorf("less right on an own site: %v", err)
	}
	if err := m.SetSiteRights(lan.ID, map[string]Right{"docs": "root"}); !errors.Is(err, ErrBadRight) {
		t.Errorf("a right that does not exist: %v", err)
	}
	if err := m.SetSiteRights(lan.ID, nil); err != nil || !find(m, lan.ID).OwnsSite("docs") {
		t.Errorf("an own site was taken away: %v", err)
	}

	// A backup does not make a site belong to two people.
	fresh, _, _ := newManager(t)
	now, _ := add(t, fresh, "now")
	if err := errors.Join(fresh.GiveSite(now.ID, "docs"), fresh.Restore(store)); err != nil {
		t.Fatal(err)
	}
	if got := find(fresh, lan.ID); len(got.OwnSites) != 0 || fresh.SiteOwner("docs").ID != now.ID {
		t.Errorf("lan came back with %v", got.OwnSites)
	}

	if err := m.ForgetSite("docs"); err != nil || len(find(m, lan.ID).OwnSites)+len(find(m, lan.ID).SiteRights)+len(find(m, minh.ID).SiteRights) != 0 || !find(m, minh.ID).Owns("docs") {
		t.Errorf("after the site is gone: %+v, %+v, %v", find(m, lan.ID), find(m, minh.ID), err)
	}
	if err := errors.Join(m.GiveSite(lan.ID, "docs"), m.Remove(lan.ID)); err != nil || m.SiteOwner("docs").ID != Owner {
		t.Errorf("a site of somebody who is gone: %v", err)
	}
}

func TestLimitsFromTheStart(t *testing.T) {
	m, _, _ := newManager(t)
	if p, _, err := m.Add("lan", Usual, nil); err != nil || p.Limits != Usual || p.IsDeveloper() { // only with a password of their own
		t.Errorf("%+v, %v", p, err)
	}
	if _, _, err := m.Add("minh", Limits{Projects: -1}, nil); !errors.Is(err, ErrBadLimits) {
		t.Errorf("negative limits: %v", err)
	}
}

// A project or site of somebody who is here now can have the name of one that the person from the backup had.
func TestRestoreGivesNoRightsOnWhatOthersHave(t *testing.T) {
	old, backup, _ := newManager(t)
	lan, _ := add(t, old, "lan")
	if err := errors.Join(old.Give(lan.ID, "app"), old.Give(lan.ID, "mine"), old.GiveSite(lan.ID, "docs"), old.SetSiteRights(lan.ID, map[string]Right{"pages": View, "open": View})); err != nil {
		t.Fatal(err)
	}
	m, _, _ := newManager(t)
	minh, _ := add(t, m, "minh")
	if err := errors.Join(m.Give(minh.ID, "app"), m.GiveSite(minh.ID, "docs"), m.GiveSite(minh.ID, "pages"), m.Restore(backup)); err != nil {
		t.Fatal(err)
	}
	got, _ := m.Find(lan.ID)
	if len(got.Rights) != 1 || got.Rights["mine"] != Manage || len(got.SiteRights) != 1 || got.SiteRights["open"] != View || len(got.Own) != 1 || len(got.OwnSites) != 0 {
		t.Errorf("lan came back with %+v", got)
	}
}
