package apps

import (
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/github"
	"vps-control/internal/github/githubtest"
)

// atGitHub puts the repository of the fixture at a GitHub for tests, as two private ones that the person "m-minh" may read.
func (f *fixture) atGitHub() *githubtest.Hub {
	f.t.Helper()
	h := githubtest.New(f.t)
	for i, name := range []string{"someone/shop", "someone/web"} {
		h.Repos = append(h.Repos, githubtest.Repo{ID: int64(i + 1), Name: name, Private: true, Installed: true})
		f.git("clone", "-q", "--bare", f.repo, filepath.Join(h.Dir, name+".git"))
	}
	c := github.Open(f.t.TempDir(), github.Endpoints{API: h.API(), Web: h.URL}, func() bool { return false }, func(string, bool) {})
	start, err := c.MakeApp("owner", "s", "", github.Local, []string{github.Local})
	f.must(err)
	_, err = c.Finish(f.t.Context(), "owner", "s", h.Create(start.URL, start.Manifest))
	f.must(err)
	page, _, err := c.SignIn("m-minh", "s", github.Local)
	f.must(err)
	_, err = c.Finish(f.t.Context(), "m-minh", "s", h.Authorize(page, "someone"))
	f.must(err)
	f.GitHub = c
	return h
}

func TestAppThroughTheGitHubApp(t *testing.T) {
	f := setup(t)
	h := f.atGitHub()
	minh := github.ForPerson(t.Context(), "m-minh")
	c := shop
	c.Via, c.Private = github.Via, true // without a key, whatever the request says
	if err := f.Save(github.ForPerson(t.Context(), "m-lan"), "shop", c, nil); err == nil || f.Exists("shop") {
		t.Fatalf("somebody without the account: %v", err)
	}
	f.must(f.Save(minh, "shop", c, nil))
	f.step()
	f.last(Ready, 1, 1)
	if v := f.Get("shop"); v.Private || v.Via != github.Via || v.Key != "" {
		t.Errorf("%+v", v)
	}
	c.Extra = []Source{{Repository: "someone/Web", Branch: "main", Folder: "web", Via: github.Via}}
	f.must(f.Save(minh, "shop", c, nil))
	f.step()
	f.last(Ready, 2, 2)

	// Taken away at GitHub: the app stays, the page says why nothing new comes, and other settings can still change.
	h.Edit("someone/web", func(r *githubtest.Repo) { r.Installed = false })
	h.Expire()
	f.step()
	if v := f.Get("shop"); !strings.Contains(v.Error, "does not let the VPS read someone/Web") || v.Live != 2 || len(v.Deployments) != 2 {
		t.Errorf("%q, live %d", v.Error, v.Live)
	}
	c.Follow = false
	f.must(f.Save(github.ForPerson(t.Context(), "m-lan"), "shop", c, nil))
	h.Edit("someone/web", func(r *githubtest.Repo) { r.Installed = true })
	f.must(f.Deploy(t.Context(), "shop"))
	f.settle()
	f.last(Ready, 3, 3)

	// The same after a restart of the dashboard, and in a backup.
	hub := f.GitHub
	saved, old := t.TempDir(), &memory{raw: f.store.raw}
	f.must(f.Export(saved))
	f.store = &memory{}
	f.open(filepath.Join(t.TempDir(), "apps"))
	f.GitHub = hub
	f.must(f.Restore(old, saved, func(string) bool { return false }))
	f.must(f.Deploy(t.Context(), "shop"))
	f.settle()

	f.must(hub.Disconnect(t.Context(), "m-minh"))
	if err := f.Deploy(t.Context(), "shop"); err == nil || !strings.Contains(err.Error(), "not connected any more") {
		t.Errorf("after the person is gone: %v", err)
	}
	if v := f.Get("shop"); v.Live != 3 && v.Live != 4 {
		t.Errorf("live is %d", v.Live)
	}
	for _, secret := range h.Secrets() {
		if strings.Contains(string(old.raw), secret) || strings.Contains(string(f.store.raw), secret) {
			t.Errorf("%s is in the database", secret)
		}
	}
	c.Extra, c.Via = nil, ""
	f.must(f.Save(t.Context(), "shop", c, nil))
	if a, _ := f.get("shop"); a.Grants != nil {
		t.Errorf("the grants stay: %+v", a.Grants)
	}
}
