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
	p, password, err := m.Add(name)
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
		{"other project", member, View, "bank", false},
		{"no project", member, View, "", false},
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
	if _, _, err := m.Add(Owner); !errors.Is(err, ErrNameTaken) {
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
		if _, _, err := m.Add(name); !errors.Is(err, ErrBadName) {
			t.Errorf("Add(%q) = %v", name, err)
		}
	}
	lan, _ := add(t, m, "lan")
	if _, _, err := m.Add("lan"); !errors.Is(err, ErrNameTaken) {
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
