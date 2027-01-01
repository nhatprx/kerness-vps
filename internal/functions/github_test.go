package functions

import (
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/github"
	"vps-control/internal/github/githubtest"
	"vps-control/internal/unixtest"
)

func TestFunctionThroughTheGitHubApp(t *testing.T) {
	unixtest.Needs(t, "ulimit, for git")
	f := setup(t)
	f.repo = t.TempDir()
	f.git("init", "-q", "-b", "main")
	f.push(map[string]string{"index.mjs": "one"})
	h := githubtest.New(t)
	h.Repos = []githubtest.Repo{{ID: 1, Name: "someone/hook", Private: true, Installed: true}}
	f.git("clone", "-q", "--bare", f.repo, filepath.Join(h.Dir, "someone/hook.git"))
	c := github.Open(t.TempDir(), github.Endpoints{API: h.API(), Web: h.URL}, func() bool { return false }, func(string, bool) {})
	start, err := c.MakeApp("owner", "s", "", github.Local, []string{github.Local})
	f.must(err)
	_, err = c.Finish(t.Context(), "owner", "s", h.Create(start.URL, start.Manifest))
	f.must(err)
	page, _, err := c.SignIn("owner", "s", github.Local)
	f.must(err)
	_, err = c.Finish(t.Context(), "owner", "s", h.Authorize(page, "someone"))
	f.must(err)
	f.GitHub = c

	config := Config{Runtime: Node, Repository: "someone/hook", Branch: "main", Private: true, Via: github.Via}
	if err := f.Create(github.ForPerson(t.Context(), "m-lan"), "m-lan", "hook", config, nil); err == nil || f.Exists("hook") {
		t.Fatalf("somebody without the account: %v", err)
	}
	owner := github.ForPerson(t.Context(), "owner")
	f.must(f.Create(owner, "owner", "hook", config, nil))
	f.step()
	f.expect("hook", Ready, 1, "one")
	if v := f.view("hook"); v.Config.Private || v.Key != "" || v.Config.Via != github.Via {
		t.Errorf("%+v", v)
	}
	h.Edit("someone/hook", func(r *githubtest.Repo) { r.Installed = false })
	h.Expire()
	f.step()
	if v := f.view("hook"); !strings.Contains(v.Error, "new commits do not come") || v.Live != 1 {
		t.Errorf("%q, live %d", v.Error, v.Live)
	}
	config.Via = ""
	f.must(f.Update(owner, "hook", config))
	if one, _ := f.get("hook"); one.Grant != nil || one.Key == "" {
		t.Errorf("%+v", one)
	}
}
