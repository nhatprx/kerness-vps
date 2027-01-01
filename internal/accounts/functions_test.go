package accounts

import (
	"errors"
	"testing"
	"time"
)

func TestFunctionLimits(t *testing.T) {
	m, store, _ := newManager(t)
	lan, _ := add(t, m, "lan")
	minh, _ := add(t, m, "minh")
	find := func(id string) Person { p, _ := m.Find(id); return p }
	// Somebody from before there were functions: as a developer with the usual limits, and otherwise without any.
	if err := errors.Join(m.change(lan.ID, func(a *account) { a.Limits, a.Temporary = Usual, time.Time{} }), m.change(minh.ID, func(a *account) { a.Temporary = time.Time{} })); err != nil {
		t.Fatal(err)
	}
	if p := find(lan.ID); p.MayFunctions() != UsualFunctions || !p.IsMaker() {
		t.Errorf("a developer: %+v", p.MayFunctions())
	}
	if p := find(minh.ID); p.MayFunctions() != (FunctionLimits{}) || p.IsMaker() {
		t.Errorf("a member: %+v", p.MayFunctions())
	}
	// Becoming a developer does not bring functions that the owner did not see in the form.
	if err := m.SetLimits(minh.ID, Usual); err != nil || find(minh.ID).IsMaker() {
		t.Errorf("functions by surprise: %v", err)
	}
	if err := m.SetLimits(lan.ID, Limits{}); err != nil || !find(lan.ID).IsMaker() {
		t.Errorf("the functions went with the projects: %v", err)
	}
	for _, bad := range []FunctionLimits{{Count: -1}, {Count: 1}, {1, 0, 1, 5}, {1, 1, 0, 5}, {1, 1, 1, 4}, {1, 1, 1, 2_000_000}, {2_000_000, 1, 1, 5}, {0, -1, 0, 0}} {
		if err := m.SetFunctionLimits(lan.ID, bad); !errors.Is(err, ErrBadLimits) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if err := m.SetFunctionLimits(lan.ID, FunctionLimits{3, 2, 2, 9}); err != nil || find(lan.ID).MayFunctions().Count != 3 {
		t.Error(err)
	}
	if err := m.SetFunctionLimits(Owner, UsualFunctions); !errors.Is(err, ErrNoPerson) {
		t.Errorf("limits for the owner: %v", err)
	}
	again, err := New(store, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := again.Find(lan.ID); p.MayFunctions() != (FunctionLimits{3, 2, 2, 9}) {
		t.Errorf("after a restart: %+v", p.MayFunctions())
	}
}

func TestWhoseFunctionItIs(t *testing.T) {
	m, _, _ := newManager(t)
	lan, _ := add(t, m, "lan")
	find := func(id string) Person { p, _ := m.Find(id); return p }
	if find(lan.ID).OwnsFunction(lan.ID) {
		t.Error("before they have a password of their own")
	}
	if err := m.change(lan.ID, func(a *account) { a.Temporary = time.Time{} }); err != nil {
		t.Fatal(err)
	}
	switch p := find(lan.ID); {
	case !p.OwnsFunction(lan.ID), p.OwnsFunction(Owner), p.OwnsFunction("m-gone"), p.OwnsFunction(""), !find(Owner).OwnsFunction(lan.ID), (Person{}).OwnsFunction(""):
		t.Error("a function of the wrong person")
	}
	if m.FunctionOwner(lan.ID).Name != "lan" || m.FunctionOwner("m-gone").ID != Owner || m.FunctionOwner("").ID != Owner {
		t.Error("the owner of a function")
	}
	if err := m.SetDisabled(lan.ID, true); err != nil || find(lan.ID).OwnsFunction(lan.ID) || find(lan.ID).IsMaker() {
		t.Errorf("a disabled person: %v", err)
	}
}
