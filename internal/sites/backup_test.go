package sites

import (
	"os"
	"path/filepath"
	"testing"

	"vps-control/internal/unixtest"
)

func TestSitesComeBackWithTheirKeys(t *testing.T) {
	old := setup(t)
	private := blog
	private.Private = true
	if err := old.Create(t.Context(), private, nil); err != nil {
		t.Fatal(err)
	}
	old.step("blog")
	saved := filepath.Join(filepath.Dir(old.dir), "saved") // hard links need the same disk
	if err := old.Save(saved); err != nil {
		t.Fatal(err)
	}

	free := func(string) bool { return false }
	f := setup(t)
	if err := f.Restore(old.store, saved, func(name string) bool { return name == "blog" }); err != nil || len(f.List()) != 0 {
		t.Fatalf("took the name of something else: %+v, %v", f.List(), err)
	}
	if err := f.Restore(old.store, saved, free); err != nil {
		t.Fatal(err)
	}
	s := f.List()[0]
	if s.Key == "" || s.Key != old.List()[0].Key || s.Live != 0 || len(s.Deployments) != 1 || s.Deployments[0].Kept {
		t.Fatalf("%+v", s)
	}
	if info, err := os.Stat(f.keyFile("blog")); err != nil || !unixtest.HasMode(info, 0o600) {
		t.Errorf("the key: %v, %v", info, err)
	}
	f.step("blog")
	f.expect("/", "one")

	if err := f.Restore(old.store, saved, free); err != nil { // a second time changes nothing
		t.Fatal(err)
	}
	if s := f.List(); len(s) != 1 || s[0].Live != 2 {
		t.Errorf("%+v", s)
	}
}
