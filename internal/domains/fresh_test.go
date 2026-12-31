package domains

import (
	"reflect"
	"testing"
	"time"
)

func (f *fixture) saysOf(name, want, when string) {
	f.t.Helper()
	if got := f.State().Progress[name].State; got != want {
		f.t.Errorf("%s: %q instead of %q", when, got, want)
	}
}

// later makes the name older, as if time had passed.
func (f *fixture) later(name string, by time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	one := f.settings.Fresh[name]
	seen := f.seen[name]
	one.Since -= by.Milliseconds()
	seen.since, seen.next = one.Since, seen.next.Add(-by)
	f.settings.Fresh[name], f.seen[name] = one, seen
}

func TestANameIsDoneWhenItAnswers(t *testing.T) {
	const name = "shop.example.com"
	f := setup(t)
	f.answers = map[string]answer{name: notYet}
	f.publishes(shop(80), "shop")
	f.saysOf(name, Creating, "at first")
	look := func() { f.checkFresh(t.Context(), time.Now()) }
	look()
	f.saysOf(name, Creating, "not there yet")

	f.open() // a restart of the dashboard, or of the page
	f.saysOf(name, Creating, "after a restart")
	look()
	f.later(name, usualTime)
	if got := f.State().Progress[name]; got != (Progress{Late, "missing"}) {
		t.Errorf("after a long time: %+v", got)
	}
	f.answers[name] = unknown
	look()
	f.saysOf(name, Unchecked, "the VPS cannot look")
	f.later(name, time.Minute)
	f.answers[name] = silent
	look()
	f.saysOf(name, Silent, "the app is off")
	f.later(name, time.Minute)
	f.answers[name] = works
	f.busy.Lock() // something else is being changed
	look()
	f.saysOf(name, "", "it works")
	if len(f.settings.Fresh) != 1 {
		t.Error("it is not saved, but forgotten")
	}
	f.busy.Unlock()
	look()
	if len(f.settings.Fresh) != 0 {
		t.Errorf("still new: %+v", f.settings.Fresh)
	}
	f.open()
	f.saysOf(name, "", "after the next restart")

	// Another port of it is another name, but the same one with another port is not.
	f.set("typed.example.com", "shop", 1)
	f.answers["typed.example.com"] = works
	look()
	look()
	f.set("typed.example.com", "shop", 2)
	if got := f.State().Progress; len(got) != 0 {
		t.Errorf("a change of the port: %+v", got)
	}
}

func TestANameThatWentAwayIsForgotten(t *testing.T) {
	const name = "shop.example.com"
	f := setup(t)
	f.answers = map[string]answer{name: silent}
	f.publishes(shop(80), "shop")
	f.checkFresh(t.Context(), time.Now())
	if err := f.Unpublish(t.Context(), shop(80)); err != nil {
		t.Fatal(err)
	}
	if len(f.settings.Fresh) != 0 || len(f.State().Progress) != 0 {
		t.Errorf("left %+v", f.settings.Fresh)
	}
	time.Sleep(2 * time.Millisecond)
	f.publishes(shop(80), "shop")
	f.saysOf(name, Creating, "published again")

	f.connector.err = errNoTunnel
	if err := f.Set(t.Context(), Domain{Name: "blog.example.com", Project: "blog", Port: 80}, false); err == nil {
		t.Error("no error")
	}
	if got := f.State().Progress; !reflect.DeepEqual(got, map[string]Progress{name: {State: Creating}}) {
		t.Errorf("after a failure: %+v", got)
	}
}

func TestAnAppThatSaysNothingIsNotWaitedForForEver(t *testing.T) {
	const name = "shop.example.com"
	f := setup(t)
	for found, after := range map[answer]time.Duration{empty: emptyFor, silent: silentFor} {
		f.answers = map[string]answer{name: found}
		f.publishes(shop(80), "shop")
		f.checkFresh(t.Context(), time.Now())
		if len(f.State().Progress) != 1 {
			t.Errorf("answer %d counts at once", found)
		}
		f.later(name, after)
		f.checkFresh(t.Context(), time.Now())
		if len(f.settings.Fresh) != 0 {
			t.Errorf("answer %d never counts", found)
		}
		if err := f.Unpublish(t.Context(), shop(80)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDoorsAreNotAskedFor(t *testing.T) {
	f := setup(t)
	if err := f.SetBase(t.Context(), "example.net", nil, false); err != nil {
		t.Fatal(err)
	}
	if len(f.State().Domains) != 2 || len(f.State().Progress) != 0 {
		t.Errorf("state %+v", f.State())
	}
}
