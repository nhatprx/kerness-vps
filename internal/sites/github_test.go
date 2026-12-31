package sites

import (
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/github"
	"vps-control/internal/github/githubtest"
)

func TestSiteThroughTheGitHubApp(t *testing.T) {
	f := setup(t)
	h := githubtest.New(t)
	h.Repos = []githubtest.Repo{{ID: 1, Name: "someone/blog", Private: true, Installed: true}}
	f.git("clone", "-q", "--bare", f.repo, filepath.Join(h.Dir, "someone/blog.git"))
	c := github.Open(t.TempDir(), github.Endpoints{API: h.API(), Web: h.URL}, func() bool { return false }, func(string, bool) {})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	start, err := c.MakeApp("owner", "s", "", github.Local, []string{github.Local})
	must(err)
	_, err = c.Finish(t.Context(), "owner", "s", h.Create(start.URL, start.Manifest))
	must(err)
	page, _, err := c.SignIn("owner", "s", github.Local)
	must(err)
	_, err = c.Finish(t.Context(), "owner", "s", h.Authorize(page, "someone"))
	must(err)
	f.GitHub = c

	site := Config{Name: "blog", Repository: "someone/blog", Branch: "main", Private: true, Output: ".", Via: github.Via}
	if err := f.Create(github.ForPerson(t.Context(), "m-lan"), site, nil); err == nil || f.Exists("blog") {
		t.Fatalf("somebody without the account: %v", err)
	}
	owner := github.ForPerson(t.Context(), "owner")
	must(f.Create(owner, site, nil))
	f.step("blog")
	f.expect("/", "one")
	if v := f.List()[0]; v.Private || v.Key != "" || v.Via != github.Via {
		t.Errorf("%+v", v)
	}

	h.Edit("someone/blog", func(r *githubtest.Repo) { r.Installed = false })
	h.Expire()
	f.step("blog")
	if v := f.List()[0]; !strings.Contains(v.Error, "new commits do not come") || v.Live != 1 {
		t.Errorf("%q, live %d", v.Error, v.Live)
	}
	f.expect("/", "one")
	site.SinglePage = true
	must(f.Update(t.Context(), site, nil)) // what has nothing to do with GitHub
	h.Edit("someone/blog", func(r *githubtest.Repo) { r.Installed = true })
	must(f.Update(owner, site, nil))
	f.step("blog")
	if v := f.List()[0]; v.Error != "" {
		t.Error(v.Error)
	}
	site.Via, site.Private = "", true
	must(f.Update(owner, site, nil))
	if s, _ := f.get("blog"); s.Grant != nil || s.Key == "" {
		t.Errorf("%+v", s)
	}
	site.Via = "gitlab"
	if f.Update(owner, site, nil) == nil {
		t.Error("accepted another way to read")
	}
}
