package apps

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/deploykey"
)

// entry is a file "NAME" with its text, a folder "NAME/", a link "NAME -> TARGET", or something else with its type.
type entry struct {
	name, text string
	kind       byte
}

func tarOf(entries ...entry) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, e := range entries {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: e.name, Mode: 0o4755, Uid: 7, Uname: "somebody", Size: int64(len(e.text))}
		name, target, isLink := strings.Cut(e.name, " -> ")
		switch {
		case e.kind == tar.TypeXGlobalHeader:
			h = &tar.Header{Typeflag: e.kind, PAXRecords: map[string]string{"comment": "c0ffee"}}
		case isLink:
			h.Typeflag, h.Name, h.Linkname = tar.TypeSymlink, name, target
		case strings.HasSuffix(e.name, "/"):
			h.Typeflag = tar.TypeDir
		}
		if e.kind == tar.TypeLink || e.kind == tar.TypeFifo {
			h.Typeflag, h.Linkname = e.kind, target
		}
		if err := w.WriteHeader(h); err != nil {
			panic(err)
		}
		_, _ = io.WriteString(w, e.text)
	}
	_ = w.Close()
	return b.Bytes()
}

// contentOf lists what is in a tar file, as entry has it.
func contentOf(t *testing.T, raw []byte) (list []string) {
	t.Helper()
	r := tar.NewReader(bytes.NewReader(raw))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return list
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Mode&^0o777 != 0 || h.Uid != 0 || h.Uname != "" {
			t.Errorf("%s has more rights than its repository can give: %+v", h.Name, h)
		}
		text, _ := io.ReadAll(r)
		if h.Linkname != "" {
			text = []byte("-> " + h.Linkname)
		}
		list = append(list, strings.TrimSpace(h.Name+" "+string(text)))
	}
}

// hub is GitHub without git, so that these tests run everywhere.
type hub struct {
	t     *testing.T
	repos map[string]*hubRepository
	keys  map[string]string // the public key that came last, by repository
}

type hubRepository struct {
	commit, message string
	entries         []entry
	err             error
}

type hubAccess struct {
	*hub
	Source
	keyFile string
}

func (h hubAccess) open() (*hubRepository, error) {
	r := h.repos[h.Repository]
	if h.Private != (h.keyFile != "") || r == nil {
		h.t.Errorf("%+v is read with the key %q", h.Source, h.keyFile)
		return nil, deploykey.ErrDenied
	}
	if h.keyFile != "" {
		if _, err := os.Stat(h.keyFile); err != nil {
			h.t.Errorf("%s is read with a key that is not there", h.Repository)
		}
		key, _ := deploykey.Open(h.keyFile)
		h.keys[h.Repository] = key.Public
	}
	return r, r.err
}

func (h hubAccess) Newest(context.Context, string) (string, error) {
	r, err := h.open()
	if err != nil {
		return "", err
	}
	return r.commit, nil
}

func (h hubAccess) Code(_ context.Context, dir, _, _ string) (deploykey.Code, error) {
	r, err := h.open()
	if err != nil {
		return deploykey.Code{}, err
	}
	file := filepath.Join(h.t.TempDir(), "code.tar")
	if err := os.WriteFile(file, tarOf(r.entries...), 0o600); err != nil {
		return deploykey.Code{}, err
	}
	raw, err := os.Open(file)
	return deploykey.Code{Commit: r.commit, Message: r.message, Tar: raw}, err
}

func setupHub(t *testing.T) (*fixture, *hub) {
	f := newFixture(t)
	f.machine.model = `{"services":{"web":{"build":{"context":"/x"},"ports":[{"published":"3000","target":80}]}}}`
	f.builds.model = f.machine.model
	h := &hub{t: t, keys: map[string]string{}, repos: map[string]*hubRepository{
		"someone/shop": {commit: "a1", message: "Start", entries: []entry{{name: "compose.yaml", text: "services"}}},
		"someone/web":  {commit: "b1", message: "The page", entries: []entry{{name: "src/"}, {name: "src/index.html", text: "hello"}}},
		"someone/api":  {commit: "c1", message: "The server", entries: []entry{{name: "main.go", text: "package"}}},
	}}
	f.openHub(h, filepath.Join(t.TempDir(), "apps"))
	return f, h
}

func (f *fixture) openHub(h *hub, dir string) {
	f.t.Helper()
	f.open(dir)
	f.repository = func(s Source, keyFile string) repository { return hubAccess{h, s, keyFile} }
}

func with(extra ...Source) Config {
	c := shop
	c.Private, c.Extra = true, extra
	return c
}

var (
	web = Source{Repository: "someone/web", Branch: "main", Private: true, Folder: "web"}
	api = Source{Repository: "someone/api", Branch: "main", Private: true, Folder: "services/api"}
)

func TestSeveralRepositoriesAreOneVersion(t *testing.T) {
	f, h := setupHub(t)
	f.must(f.Save(t.Context(), "shop", with(web, api), nil))
	f.step()
	first := f.last(Ready, 1, 1)
	if got, want := contentOf(t, []byte(f.machine.input["code"])), []string{"compose.yaml services", "web/", "web/src/", "web/src/index.html hello", "services/", "services/api/", "services/api/main.go package"}; !slices.Equal(got, want) {
		t.Errorf("the project gets %q, want %q", got, want)
	}
	if first.Commit != "a1" || first.Message != "Start" || first.Commits != "a1 b1 c1" {
		t.Errorf("%+v", first)
	}
	if left, _ := filepath.Glob(filepath.Join(f.private("shop"), deploykey.CodePrefix+"*")); len(left) != 0 {
		t.Errorf("left on the VPS: %q", left)
	}
	f.step()
	if len(f.Get("shop").Deployments) != 1 {
		t.Error("deployed again without a push")
	}
	h.repos["someone/api"].commit, h.repos["someone/api"].message = "c2", "Faster"
	f.step()
	if d := f.last(Ready, 2, 2); d.Commit != "a1" || d.Message != "someone/api: Faster" {
		t.Errorf("a push to another repository: %+v", d)
	}
	h.repos["someone/shop"].commit, h.repos["someone/shop"].message = "a2", "More"
	f.step()
	if d := f.last(Ready, 3, 3); d.Commit != "a2" || d.Message != "More" {
		t.Errorf("a push to the main one: %+v", d)
	}
	log, _ := f.Log("shop", 3)
	for _, want := range []string{"Getting branch main of someone/web", "Commit c2: Faster"} {
		if !strings.Contains(log, want) {
			t.Errorf("%q is missing in the log:\n%s", want, log)
		}
	}

	// Another branch of another repository is another app.
	c := with(web, api)
	c.Extra[0].Branch = "next"
	f.must(f.Save(t.Context(), "shop", c, nil))
	f.step()
	f.last(Ready, 4, 4)
	// Without following, a push does nothing.
	c.Follow = false
	f.must(f.Save(t.Context(), "shop", c, nil))
	h.repos["someone/web"].commit = "b2"
	f.step()
	f.last(Ready, 4, 4)
	f.must(f.Deploy(t.Context(), "shop"))
	f.settle()
	if d := f.last(Ready, 5, 5); d.Message != "someone/web: The page" {
		t.Errorf("%+v", d)
	}
}

func TestErrorsNameTheirRepository(t *testing.T) {
	f, h := setupHub(t)
	f.must(f.Save(t.Context(), "shop", with(web), nil))
	h.repos["someone/web"].err = deploykey.ErrDenied
	f.look(t.Context(), "shop")
	if v := f.Get("shop"); !strings.HasPrefix(v.Error, "someone/web: GitHub does not let") || len(v.Deployments) != 0 {
		t.Errorf("%+v", v)
	}
	if err := f.Deploy(t.Context(), "shop"); !errors.Is(err, deploykey.ErrDenied) || !strings.HasPrefix(err.Error(), "someone/web: ") {
		t.Error(err)
	}
	h.repos["someone/web"].err = nil
	f.look(t.Context(), "shop")
	h.repos["someone/web"].entries = []entry{{name: "../compose.yaml"}}
	f.settle()
	if d := f.last(Failed, 1, 0); !strings.HasPrefix(d.Error, "someone/web: It has a file") {
		t.Error(d.Error)
	}
	f.didNot("code")
	h.repos["someone/web"].entries = []entry{{name: "large", text: strings.Repeat("x", 4096)}}
	defer func(real int64) { maxCode = real }(maxCode)
	maxCode = 4096
	f.must(f.Deploy(t.Context(), "shop"))
	f.settle()
	if d := f.last(Failed, 2, 0); d.Error != errTooLarge.Error() {
		t.Error(d.Error)
	}

	// Alone, there is nothing to tell apart.
	h.repos["someone/shop"].err = deploykey.ErrDenied
	f.must(f.Save(t.Context(), "shop", with(), nil))
	if err := f.Deploy(t.Context(), "shop"); err == nil || err.Error() != deploykey.ErrDenied.Error() {
		t.Error(err)
	}
	// A public one is looked at before anything is saved.
	public := web
	public.Private = false
	h.repos["someone/web"].err = deploykey.ErrNotPublic
	if err := f.Save(t.Context(), "shop", with(public), nil); !errors.Is(err, deploykey.ErrNotPublic) || len(f.Get("shop").Extra) != 0 {
		t.Errorf("%v, %+v", err, f.Get("shop"))
	}
}

// brokenStore cannot save.
type brokenStore struct{ *memory }

func (brokenStore) SetApps(any) error { return errors.New("no room") }

func TestEachRepositoryKeepsItsKey(t *testing.T) {
	f, h := setupHub(t)
	save := func(c Config) []string {
		t.Helper()
		f.must(f.Save(t.Context(), "shop", c, nil))
		f.must(f.Deploy(t.Context(), "shop"))
		v := f.Get("shop")
		keys := append([]string{v.Key}, v.ExtraKeys...)
		files := 0
		for i, s := range c.sources() {
			if s.Private {
				files++
				if keys[i] == "" || h.keys[s.Repository] != keys[i] {
					t.Errorf("%s is read with another key than the page shows", s.Repository)
				}
			} else if keys[i] != "" {
				t.Errorf("%s has a key", s.Repository)
			}
		}
		if found, _ := filepath.Glob(filepath.Join(f.private("shop"), "key*")); len(found) != files {
			t.Errorf("%d files of keys, want %d: %q", len(found), files, found)
		}
		return keys
	}
	first := save(with(web, api))
	if first[0] == first[1] || first[1] == first[2] {
		t.Error("GitHub does not accept one key for two repositories")
	}
	c := with(web, api)
	c.Extra[0].Branch, c.Extra[0].Folder, c.Port = "next", "page", 8000
	if got := save(c); !slices.Equal(got, first) {
		t.Error("a change of something else gave new keys")
	}
	if got := save(with(api, web)); !slices.Equal(got, []string{first[0], first[2], first[1]}) {
		t.Error("another order mixed up the keys")
	}
	// What is the main one and what is another one can change too.
	c = with(Source{Repository: "someone/shop", Branch: "main", Private: true, Folder: "shop"}, api)
	c.Repository = "someone/web"
	if got := save(c); !slices.Equal(got, []string{first[1], first[0], first[2]}) {
		t.Error("a change of places mixed up the keys")
	}

	// When it cannot be saved, all stays.
	before := f.Get("shop")
	f.Manager.store = brokenStore{f.store}
	if f.Save(t.Context(), "shop", with(), nil) == nil {
		t.Fatal("saved without room")
	}
	f.Manager.store = f.store
	if after := f.Get("shop"); after.Key != before.Key || !slices.Equal(after.ExtraKeys, before.ExtraKeys) {
		t.Error("the keys changed all the same")
	}
	save(c)

	if got := save(with(web)); !slices.Equal(got, first[:2]) {
		t.Error("the ones that stay lost their keys")
	}
	public := web
	public.Private = false
	hosts := filepath.Join(f.private("shop"), "key-someone+web.key.hosts") // for ssh
	f.must(os.WriteFile(hosts, nil, 0o600))
	f.must(f.Save(t.Context(), "shop", with(web), nil))
	if _, err := os.Stat(hosts); err != nil {
		t.Error("took away a file that ssh may be reading")
	}
	save(with(public))
	if again := save(with(web, api)); again[0] != first[0] || again[1] == first[1] || again[2] == first[2] {
		t.Error("a key came back after its repository was gone")
	}
}

func TestBackupOfSeveralRepositories(t *testing.T) {
	f, h := setupHub(t)
	f.must(f.Save(t.Context(), "shop", with(web, api), nil))
	before := f.Get("shop")
	saved, old := t.TempDir(), &memory{raw: f.store.raw}
	f.must(f.Export(saved))
	// A key that is missing in the backup is made anew, and the others stay.
	f.must(os.Remove(filepath.Join(saved, "shop", "key-someone+web.key")))
	f.store = &memory{}
	f.openHub(h, filepath.Join(t.TempDir(), "apps"))
	f.must(f.Restore(old, saved, func(string) bool { return false }))
	got := f.Get("shop")
	if got.Key != before.Key || len(got.ExtraKeys) != 2 || got.ExtraKeys[1] != before.ExtraKeys[1] || got.ExtraKeys[0] == "" || got.ExtraKeys[0] == before.ExtraKeys[0] {
		t.Errorf("%+v, want %+v", got, before)
	}
	f.must(f.Deploy(t.Context(), "shop"))
	if h.keys["someone/api"] != before.ExtraKeys[1] || h.keys["someone/web"] != got.ExtraKeys[0] {
		t.Error("the files of the keys are mixed up")
	}
}

// This is how 1.2.1 has stored an app.
func TestStoredAppWithOneRepository(t *testing.T) {
	f, h := setupHub(t)
	f.store.raw = []byte(`[{"repository":"someone/shop","branch":"main","private":true,"folder":".","kind":"auto","port":3000,"follow":true,"project":"shop","env":null,"key":"","seen":"a1","ask":false,"stale":false,"live":1,"last":1,
		"deployments":[{"number":1,"version":1,"state":"ready","commit":"a1","message":"Start","kind":"compose","folder":".","createdAt":1,"startedAt":1,"finishedAt":1,"error":"","kept":true,"waitedMs":null,"restarted":false}],"databases":null}]`)
	f.openHub(h, f.dir)
	key, err := deploykey.Open(filepath.Join(f.private("shop"), "key"))
	f.must(err)
	if v := f.Get("shop"); v.Extra == nil || v.ExtraKeys == nil {
		t.Error("the page gets null instead of a list")
	}
	f.step()
	f.last(Ready, 1, 1) // the update of the dashboard is no push
	f.must(f.Save(t.Context(), "shop", with(), nil))
	f.step()
	f.last(Ready, 1, 1)
	f.must(f.Save(t.Context(), "shop", with(web), nil))
	f.step()
	f.last(Ready, 2, 2)
	if h.keys["someone/shop"] != key.Public || f.Get("shop").Key != key.Public {
		t.Error("the app lost its key")
	}
	if v := f.Get("blog"); v.Extra == nil || v.ExtraKeys == nil {
		t.Error("the page gets null for a project without an app")
	}
}

func TestMergedCode(t *testing.T) {
	global := entry{kind: tar.TypeXGlobalHeader}
	for name, tc := range map[string]struct {
		main, extra []entry
		want        []string
		left        int
		err         string
	}{
		"what git makes": {
			[]entry{global, {name: "a/"}, {name: "a/x", text: "1"}, {name: "pax_global_header", text: "2"}},
			[]entry{global, {name: "x", text: "3"}, {name: "d/"}, {name: "d/link -> ../../../etc"}, {name: strings.Repeat("long/", 60) + "é", text: "4"}},
			[]string{"a/", "a/x 1", "pax_global_header 2", "a/", "a/web/", "a/web/x 3", "a/web/d/", "a/web/d/link -> ../../../etc", "a/web/" + strings.Repeat("long/", 60) + "é 4"}, 0, ""},
		"files where the other one goes":  {[]entry{{name: "a/"}, {name: "a/web/"}, {name: "a/web/old", text: "1"}, {name: "a/web/b/c", text: "1"}, {name: "a/webs", text: "2"}}, nil, []string{"a/", "a/webs 2", "a/", "a/web/"}, 2, ""},
		"a link where the other one goes": {[]entry{{name: "a/web -> /etc"}}, []entry{{name: "passwd", text: "1"}}, []string{"a/", "a/web/", "a/web/passwd 1"}, 1, ""},
		"a link on the way":               {[]entry{{name: "a -> /etc"}}, nil, nil, 0, "file or link a,"},
		"a file on the way":               {[]entry{{name: "a", text: "1"}}, nil, nil, 0, "file or link a,"},
		"outside":                         {nil, []entry{{name: "../x"}}, nil, 0, "not possible: ../x"},
		"outside, later":                  {nil, []entry{{name: "d/../../../x"}}, nil, 0, "not possible"},
		"outside, in the main one":        {[]entry{{name: "../x"}}, nil, nil, 0, "not possible"},
		"from the top":                    {nil, []entry{{name: "/etc/passwd"}}, nil, 0, "not possible"},
		"around the check of folders":     {[]entry{{name: "./a/web/x"}}, nil, nil, 0, "not possible"},
		"through a link of its own":       {nil, []entry{{name: "l -> ../.."}, {name: "l/x"}}, nil, 0, "behind a link: l/x"},
		"through a link of the main one":  {[]entry{{name: "l -> /etc"}, {name: "l/d/x"}}, nil, nil, 0, "behind a link"},
		"a hard link":                     {nil, []entry{{name: "l -> /etc/shadow", kind: tar.TypeLink}}, nil, 0, "no file, folder or link"},
		"a pipe":                          {nil, []entry{{name: "p", kind: tar.TypeFifo}}, nil, 0, "no file, folder or link"},
	} {
		var out bytes.Buffer
		extra := Source{Repository: "someone/web", Branch: "main", Private: true, Folder: "a/web"}
		m := newMerged(&out, []Source{extra})
		left, err := m.add(bytes.NewReader(tarOf(tc.main...)), with().sources()[0])
		if err == nil {
			_, err = m.add(bytes.NewReader(tarOf(tc.extra...)), extra)
		}
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err := errors.Join(err, m.out.Close()); err != nil || left != tc.left {
			t.Errorf("%s: %v, %d left out", name, err, left)
			continue
		}
		if got := contentOf(t, out.Bytes()); !slices.Equal(got, tc.want) {
			t.Errorf("%s:\n%q, want\n%q", name, got, tc.want)
		}
	}
	if _, err := newMerged(io.Discard, nil).add(strings.NewReader(strings.Repeat("no tar", 200)), api); err == nil {
		t.Error("accepted something else")
	}
}

func TestBadExtraRepositories(t *testing.T) {
	one := func(edit func(*Source)) []Source { s := web; edit(&s); return []Source{s, api} }
	in := func(folder string) []Source { return one(func(s *Source) { s.Folder = folder }) }
	many := []Source{}
	for i := range maxExtra + 1 {
		many = append(many, Source{Repository: fmt.Sprint("a/r", i), Branch: "main", Folder: fmt.Sprint("r", i)})
	}
	for name, extra := range map[string][]Source{
		"no repository":              one(func(s *Source) { s.Repository = "" }),
		"another server":             one(func(s *Source) { s.Repository = "https://evil.example/a" }),
		"an option as branch":        one(func(s *Source) { s.Branch = "--upload-pack=x" }),
		"no branch":                  one(func(s *Source) { s.Branch = "" }),
		"the main one":               one(func(s *Source) { s.Repository = "Someone/Shop" }),
		"one twice":                  one(func(s *Source) { s.Repository = "someone/API" }),
		"no folder":                  in(""),
		"the whole repository":       in("."),
		"a folder outside":           in("../x"),
		"an absolute folder":         in("/etc"),
		"a folder that is not clean": in("a//b"),
		"a slash at the end":         in("web/"),
		"a folder with a newline":    in("a\nb"),
		"the folder of git":          in("a/.Git"),
		"the same folder":            in("services/api"),
		"a folder in another":        in("services/api/web"),
		"a folder around another":    in("services"),
		"too many":                   many,
	} {
		if with(extra...).check() == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for _, extra := range [][]Source{nil, {}, {web, api}, in("services/api-2"), many[1:]} {
		if err := with(extra...).check(); err != nil {
			t.Error(err)
		}
	}
	if !with().equal(with([]Source{}...)) || with(web).equal(with(api)) || with(web).equal(shop) {
		t.Error("does not see what is the same")
	}
}

// What git itself writes has to go through too.
func TestCodeOfSeveralRepositoriesFromGit(t *testing.T) {
	f := setup(t)
	f.push(map[string]string{"src/main.go": "package main\n"})
	f.must(f.Save(t.Context(), "shop", with(web), nil))
	f.step()
	f.last(Ready, 1, 1)
	got, want := contentOf(t, []byte(f.builds.input["code"])), []string{"Dockerfile FROM scratch", "src/", "src/main.go package main", "web/", "web/Dockerfile FROM scratch", "web/src/", "web/src/main.go package main"}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestNamesHaveAnEnd(t *testing.T) {
	m := newMerged(io.Discard, nil)
	_, err := m.add(bytes.NewReader(tarOf(entry{name: strings.Repeat("a", maxName+1) + " -> b"})), Source{Folder: "."})
	if err == nil || !strings.Contains(err.Error(), "too long") || len(err.Error()) > 300 {
		t.Errorf("%.400v", err)
	}
}
