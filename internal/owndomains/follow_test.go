package owndomains

import (
	"errors"
	"testing"
	"time"

	"vps-control/internal/domains"
)

func TestANewNameIsFollowedUntilItWorks(t *testing.T) {
	f := newFixture(t)
	f.visitors.progress = domains.Progress{State: domains.Late, Problem: "missing"}
	f.must(f.set("app", "shop.lan.dev", 3000))
	progress := func() *domains.Progress {
		t.Helper()
		state, err := f.State(lan)
		f.must(err)
		return state.Domains[0].Progress
	}
	f.checkFresh(t.Context(), time.Now())
	if one := f.visitors.asked["shop.lan.dev"]; one.Zone != "lan.dev" || one.Since == 0 {
		t.Errorf("asked for %+v", f.visitors.asked)
	}
	if got := progress(); got == nil || *got != f.visitors.progress {
		t.Errorf("before it works: %+v", got)
	}
	// Others hear that it does not work, but not why.
	if got := f.List()[0].Progress; got == nil || *got != (domains.Progress{State: domains.Late}) {
		t.Errorf("for others: %+v", got)
	}
	f.open(f.Dir) // a restart does not make it look done
	if progress() == nil {
		t.Error("forgotten after a restart")
	}
	f.visitors.works = []string{"shop.lan.dev"}
	f.checkFresh(t.Context(), time.Now())
	f.visitors.works = nil
	if got := progress(); got != nil {
		t.Errorf("after it worked: %+v", got)
	}
	f.must(f.set("app", "shop.lan.dev", 4000))
	if got := progress(); got != nil {
		t.Errorf("a change of the port: %+v", got)
	}
	f.checkFresh(t.Context(), time.Now())
	if len(f.visitors.asked) != 0 {
		t.Errorf("still asks for %v", f.visitors.asked)
	}
}

// Without its record, a link would have the network of the visitor remember that there is no such name.
func TestANameWithoutARecordIsNoLink(t *testing.T) {
	f := newFixture(t)
	f.projects.fails["app"] = errors.New("Incus does not answer")
	f.must(f.set("app", "shop.lan.dev", 3000))
	d := f.List()[0]
	if d.State != failed || d.Progress == nil || d.Progress.State != domains.Late {
		t.Errorf("%+v, progress %+v", d, d.Progress)
	}
	f.checkFresh(t.Context(), time.Now())
	if len(f.visitors.asked) != 0 {
		t.Errorf("asked for %v", f.visitors.asked)
	}
}
