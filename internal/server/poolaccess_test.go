package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"vps-control/internal/accounts"
	"vps-control/internal/pool"
	"vps-control/internal/store"
)

const (
	on  = `{"on":true}`
	off = `{"on":false}`
)

// liveKeys are the projects whose keys work.
func (f *fixture) liveKeys() []string {
	f.machine.mu.Lock()
	defer f.machine.mu.Unlock()
	list := []string{}
	for name := range f.machine.poolKeys {
		list = append(list, strings.TrimPrefix(name, projectKeys))
	}
	slices.Sort(list)
	return list
}

func (f *fixture) isLive(names ...string) {
	f.t.Helper()
	if got := f.liveKeys(); !slices.Equal(got, slices.Sorted(slices.Values(names))) {
		f.t.Errorf("the keys of %q work, want %q", got, names)
	}
}

func (f *fixture) refuses(why, method, path, body string) {
	f.t.Helper()
	if got := f.expect(409, method, path, body); !strings.Contains(got, why) {
		f.t.Errorf("%s %s %s: %s, want %q", method, path, body, got, why)
	}
}

func (f *fixture) saysOnce(text string) {
	f.t.Helper()
	if got := f.expect(200, "GET", "/api/events", ""); strings.Count(got, text) != 1 {
		f.t.Errorf("%q is not there once: %s", text, got)
	}
}

func newPoolServer(t *testing.T) *fixture {
	t.Helper()
	f := newLoggedInServer(t)
	f.machine.isPoolOn = true
	return f
}

func TestAProjectUsesThePool(t *testing.T) {
	f := newPoolServer(t)
	f.expect(400, "PUT", "/api/projects/shop/pool", "{}")
	f.expect(400, "PUT", "/api/projects/none/pool", on)
	if got := f.expect(200, "PUT", "/api/projects/shop/pool", on); got != "{\"key\":\"key 1 of project shop\"}\n" {
		t.Errorf("got %s", got)
	}
	f.isLive("shop")
	if got := f.expect(200, "GET", "/api/projects", ""); !strings.Contains(got, `"name":"shop"`) || strings.Count(got, `"pool":true`) != 1 || strings.Count(got, `"pool":false`) != 2 {
		t.Errorf("the list: %s", got)
	}
	if got := f.expect(200, "PUT", "/api/projects/shop/pool", on); !strings.Contains(got, "key 2 of") { // a new one in the place of the old one
		t.Errorf("got %s", got)
	}
	if got := f.expect(200, "PUT", "/api/projects/shop/pool", off); got != "{\"ok\":true}\n" || f.machine.usesPool["shop"] {
		t.Errorf("got %s", got)
	}
	f.isLive()

	f.expect(200, "PUT", "/api/projects/shop/pool", on)
	f.expect(200, "DELETE", "/api/projects/shop", `{"confirm":"shop"}`)
	f.isLive()
	if got := f.expect(200, "GET", "/api/events", ""); !strings.Contains(got, "Turn on Agent Pool in instance shop") || strings.Contains(got, " of project shop") {
		t.Errorf("events: %s", got)
	}
}

// Whoever can open a project can read the key in it, and Agent Pool is for the owner alone.
func TestNoMembersWhereThePoolIsUsed(t *testing.T) {
	f := newPoolServer(t)
	_, id := f.newMember("lan", `{"blog":"view"}`)
	rights := "/api/people/" + id + "/rights"
	f.refuses("from lan", "PUT", "/api/projects/blog/pool", on)
	f.expect(200, "PUT", "/api/people/"+id+"/state", `{"disabled":true}`) // may come back
	f.refuses("from lan", "PUT", "/api/projects/blog/pool", on)
	f.isLive()

	f.expect(200, "PUT", "/api/projects/shop/pool", on)
	f.refuses("shop uses Agent Pool", "PUT", rights, `{"blog":"view","shop":"view"}`)
	if p, _ := f.server.Accounts.Find(id); !maps.Equal(p.Rights, map[string]accounts.Right{"blog": accounts.View}) {
		t.Errorf("rights %v", p.Rights)
	}
	f.expect(200, "PUT", rights, `{"blog":"manage"}`)
	f.machine.incusFails = errors.New("Incus is away")
	f.expect(502, "PUT", rights, `{"shop":"view"}`)
	f.expect(200, "PUT", rights, `{}`) // taking away always works
	f.machine.incusFails = nil
	f.expect(200, "PUT", "/api/projects/blog/pool", on)
	f.expect(200, "PUT", "/api/projects/shop/pool", off)
	f.expect(200, "PUT", rights, `{"shop":"manage"}`)
	f.refuses("from lan", "PUT", "/api/projects/shop/pool", on)
	f.isLive("blog")
}

func TestFailuresOfTheKeyOfAProject(t *testing.T) {
	f := newPoolServer(t)
	_, id := f.newMember("lan", `{}`)
	rights := "/api/people/" + id + "/rights"

	f.machine.isPoolOn = false
	f.refuses("Turn it on first", "PUT", "/api/projects/shop/pool", on)
	f.machine.isPoolOn = true
	f.machine.incusFails = errors.New("Incus is away")
	f.expect(502, "PUT", "/api/projects/shop/pool", on)
	f.machine.incusFails, f.machine.keyFails = nil, errors.New("Agent Pool did not answer")
	f.expect(502, "PUT", "/api/projects/shop/pool", on)
	f.machine.keyFails = nil
	f.isLive()
	if f.machine.usesPool["shop"] || f.access.keys.mayWork("shop") {
		t.Errorf("half on: %+v", f.access.keys)
	}

	// The switch is off, but the key goes on working for whoever has copied it.
	f.expect(200, "PUT", "/api/projects/shop/pool", on)
	f.machine.keyFails = errors.New("Agent Pool did not answer")
	if got := f.expect(502, "PUT", "/api/projects/shop/pool", off); !strings.Contains(got, "goes on trying") || f.machine.usesPool["shop"] {
		t.Errorf("got %s", got)
	}
	f.refuses("still works", "PUT", rights, `{"shop":"view"}`)
	f.access.Check(t.Context())
	f.access.Check(t.Context())
	f.saysOnce("may still work. The VPS goes on trying: Agent Pool did not answer")
	f.machine.keyFails = nil
	f.access.Check(t.Context())
	f.isLive()
	f.expect(200, "PUT", rights, `{"shop":"view"}`)

	// The same while Agent Pool is off, when a project is deleted.
	f.expect(200, "PUT", "/api/projects/blog/pool", on)
	f.machine.isPoolOn = false
	f.expect(200, "DELETE", "/api/projects/blog", `{"confirm":"blog"}`)
	f.saysOnce("The Agent Pool key of the instance blog ends as soon as Agent Pool runs again")
	f.refuses("Turn that on for a moment", "PUT", rights, `{"blog":"view"}`) // another project of that name
	f.expect(200, "POST", "/api/pool/erase", `{"confirm":"delete"}`)         // the other way out
	f.expect(200, "PUT", rights, `{"blog":"view"}`)
}

// Somebody who has taken over Agent Pool must not be able to fill the events, or to hide others among them.
func TestAFailureIsNotToldAllTheTime(t *testing.T) {
	passwordHash() // a sync.Once must not first run inside the bubble
	synctest.Test(t, func(t *testing.T) {
		f := newHandler(t)
		f.machine.isPoolOn = true
		f.access.keys.Of["shop"] = keyEnding
		tell := func(looks int) (told int) {
			t.Helper()
			for i := range looks {
				f.machine.keyFails = pool.RefusedError{Reason: fmt.Sprint("another text ", i)}
				if i%10 == 9 { // it is away for a moment
					f.machine.keyFails = pool.ErrOff
				}
				f.access.Check(t.Context())
				time.Sleep(endEvery)
			}
			events, err := f.store.Events()
			if err != nil {
				t.Fatal(err)
			}
			return len(events)
		}
		if told := tell(60); told != 1 {
			t.Errorf("told %d times in a minute", told)
		}
		if told := tell(2 * 60 * 60); told != 3 {
			t.Errorf("told %d times in two hours", told)
		}
	})
}

// The key of the first project is in the files of the new one. The first one has to go on working, so the new one stays
// without members for as long as that key works.
func TestACopyOfAProjectMayHaveItsKey(t *testing.T) {
	f := newPoolServer(t)
	_, id := f.newMember("lan", `{}`)
	rights := "/api/people/" + id + "/rights"
	copyOf := func(status int, name, as, from string) {
		t.Helper()
		f.expect(status, "POST", "/api/projects/"+name+"/restore", `{"`+from+`":"some","as":"`+as+`"}`)
	}
	copyOf(200, "shop", "early", "snapshot") // before there was a key
	f.expect(200, "PUT", "/api/projects/shop/pool", on)
	copyOf(200, "shop", "test", "snapshot")
	copyOf(200, "test", "again", "copy")
	copyOf(200, "blog", "other", "snapshot")
	f.machine.moreProjects = []string{"early", "test", "again", "other"}
	f.isLive("shop")
	for _, name := range []string{"test", "again"} {
		f.refuses("made from a copy of shop", "PUT", rights, `{"`+name+`":"view"}`)
	}
	f.expect(200, "PUT", rights, `{"early":"view","other":"view"}`)

	// Nothing is wrong with blog, which exists already.
	did := len(f.machine.recorded())
	copyOf(400, "shop", "blog", "snapshot")
	copyOf(400, "shop", "blog", "copy")
	if got := f.machine.recorded()[did:]; len(got) != 0 {
		t.Errorf("did %q", got)
	}
	f.expect(200, "PUT", rights, `{"blog":"view"}`)

	// A copy that failed leaves nothing behind, or sometimes a project with all files.
	f.machine.saveFails = errors.New("Incus is away")
	copyOf(502, "shop", "half", "snapshot")
	if len(f.access.keys.In["half"]) != 0 {
		t.Errorf("a project that is not there: %+v", f.access.keys)
	}
	f.machine.appears = "half"
	copyOf(502, "shop", "half", "snapshot")
	f.machine.saveFails = nil
	f.refuses("made from a copy of shop", "PUT", rights, `{"half":"view"}`)

	// The dashboard starts again.
	access, err := NewPoolAccess(f.access.parts)
	if err != nil {
		t.Fatal(err)
	}
	f.server.PoolAccess, f.access = access, access
	f.access.Check(t.Context())
	f.isLive("shop")
	f.refuses("made from a copy of shop", "PUT", rights, `{"test":"view"}`)

	f.expect(200, "PUT", "/api/projects/shop/pool", on) // a new key, which only shop has
	f.expect(200, "PUT", rights, `{"test":"view","again":"manage"}`)
	f.isLive("shop")
	copyOf(200, "shop", "last", "snapshot")
	f.machine.moreProjects = append(f.machine.moreProjects, "last")
	f.refuses("made from a copy of shop", "PUT", rights, `{"last":"view"}`)
	f.expect(200, "DELETE", "/api/projects/shop", `{"confirm":"shop"}`)
	f.expect(200, "PUT", rights, `{"last":"view"}`)
}

// Somebody used the command line of Incus, or a backup brought people back.
func TestCheckRepairsWhatOthersChanged(t *testing.T) {
	f := newPoolServer(t)
	_, id := f.newMember("lan", `{}`)
	use := func(names ...string) {
		t.Helper()
		for _, name := range names {
			f.expect(200, "PUT", "/api/projects/"+name+"/pool", on)
		}
	}
	give := func(project string) {
		t.Helper()
		if err := f.server.Accounts.SetRights(id, map[string]accounts.Right{project: accounts.View}); err != nil {
			t.Fatal(err)
		}
	}
	use("shop", "blog", "bank")
	f.access.Check(t.Context())
	f.isLive("shop", "blog", "bank")

	f.machine.gone = []string{"shop"}
	f.machine.usesPool["blog"] = false
	give("bank")
	f.access.Check(t.Context())
	f.isLive()
	if f.machine.usesPool["bank"] {
		t.Error("a member can open a project that uses Agent Pool")
	}
	f.saysOnce("Turned off Agent Pool in the instance bank, because lan can open the instance")

	f.machine.gone = nil
	use("shop")
	f.expect(200, "POST", "/api/projects/shop/restore", `{"snapshot":"some","as":"test"}`)
	f.machine.moreProjects = []string{"test"}
	give("test")
	f.access.Check(t.Context())
	f.isLive()
	if f.access.Check(t.Context()); f.machine.usesPool["shop"] {
		t.Error("the switch is on, without a key")
	}
	f.saysOnce("it may be in the files of test, which lan can open")
}

func TestDeleteEverythingEndsAllKeys(t *testing.T) {
	f := newPoolServer(t)
	f.expect(200, "PUT", "/api/projects/shop/pool", on)
	f.machine.isPoolOn = false
	f.expect(200, "POST", "/api/pool/erase", `{"confirm":"delete"}`)
	if f.machine.usesPool["shop"] || f.access.keys.mayWork("shop") {
		t.Errorf("shop still has a key: %+v", f.access.keys)
	}
}

// A backup of Agent Pool has keys that had ended since then, and the people who read them are still there.
func TestARestoredPoolBringsNoOldKeys(t *testing.T) {
	f := newPoolServer(t)
	f.expect(200, "PUT", "/api/projects/shop/pool", on)
	f.expect(200, "PUT", "/api/projects/blog/pool", on)
	f.expect(200, "PUT", "/api/projects/blog/pool", off)
	f.newMember("lan", `{"blog":"view"}`)

	refused := errors.New("Agent Pool has accounts")
	if err := f.access.Restore(t.Context(), func(func() func()) error { return refused }); err != refused {
		t.Error(err)
	}
	f.isLive("shop") // nothing has changed

	err := f.access.Restore(t.Context(), func(begins func() func()) error {
		f.machine.isPoolOn = false
		begins()
		f.access.Check(t.Context()) // the clock goes on
		f.machine.mu.Lock()
		f.machine.poolKeys = map[string]int{"project shop": 1, "project blog": 2, "project bank": 3, "project wiki": 4} // the last two are from another VPS
		f.machine.mu.Unlock()
		f.machine.isPoolOn = true
		f.access.Check(t.Context()) // it already runs again
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.isLive()
	f.access.Check(t.Context())
	if f.machine.usesPool["shop"] {
		t.Error("the switch of shop is on, without a key")
	}
	f.saysOnce("Turned off Agent Pool in the instance shop, because its key has ended")
}

// Agent Pool has accounts, so nothing was replaced and shop goes on. Only what was asked for in the meantime is done.
func TestARefusedRestoreChangesNothing(t *testing.T) {
	f := newPoolServer(t)
	_, id := f.newMember("lan", `{}`)
	rights := "/api/people/" + id + "/rights"
	f.expect(200, "PUT", "/api/projects/shop/pool", on)
	f.expect(200, "PUT", "/api/projects/bank/pool", on)
	f.machine.isPoolOn = false
	refused := errors.New("Agent Pool has accounts")
	err := f.access.Restore(t.Context(), func(begins func() func()) error {
		undo := begins()
		f.access.Check(t.Context()) // the clock goes on
		f.refuses("still works", "PUT", rights, `{"blog":"view"}`)
		f.expect(200, "PUT", "/api/projects/bank/pool", off)
		undo()
		return refused
	})
	if err != refused {
		t.Error(err)
	}
	f.expect(200, "PUT", rights, `{"blog":"view"}`)
	f.refuses("shop uses Agent Pool", "PUT", rights, `{"shop":"view"}`)
	f.refuses("still works", "PUT", rights, `{"bank":"view"}`)
	f.machine.isPoolOn = true
	f.access.Check(t.Context())
	f.isLive("shop")
	if !f.machine.usesPool["shop"] {
		t.Error("the switch of shop is off")
	}
}

// On the old VPS, wiki2 was made from wiki and has its key. The new one gets Agent Pool and wiki2, and never hears of wiki.
func TestKeysOfUnknownProjectsEndToo(t *testing.T) {
	f := newPoolServer(t)
	_, id := f.newMember("lan", `{}`)
	rights := "/api/people/" + id + "/rights"
	err := f.access.Restore(t.Context(), func(begins func() func()) error {
		begins()
		f.machine.poolKeys, f.machine.keyFails = map[string]int{"project wiki": 1}, errors.New("Agent Pool did not answer")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.expect(200, "POST", "/api/projects/wiki2/restore", `{"copy":"some","as":"wiki2"}`)
	f.expect(200, "POST", "/api/projects/wiki2/restore", `{"copy":"some","as":"wiki3"}`)
	f.machine.moreProjects = []string{"wiki2", "wiki3"}
	f.expect(502, "PUT", "/api/projects/shop/pool", on)
	for _, name := range f.machine.moreProjects {
		f.refuses("a key for Agent Pool in its files that still works", "PUT", rights, `{"`+name+`":"view"}`)
	}
	f.machine.keyFails = nil
	f.expect(200, "PUT", "/api/projects/shop/pool", on) // which has to end them first
	f.isLive("shop")
	f.expect(200, "PUT", rights, `{"wiki2":"view","wiki3":"view"}`)
	if f.access.Check(t.Context()); !f.machine.usesPool["shop"] {
		t.Error("the new key of shop has ended too")
	}
	f.isLive("shop")
}

// On a new VPS the owner turns Agent Pool on some day. The keys that came with it work until they are taken back.
func TestKeysEndWhenARestoredPoolStarts(t *testing.T) {
	old, err := store.Open(filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := old.SetPoolAccess(poolKeys{Of: map[string]keyState{"wiki": keyWorks}, In: map[string][]string{"shop": {"wiki"}}}); err != nil {
		t.Fatal(err)
	}
	passwordHash() // a sync.Once must not first run inside the bubble
	synctest.Test(t, func(t *testing.T) {
		f := newHandler(t)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); f.access.Run(ctx) }()
		defer func() { cancel(); <-done }()
		if err := errors.Join(f.access.Import(ctx, old), f.access.Restore(ctx, func(begins func() func()) error { begins(); return nil })); err != nil {
			t.Fatal(err)
		}
		f.machine.mu.Lock()
		f.machine.poolKeys = map[string]int{"project wiki": 1, "project shop": 2, "project unknown": 3}
		f.machine.mu.Unlock()
		give := func() error { return f.access.Share(ctx, []string{"shop"}, func() error { return nil }) }
		if time.Sleep(time.Hour); give() == nil {
			t.Error("shared while its key can work again")
		}
		f.machine.mu.Lock()
		f.machine.isPoolOn = true
		f.machine.mu.Unlock()
		time.Sleep(endEvery + time.Millisecond)
		f.isLive()
		if err := give(); err != nil {
			t.Errorf("not shared: %v", err)
		}
	})
}

// Where Agent Pool was never used, a backup must not keep the owner from sharing projects.
func TestAnUnusedPoolIsInNobodysWay(t *testing.T) {
	f := newLoggedInServer(t)
	f.machine.noPoolData = true
	_, id := f.newMember("lan", `{}`)
	old, err := store.Open(filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := errors.Join(old.SetPoolAccess(poolKeys{Of: map[string]keyState{"shop": keyWorks}, In: map[string][]string{"blog": {"shop"}}}), f.access.Import(t.Context(), old)); err != nil {
		t.Fatal(err)
	}
	f.expect(200, "POST", "/api/projects/bank/restore", `{"copy":"some","as":"bank"}`)
	f.expect(200, "POST", "/api/backups/restore", "")
	f.expect(200, "PUT", "/api/people/"+id+"/rights", `{"shop":"view","blog":"view","bank":"manage"}`)
}
