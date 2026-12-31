package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/github/githubtest"
	"vps-control/internal/unixtest"
)

const (
	olivia = "owner" // of the VPS
	minh   = "m-minh"
	lan    = "m-lan"
	door   = "https://dev.example.com/github"
)

type fixture struct {
	*Connection
	t        *testing.T
	hub      *githubtest.Hub
	dir      string
	isPaused bool
	said     []string // all that people or the log get to see
}

// setup has an App, and repositories of the owner and of two developers.
func setup(t *testing.T) *fixture {
	f := &fixture{t: t, hub: githubtest.New(t), dir: t.TempDir()}
	f.hub.Repos = []githubtest.Repo{
		{ID: 1, Name: "olivia/secret", Private: true, Installed: true, Branches: []string{"main"}},
		{ID: 2, Name: "minh/shop", Private: true, Installed: true, Branches: []string{"main", "next", "feature/cart", "feature/pay"}},
		{ID: 3, Name: "minh/hidden", Private: true, Branches: []string{"main"}},
		{ID: 4, Name: "lan/web", Private: true, Installed: true, Readers: []string{"minh"}, Branches: []string{"main"}},
		{ID: 5, Name: "lan/open", Installed: true, Branches: []string{"main"}},
	}
	f.open()
	start, err := f.MakeApp(olivia, "session", "", Local, []string{Local, door})
	f.must(err)
	isApp, err := f.Finish(t.Context(), olivia, "session", f.hub.Create(start.URL, start.Manifest))
	if f.must(err); !isApp || !start.Returns {
		t.Fatalf("%v, %+v", isApp, start)
	}
	return f
}

func (f *fixture) open() {
	f.Connection = Open(f.dir, Endpoints{API: f.hub.API(), Web: f.hub.URL}, func() bool { return f.isPaused }, func(message string, _ bool) { f.said = append(f.said, message) })
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) connect(person, user string) {
	f.t.Helper()
	page, returns, err := f.SignIn(person, "session of "+person, door)
	if f.must(err); !returns {
		f.t.Error("GitHub cannot send them back to the door")
	}
	_, err = f.Finish(f.t.Context(), person, "session of "+person, f.hub.Authorize(page, user))
	f.must(err)
}

func (f *fixture) names(person, search string) (names []string) {
	f.t.Helper()
	page, err := f.Repositories(f.t.Context(), person, search, 1, false)
	f.must(err)
	for _, one := range page.Repositories {
		names = append(names, one.Name)
	}
	return names
}

func (f *fixture) refused(what string, err, want error) {
	f.t.Helper()
	if err == nil || want != nil && err.Error() != want.Error() {
		f.t.Errorf("%s: %v, want %v", what, err, want)
	}
	if err != nil {
		f.said = append(f.said, err.Error())
	}
}

func (f *fixture) hasNoSecrets() {
	f.t.Helper()
	for _, person := range []string{olivia, minh, lan} {
		f.said = append(f.said, fmt.Sprintf("%+v", f.State(person, true, nil)))
	}
	for _, secret := range f.hub.Secrets() {
		for _, text := range f.said {
			if strings.Contains(text, secret) {
				f.t.Errorf("%q has the secret %s", text, secret)
			}
		}
	}
}

func (f *fixture) as(person string) context.Context { return ForPerson(f.t.Context(), person) }

func TestMakingTheApp(t *testing.T) {
	f := setup(t)
	if p := f.hub.Manifest; p["public"] != true || fmt.Sprint(p["default_permissions"]) != "map[contents:read metadata:read]" || p["hook_attributes"] != nil || len(fmt.Sprint(p["name"])) > 34 {
		t.Errorf("the manifest is %+v", p)
	}
	s := f.State(olivia, true, []string{Local, door, "https://vps.example.com/github"})
	if !s.IsReady || s.Account != nil || s.App == nil || s.App.Page != f.hub.URL+"/settings/apps/kerness-test" || !slices.Equal(s.App.Missing, []string{"https://vps.example.com/github"}) || s.InstallPage != f.hub.URL+"/apps/kerness-test/installations/new" {
		t.Errorf("%+v, %+v", s, s.App)
	}
	if s := f.State(minh, false, nil); s.App != nil || !s.IsReady {
		t.Errorf("a developer sees %+v", s)
	}
	info, err := os.Stat(filepath.Join(f.dir, File))
	if f.must(err); !unixtest.HasMode(info, 0o600) {
		t.Errorf("mode %v", info.Mode())
	}
	_, err = f.MakeApp(olivia, "session", "", Local, nil)
	f.refused("a second App", err, errHasApp)
	f.must(f.AddAddresses(t.Context(), []string{Local, "https://vps.example.com/github"}))
	if _, returns, _ := f.SignIn(olivia, "s", "https://vps.example.com/github"); !returns {
		t.Error("the new address is not in use")
	}
	if page, returns, _ := f.SignIn(olivia, "s", "https://other.example.com/github"); returns || !strings.Contains(page, url.QueryEscape(Local)) {
		t.Errorf("an address that GitHub does not know: %s", page)
	}

	left, err := f.RemoveApp(t.Context())
	if f.must(err); left != f.hub.URL+"/settings/apps/kerness-test/advanced" {
		t.Error(left)
	}
	if _, err := os.Stat(filepath.Join(f.dir, File)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the key is still there: %v", err)
	}
	_, _, err = f.SignIn(minh, "s", Local)
	f.refused("no App", err, errNoApp)
	for _, team := range []string{"a/b", "../x", "a b", "?x"} {
		_, err := f.MakeApp(olivia, "s", team, Local, nil)
		f.refused(team, err, errBadTeam)
	}
	start, err := f.MakeApp(olivia, "s", "acme", "", []string{Local})
	if f.must(err); start.Returns {
		t.Error("GitHub cannot reach an address in the tunnel")
	}
	back := f.hub.Create(start.URL, start.Manifest)
	_, err = f.Finish(t.Context(), minh, "s", back)
	f.refused("the answer of somebody else", err, errOldSignIn)
	_, err = f.Finish(t.Context(), olivia, "another session", back)
	f.refused("another session", err, errOldSignIn)
	_, err = f.Finish(t.Context(), olivia, "s", back)
	f.must(err)
	if s := f.State(olivia, true, nil); s.App.Page != f.hub.URL+"/organizations/acme/settings/apps/kerness-test" || s.App.Owner != "acme" {
		t.Errorf("%+v", s.App)
	}
	f.hasNoSecrets()
}

func TestAnswersOfGitHub(t *testing.T) {
	f := setup(t)
	page, _, err := f.SignIn(minh, "s", Local)
	f.must(err)
	back := f.hub.Authorize(page, "minh")
	_, query, _ := strings.Cut(back, "?")
	for name, tc := range map[string]struct {
		person, session, address string
		want                     error
	}{
		"nothing":          {minh, "s", "", errBadAddress},
		"no code":          {minh, "s", Local + "?state=x", errBadAddress},
		"unknown state":    {minh, "s", Local + "?code=a&state=b", errOldSignIn},
		"no state":         {minh, "s", Local + "?code=a", errOldSignIn},
		"another person":   {lan, "s", back, errOldSignIn},
		"another session":  {minh, "t", back, errOldSignIn},
		"far too long":     {minh, "s", back + strings.Repeat("x", 9000), errBadAddress},
		"without a person": {"", "", back, errOldSignIn},
	} {
		_, err := f.Finish(t.Context(), tc.person, tc.session, tc.address)
		f.refused(name, err, tc.want)
	}
	if _, err := f.Finish(t.Context(), minh, "s", " ?"+query+"#x "); err != nil {
		t.Errorf("only the end of the address: %v", err)
	}
	_, err = f.Finish(t.Context(), minh, "s", back)
	f.refused("twice", err, errOldSignIn)

	page, _, _ = f.SignIn(minh, "s", Local)
	u, _ := url.Parse(page)
	_, err = f.Finish(t.Context(), minh, "s", Local+"?error=access_denied&state="+u.Query().Get("state"))
	f.refused("cancelled", err, errCancelled)
	page, _, _ = f.SignIn(minh, "s", Local)
	back = f.hub.Authorize(page, "minh")
	f.mu.Lock()
	for state, a := range f.attempts {
		a.since = a.since.Add(-signInWithin - time.Second)
		f.attempts[state] = a
	}
	f.mu.Unlock()
	_, err = f.Finish(t.Context(), minh, "s", back)
	f.refused("too late", err, errOldSignIn)
	if s := f.State(minh, false, nil); s.Account == nil || s.Account.Login != "minh" {
		t.Errorf("the account from before is gone: %+v", s)
	}
	f.hasNoSecrets()
}

// The App reads all three, but each person gets only what GitHub lets their own account see.
func TestPeopleSeeOnlyTheirRepositories(t *testing.T) {
	f := setup(t)
	_, err := f.Repositories(t.Context(), minh, "", 1, false)
	f.refused("not connected", err, errNotConnected)
	_, err = f.Choose(f.as(minh), "olivia/secret", nil, true)
	f.refused("not connected", err, errNotConnected)
	f.connect(minh, "minh")
	f.connect(lan, "lan")
	if got, want := f.names(minh, ""), []string{"lan/web", "minh/shop"}; !slices.Equal(got, want) {
		t.Errorf("minh sees %q, want %q", got, want)
	}
	if got, want := f.names(lan, ""), []string{"lan/open", "lan/web"}; !slices.Equal(got, want) {
		t.Errorf("lan sees %q, want %q", got, want)
	}
	if got := f.names(minh, " SHOP"); !slices.Equal(got, []string{"minh/shop"}) {
		t.Errorf("a search finds %q", got)
	}
	for _, name := range []string{"olivia/secret", "minh/hidden", "nobody/here"} {
		_, err := f.Choose(f.as(minh), name, nil, true)
		f.refused(name, err, errNoRepository)
		_, err = f.Branches(t.Context(), minh, name, "")
		f.refused(name, err, errNoRepository)
	}
	_, err = f.Choose(t.Context(), "minh/shop", nil, true)
	f.refused("nobody asks", err, errNotConnected)
	g, err := f.Choose(f.as(minh), "minh/shop", nil, true)
	if f.must(err); g != (Grant{minh, 2}) {
		t.Errorf("%+v", g)
	}
	// Somebody else who may change the app cannot make it read another repository, but can change the rest of it.
	if again, err := f.Choose(f.as(lan), "minh/shop", &g, true); err != nil || again != g {
		t.Errorf("%+v, %v", again, err)
	}
	if again, err := f.Choose(f.as(lan), "minh/shop", &g, false); err != nil || again != g {
		t.Errorf("one that does not work: %+v, %v", again, err)
	}
	var none *Connection
	_, err = none.Choose(f.as(minh), "minh/shop", nil, true)
	f.refused("no connection", err, errNoApp)
	f.hasNoSecrets()
}

func TestLists(t *testing.T) {
	f := setup(t)
	f.hub.Repos = nil
	for i := range 250 {
		f.hub.Repos = append(f.hub.Repos, githubtest.Repo{ID: int64(i + 1), Name: fmt.Sprintf("minh/r%03d", i), Private: true, Installed: true, Branches: []string{"main"}})
	}
	for i := range 350 {
		f.hub.Repos[0].Branches = append(f.hub.Repos[0].Branches, fmt.Sprintf("b/%d", i))
	}
	f.connect(minh, "minh")
	page, err := f.Repositories(t.Context(), minh, "", 1, false)
	if f.must(err); page.Total != 250 || page.Pages != 9 || len(page.Repositories) != 30 || page.Repositories[0].Name != "minh/r249" || page.IsPartial {
		t.Errorf("%d of %d on %d pages, first %+v", len(page.Repositories), page.Total, page.Pages, page.Repositories[0])
	}
	calls := len(f.hub.Calls)
	page, err = f.Repositories(t.Context(), minh, "r00", 99, true)
	if f.must(err); page.Page != 1 || page.Total != 10 {
		t.Errorf("%+v", page)
	}
	if len(f.hub.Calls) != calls {
		t.Error("GitHub was asked again at once")
	}
	b, err := f.Branches(t.Context(), minh, "minh/r000", "")
	if f.must(err); b.Main != "main" || len(b.Names) != 300 || !b.IsPartial {
		t.Errorf("%d branches, %v", len(b.Names), b.IsPartial)
	}
	b, err = f.Branches(t.Context(), minh, "minh/r000", "b/34")
	if f.must(err); len(b.Names) != 11 || b.IsPartial {
		t.Errorf("%+v", b)
	}
	for _, bad := range []string{"../x", "a b", "-x"} {
		_, err = f.Branches(t.Context(), minh, "minh/r000", bad)
		f.refused(bad, err, nil)
		_, err = f.Branches(t.Context(), minh, "minh/"+bad+"/../..", "")
		f.refused(bad, err, nil)
	}
}

func TestTooManyRequests(t *testing.T) {
	f := setup(t)
	f.connect(minh, "minh")
	f.connect(lan, "lan")
	f.hub.Busy = 1
	_, err := f.Repositories(t.Context(), minh, "", 1, false)
	f.refused("too many", err, errBusy)
	calls := len(f.hub.Calls)
	_, err = f.Repositories(t.Context(), minh, "", 1, false)
	f.refused("still too many", err, errBusy)
	if len(f.hub.Calls) != calls {
		t.Error("asked again before GitHub wants that")
	}
	if len(f.names(lan, "")) != 2 {
		t.Error("somebody else has to wait too")
	}
}

func TestTokensOfPeopleAreRenewed(t *testing.T) {
	f := setup(t)
	f.hub.Lasts = time.Minute // so each one is due at once
	f.connect(minh, "minh")
	before, _ := f.account(minh)
	f.names(minh, "")
	after, _ := f.account(minh)
	if before.Access == after.Access || before.Refresh == after.Refresh || f.hub.People() != 1 {
		t.Errorf("not renewed, or %d tokens work", f.hub.People())
	}
	f.open() // the new one is safe on the disk
	f.names(minh, "")

	f.isPaused = true
	_, err := f.Repositories(t.Context(), minh, "", 1, true)
	f.must(err) // from memory
	f.forget(minh)
	_, err = f.Repositories(t.Context(), minh, "", 1, true)
	f.refused("during an update", err, errPaused)
	f.isPaused = false

	f.hub.Revoke("minh")
	_, err = f.Repositories(t.Context(), minh, "", 1, true)
	f.refused("taken away at GitHub", err, errEnded)
	if s := f.State(minh, false, nil); s.Account == nil || !s.Account.Ended {
		t.Errorf("%+v", s.Account)
	}
	f.hub.Lasts = 8 * time.Hour
	f.connect(minh, "minh")
	f.names(minh, "")
	f.hub.Revoke("minh") // now one that still seems good
	f.forget(minh)
	_, err = f.Repositories(t.Context(), minh, "", 1, true)
	f.refused("taken away early", err, errEnded)

	f.connect(minh, "minh")
	f.hub.IsGone = true
	f.forget(minh)
	_, err = f.Repositories(t.Context(), minh, "", 1, true)
	f.refused("the App is deleted", err, errAppGone)
	if s := f.State(olivia, true, nil); s.Error == nil || f.State(minh, false, nil).Error != nil {
		t.Errorf("the owner is not told: %+v", s)
	}
	f.hasNoSecrets()
}

func TestDisconnect(t *testing.T) {
	f := setup(t)
	f.connect(minh, "minh")
	g, err := f.Choose(f.as(minh), "minh/shop", nil, true)
	f.must(err)
	f.connect(minh, "minh")
	if n := f.hub.People(); n != 1 {
		t.Errorf("%d tokens work after connecting again", n)
	}
	f.must(f.Disconnect(t.Context(), minh))
	f.must(f.Disconnect(t.Context(), minh))
	if n := f.hub.People(); n != 0 {
		t.Errorf("%d tokens still work", n)
	}
	_, err = f.Reader(&g, "minh/shop").Newest(t.Context(), "main")
	f.refused("after disconnecting", err, errGone)
	_, err = f.Reader(nil, "minh/shop").Newest(t.Context(), "main")
	f.refused("no grant", err, errGone)
	if raw, _ := os.ReadFile(filepath.Join(f.dir, File)); strings.Contains(string(raw), "ghu_") || strings.Contains(string(raw), "ghr_") {
		t.Error("a token is still on the disk")
	}
}

func TestDamagedFile(t *testing.T) {
	f := setup(t)
	f.must(os.WriteFile(filepath.Join(f.dir, File), []byte(`{"app": "ghs_secret`), 0o600))
	f.open()
	if s := f.State(olivia, true, nil); s.IsReady || s.Error == nil || strings.Contains(*s.Error, "ghs") {
		t.Errorf("%+v", s)
	}
	_, err := f.MakeApp(olivia, "s", "", Local, nil)
	f.must(err)
}

// git has real repositories, and answers like GitHub.
func TestReadingWithAToken(t *testing.T) {
	unixtest.Needs(t, "ulimit, for git")
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	f := setup(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	work := t.TempDir()
	git("init", "-q", work)
	f.must(os.WriteFile(filepath.Join(work, "index.html"), []byte("hello"), 0o600))
	git("-C", work, "add", "-A")
	git("-C", work, "commit", "-q", "-m", "Start")
	commit := git("-C", work, "rev-parse", "HEAD")
	for _, name := range []string{"minh/shop", "minh/store", "lan/web"} {
		git("clone", "-q", "--bare", work, filepath.Join(f.hub.Dir, name+".git"))
	}
	f.connect(minh, "minh")
	g, err := f.Choose(f.as(minh), "minh/shop", nil, true)
	f.must(err)
	r := f.Reader(&g, "minh/shop")
	newest := func(want string) {
		t.Helper()
		if got, err := r.Newest(t.Context(), "main"); err != nil || got != want {
			t.Errorf("%q, %v", got, err)
		}
	}
	newest(commit)
	calls := len(f.hub.Calls)
	newest(commit)
	if len(f.hub.Calls) != calls {
		t.Error("looking for commits needs the API each time")
	}
	dir := t.TempDir()
	code, err := r.Code(t.Context(), dir, "main", ".")
	if f.must(err); code.Commit != commit || code.Message != "Start" {
		t.Errorf("%+v", code)
	}
	code.Tar.Close()
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}

	f.hub.Expire() // before its time
	newest(commit)
	f.hub.Move("minh/shop", "minh/store")
	newest(commit)
	f.hub.Expire()
	newest(commit)

	f.hub.Edit("minh/store", func(r *githubtest.Repo) { r.Installed = false })
	_, err = r.Newest(t.Context(), "main")
	f.refused("not installed any more", err, errWithdrawn("minh/shop"))
	f.hub.Edit("minh/store", func(r *githubtest.Repo) { r.Installed = true })
	newest(commit)

	// A repository of somebody else, until minh may not see it any more.
	theirs, err := f.Choose(f.as(minh), "lan/web", nil, true)
	f.must(err)
	r = f.Reader(&theirs, "lan/web")
	newest(commit)
	f.hub.Edit("lan/web", func(r *githubtest.Repo) { r.Readers = nil })
	f.hub.Expire()
	_, err = r.Newest(t.Context(), "main")
	f.refused("not seen any more", err, errWithdrawn("lan/web"))
	f.hub.Edit("lan/web", func(r *githubtest.Repo) { r.ID, r.Readers = 99, []string{"minh"} })
	_, err = r.Newest(t.Context(), "main")
	f.refused("another repository of the same name", err, errTaken)
	f.hasNoSecrets()
}

// Whoever looks at the processes or at what git leaves behind must not find the token.
func TestTheTokenStaysOutOfArguments(t *testing.T) {
	unixtest.Needs(t, "a program in place of git")
	f := setup(t)
	f.connect(minh, "minh")
	g, err := f.Choose(f.as(minh), "minh/shop", nil, true)
	f.must(err)
	bin, seen := t.TempDir(), filepath.Join(t.TempDir(), "seen")
	f.must(os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$@\" >>"+seen+"\nenv | grep GIT_CONFIG_ >>"+seen+".env\necho \"fatal: $GIT_CONFIG_KEY_0\" >&2\nexit 128\n"), 0o700))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	_, err = f.Reader(&g, "minh/shop").Newest(t.Context(), "main")
	f.refused("a git that fails", err, nil)
	arguments, _ := os.ReadFile(seen)
	environment, _ := os.ReadFile(seen + ".env")
	if !strings.Contains(string(arguments), f.hub.URL+"/minh/shop.git") || strings.Contains(string(arguments), "ghs_") || strings.Contains(string(arguments), "Basic") {
		t.Errorf("the arguments are %s", arguments)
	}
	if !strings.Contains(string(environment), "Authorization: Basic ") {
		t.Errorf("the environment has %s", environment)
	}
	f.hasNoSecrets()
}

// Whoever presses Connect very often must not end what others have begun.
func TestSignInsOfOthersStay(t *testing.T) {
	f := setup(t)
	page, _, err := f.SignIn(minh, "session", Local)
	f.must(err)
	for range 1000 {
		_, _, err := f.SignIn(lan, "session", Local)
		f.must(err)
	}
	last, _, err := f.SignIn(lan, "session", Local)
	f.must(err)
	for person, one := range map[string]string{minh: page, lan: last} {
		if _, err := f.Finish(t.Context(), person, "session", f.hub.Authorize(one, person[2:])); err != nil {
			t.Errorf("%s: %v", person, err)
		}
	}
}
