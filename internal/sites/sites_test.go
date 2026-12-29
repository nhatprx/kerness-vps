package sites

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/project"
	"vps-control/internal/unixtest"
)

type memory struct {
	mu     sync.Mutex
	raw    []byte
	refuse string // fails to save anything that contains this
}

func (m *memory) StaticSites(v any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetStaticSites(v any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, err := json.Marshal(v)
	if err != nil || m.refuse != "" && bytes.Contains(raw, []byte(m.refuse)) {
		return errors.Join(err, errors.New("the disk is full"))
	}
	m.raw = raw
	return nil
}

// fakeBuilder returns the code as the result, in the folder that is asked for.
type fakeBuilder struct {
	mu     sync.Mutex
	err    error
	script string
	block  chan struct{} // when set, builds last until they are stopped
}

func (f *fakeBuilder) CleanBuilds(context.Context) error { return nil }
func (f *fakeBuilder) Build(ctx context.Context, b project.Build) error {
	f.mu.Lock()
	err, block := f.err, f.block
	f.script = b.Script
	f.mu.Unlock()
	if block != nil {
		close(block)
		<-ctx.Done()
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	return b.Receive(b.Source)
}

type fixture struct {
	*Manager
	t       *testing.T
	repo    string
	store   *memory
	builder *fakeBuilder
	mu      sync.Mutex
	notices []string
}

func (f *fixture) git(args ...string) {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", f.repo, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (f *fixture) push(files map[string]string) {
	f.t.Helper()
	for name, text := range files {
		path := filepath.Join(f.repo, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
			f.t.Fatal(err)
		}
	}
	f.git("add", "-A")
	f.git("commit", "-q", "-m", "Change the page")
}

func setup(t *testing.T) *fixture {
	unixtest.Needs(t, "ulimit, for git")
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	f := &fixture{t: t, repo: t.TempDir(), store: &memory{}, builder: &fakeBuilder{}}
	f.git("init", "-q", "-b", "main")
	f.push(map[string]string{"index.html": "one", "docs/index.html": "docs", ".env": "SECRET=1", ".gitattributes": "docs export-ignore\n"})
	f.restart()
	return f
}

func (f *fixture) restart() {
	f.t.Helper()
	dir, public := filepath.Join(f.t.TempDir(), "private"), f.t.TempDir()
	if f.Manager != nil {
		dir, public = f.dir, f.public
	}
	m, err := New(f.store, f.builder, dir, public, func(message string, _ bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.notices = append(f.notices, message)
	})
	if err != nil {
		f.t.Fatal(err)
	}
	m.repository = func(Config) deploykey.Repository { return deploykey.Repository{Address: "file://" + f.repo} }
	f.Manager = m
	ended, cancel := context.WithCancel(f.t.Context())
	cancel()
	m.build(ended) // only what comes before the first build
}

func (f *fixture) step(name string) {
	f.checkSoon(name)
	f.look(f.t.Context(), name)
	for f.buildNext(f.t.Context()) {
	}
}

func (f *fixture) page(name, path string) (int, string) {
	w := httptest.NewRecorder()
	handler(f.folder(name)).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

func (f *fixture) expect(path, want string) {
	f.t.Helper()
	if _, got := f.page("blog", path); got != want {
		f.t.Errorf("%s shows %q, want %q", path, got, want)
	}
}

var blog = Config{Name: "blog", Repository: "someone/blog", Branch: "main", Output: "."}

func TestPlainSiteFromStartToEnd(t *testing.T) {
	f := setup(t)
	if err := f.Create(t.Context(), blog, nil); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.page("blog", "/"); code != 404 {
		t.Errorf("before the first deployment: %d", code)
	}
	f.step("blog")
	f.expect("/", "one")
	f.expect("/docs/", "docs") // although .gitattributes leaves it out of archives
	for _, hidden := range []string{"/.env", "/.gitattributes", "/live.json", "/../live.json", "/%2e%2e/live.json"} {
		if code, _ := f.page("blog", hidden); code != 404 {
			t.Errorf("%s = %d", hidden, code)
		}
	}
	f.step("blog")
	if s := f.List()[0]; len(s.Deployments) != 1 || s.Live != 1 || s.Deployments[0].Message != "Change the page" {
		t.Fatalf("without a push: %+v", s)
	}

	f.push(map[string]string{"index.html": "two"})
	f.step("blog")
	f.expect("/", "two")
	if err := f.GoTo("blog", 1); err != nil {
		t.Fatal(err)
	}
	f.step("blog")
	f.expect("/", "one") // stays until the next push
	if err := f.GoTo("blog", 7); err == nil {
		t.Error("went to a deployment that does not exist")
	}

	// No first page: visitors keep what they have.
	f.git("mv", "index.html", "home.html")
	f.push(nil)
	f.step("blog")
	f.expect("/", "one")
	if s := f.List()[0]; s.Live != 1 || s.Deployments[0].State != Failed || !strings.Contains(s.Deployments[0].Error, "index.html") {
		t.Errorf("after a failure: %+v", s)
	}
	if last := f.notices[len(f.notices)-1]; !strings.Contains(last, "deployment 3 failed") {
		t.Errorf("notices %q", f.notices)
	}

	c := blog
	c.Output = "docs"
	if err := f.Update(t.Context(), c, nil); err != nil {
		t.Fatal(err)
	}
	f.step("blog")
	f.expect("/", "docs")
	if text, err := f.Log("blog", 4); err != nil || !strings.Contains(text, "Done") {
		t.Errorf("log %q, %v", text, err)
	}

	if err := f.Delete(t.Context(), "blog"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{f.folder("blog"), f.private("blog")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left behind", path)
		}
	}
	for name, err := range map[string]error{"update": f.Update(t.Context(), blog, nil), "deploy": f.Deploy(t.Context(), "blog"), "delete": f.Delete(t.Context(), "blog"), "go to": f.GoTo("blog", 1)} {
		if !errors.Is(err, ErrMissing) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOldDeploymentsAreDeleted(t *testing.T) {
	f := setup(t)
	if err := f.Create(t.Context(), blog, nil); err != nil {
		t.Fatal(err)
	}
	f.step("blog")
	for range 2 {
		if err := f.Deploy(t.Context(), "blog"); err != nil {
			t.Fatal(err)
		}
		f.step("blog")
	}
	_ = f.GoTo("blog", 2)
	f.builder.err = errors.New("no")
	c := blog
	c.Command = "npm run build"
	if err := f.Update(t.Context(), c, nil); err != nil {
		t.Fatal(err)
	}
	for range 3 { // failures do not push out what works
		_ = f.Deploy(t.Context(), "blog")
		f.step("blog")
	}
	if s := f.List()[0]; s.Live != 2 || !s.Deployments[len(s.Deployments)-1].Kept {
		t.Fatalf("after failures: %+v", s)
	}
	f.builder.err = nil
	for range keptHistory + 3 {
		_ = f.Deploy(t.Context(), "blog")
		f.step("blog")
	}
	s := f.List()[0]
	folders, _ := os.ReadDir(f.folder("blog"))
	if len(folders) != keptDeployments+1 { // and live.json
		t.Errorf("%d entries on disk", len(folders))
	}
	logs, _ := os.ReadDir(f.private("blog"))
	if len(s.Deployments) != keptHistory || len(logs) != keptHistory {
		t.Errorf("%d deployments, %d logs", len(s.Deployments), len(logs))
	}
	f.expect("/", "one")
}

func TestSecretsStayInside(t *testing.T) {
	f := setup(t)
	secret, other := "it's a secret", "second\nlines-of-it"
	c := blog
	c.Command, c.Output = "npm run build", "dist"
	if err := f.Create(t.Context(), c, map[string]*string{"API_KEY": &secret, "OTHER": &other}); err != nil {
		t.Fatal(err)
	}
	f.step("blog")
	if !strings.Contains(f.builder.script, `export API_KEY='it'\''s a secret'`) || !strings.Contains(f.builder.script, "npm run build") {
		t.Errorf("script:\n%s", f.builder.script)
	}
	if raw, _ := json.Marshal(f.List()); strings.Contains(string(raw), "secret") || !strings.Contains(string(raw), "API_KEY") {
		t.Errorf("view %s", raw)
	}
	log, err := newBuildLog(filepath.Join(t.TempDir(), "log"), map[string]string{"A": secret, "B": other})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"\x1b[31mred\x1b[0m it's a ", "secret!\n10%\r20%\r\nand lines-of-it", " end\x00"} {
		fmt.Fprint(log, part)
	}
	log.Close()
	raw, _ := os.ReadFile(log.file.Name())
	if string(raw) != "red ***!\n20%\nand *** end\n" {
		t.Errorf("log %q", raw)
	}
	info, _ := os.Stat(log.file.Name())
	if !unixtest.HasMode(info, 0o600) {
		t.Errorf("log %v", info.Mode())
	}

	// A value that is not sent stays, and one that is left out goes.
	if err := f.Update(t.Context(), c, map[string]*string{"API_KEY": nil}); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.get("blog"); len(s.Env) != 1 || s.Env["API_KEY"] != secret {
		t.Errorf("variables %v", s.Env)
	}
	if err := f.Update(t.Context(), c, map[string]*string{"NEW": nil}); err == nil {
		t.Error("accepted a variable without a value")
	}
}

func TestLogIsLimited(t *testing.T) {
	log, err := newBuildLog(filepath.Join(t.TempDir(), "log"), nil)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("a", 1000) + "\n"
	for range 3 * maxLog / len(line) {
		_, _ = io.WriteString(log, line)
	}
	_, _ = log.Write(bytes.Repeat([]byte("b"), maxLog)) // a line that never ends
	log.Close()
	if info, _ := os.Stat(log.file.Name()); info.Size() > maxLog+100 {
		t.Errorf("%d bytes", info.Size())
	}
}

func TestLogKeepsLinesOfTwoWritersApart(t *testing.T) {
	log, err := newBuildLog(filepath.Join(t.TempDir(), "log"), nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := strings.Repeat("a", 40)+"\n", strings.Repeat("b", 40)+"\n"
	var both sync.WaitGroup
	for _, line := range []string{a, b} {
		both.Go(func() {
			for range 100 {
				_, _ = io.WriteString(log, strings.Repeat(line, 100))
			}
		})
	}
	both.Wait()
	log.Close()
	raw, _ := os.ReadFile(log.file.Name())
	if text := string(raw); strings.Count(text, a) != 10000 || strings.Count(text, b) != 10000 || len(text) != 20000*len(a) {
		t.Errorf("%d and %d whole lines in %d bytes", strings.Count(text, a), strings.Count(text, b), len(text))
	}
}

func TestPrivateRepositoryHasItsOwnKey(t *testing.T) {
	f := setup(t)
	c := blog
	c.Private = true
	if err := f.Create(t.Context(), c, nil); err != nil {
		t.Fatal(err)
	}
	first := f.List()[0].Key
	info, err := os.Stat(f.keyFile("blog"))
	if err != nil || !unixtest.HasMode(info, 0o600) || !strings.HasPrefix(first, "ssh-ed25519 ") {
		t.Errorf("key %q, %v, %v", first, info, err)
	}
	if out, err := exec.Command("ssh-keygen", "-y", "-f", f.keyFile("blog")).Output(); err != nil || strings.TrimSpace(string(out)) != first {
		t.Errorf("OpenSSH reads %q, %v", out, err)
	}
	c.Repository = "someone/other"
	f.store.refuse = c.Repository
	if err := f.Update(t.Context(), c, nil); err == nil {
		t.Error("no word about the failure")
	}
	if key, err := deploykey.Open(f.keyFile("blog")); err != nil || key.Public != first || f.List()[0].Key != first {
		t.Errorf("the key changed although the site did not: %v", err)
	}
	f.store.refuse = ""
	if err := f.Update(t.Context(), c, nil); err != nil || f.List()[0].Key == first {
		t.Errorf("the key stayed the same for another repository: %v", err)
	}
	if key, err := deploykey.Open(f.keyFile("blog")); err != nil || key.Public != f.List()[0].Key {
		t.Errorf("the page shows another key than the one in use: %v", err)
	}
	c.Private = false
	if err := f.Update(t.Context(), c, nil); err != nil || f.List()[0].Key != "" {
		t.Errorf("the key stayed: %v", err)
	}
	if _, err := os.Stat(f.keyFile("blog")); err == nil {
		t.Error("the key file stayed")
	}
	if a, b := f.atGitHub(Config{Repository: "a/b"}), f.atGitHub(Config{Name: "blog", Repository: "a/b", Private: true}); a != (deploykey.Repository{Address: "https://github.com/a/b.git"}) || b.Address != "ssh://git@github.com/a/b.git" || b.KeyFile != f.keyFile("blog") {
		t.Errorf("%s, %s", a, b)
	}
}

func TestRefusals(t *testing.T) {
	f := setup(t)
	bad := map[string]func(*Config){
		"no name": func(c *Config) { c.Name = "" }, "path as name": func(c *Config) { c.Name = "../x" }, "capital": func(c *Config) { c.Name = "Blog" },
		"address": func(c *Config) { c.Repository = "https://evil.example/a/b" }, "option": func(c *Config) { c.Repository = "--upload-pack=x/y" },
		"ssh address": func(c *Config) { c.Repository = "git@evil.example:a/b" }, "line": func(c *Config) { c.Repository = "a/b\n" },
		"dots": func(c *Config) { c.Repository = "a/.." }, "deep": func(c *Config) { c.Repository = "a/b/c" }, "quote": func(c *Config) { c.Repository = "a/b'" },
		"branch option": func(c *Config) { c.Branch = "-x" }, "branch range": func(c *Config) { c.Branch = "a..b" }, "branch line": func(c *Config) { c.Branch = "a\nb" },
		"missing branch": func(c *Config) { c.Branch = "none" },
		"two lines":      func(c *Config) { c.Command = "a\nb" },
		"no output":      func(c *Config) { c.Output = "" }, "outside": func(c *Config) { c.Output = "../x" }, "absolute": func(c *Config) { c.Output = "/etc" },
		"hidden outside": func(c *Config) { c.Output = "a/../../x" }, "tree": func(c *Config) { c.Output = "a:b" },
	}
	for name, change := range bad {
		c := blog
		change(&c)
		var input project.InputError
		if err := f.Create(t.Context(), c, nil); !errors.As(err, &input) {
			t.Errorf("%s: %v", name, err)
		}
	}
	value := "x"
	for _, name := range []string{"", "1A", "A-B", "A=B", "A;rm"} {
		if err := f.Create(t.Context(), blog, map[string]*string{name: &value}); err == nil {
			t.Errorf("accepted the variable %q", name)
		}
	}
	if len(f.List()) != 0 {
		t.Errorf("sites %+v", f.List())
	}
	if err := errors.Join(f.Create(t.Context(), blog, nil), f.Create(t.Context(), blog, nil)); !errors.Is(err, errTaken) {
		t.Errorf("twice: %v", err)
	}
}

func TestRestartDuringABuild(t *testing.T) {
	f := setup(t)
	c := blog
	c.Command = "npm run build"
	if err := f.Create(t.Context(), c, nil); err != nil {
		t.Fatal(err)
	}
	interrupt := func() {
		f.builder.block = make(chan struct{})
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { defer close(ended); f.buildNext(ctx) }()
		<-f.builder.block
		cancel()
		<-ended
		f.builder.block = nil
		f.restart()
	}
	f.look(t.Context(), "blog")
	interrupt()
	if d := f.List()[0].Deployments[0]; d.State != Waiting {
		t.Errorf("after the first time: %+v", d)
	}
	interrupt()
	if d := f.List()[0].Deployments[0]; d.State != Failed {
		t.Errorf("after the second time: %+v", d)
	}
	if err := f.Deploy(t.Context(), "blog"); err != nil {
		t.Fatal(err)
	}
	f.step("blog")
	f.expect("/", "one")

	// The power goes out when the new files are ready, but not yet known as live.
	make := func(folder string) {
		if err := errors.Join(os.MkdirAll(folder, 0o750), os.WriteFile(filepath.Join(folder, "part"), []byte("x"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	_ = f.Deploy(t.Context(), "blog")
	interrupt()
	make(filepath.Join(f.private("blog"), "code-123"))
	make(f.files("blog", 3))
	make(f.files("blog", 3) + ".new")
	if err := f.point(site{Config: c, Live: 3}); err != nil {
		t.Fatal(err)
	}
	f.restart()
	f.expect("/", "one")
	for _, path := range []string{filepath.Join(f.private("blog"), "code-123"), f.files("blog", 3), f.files("blog", 3) + ".new"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left behind", path)
		}
	}
	f.builder.err = errors.New("no")
	f.step("blog")
	f.expect("/", "one")
}

func TestNothingGoesLiveThatIsNotSaved(t *testing.T) {
	f := setup(t)
	if err := f.Create(t.Context(), blog, nil); err != nil {
		t.Fatal(err)
	}
	for range keptDeployments {
		_ = f.Deploy(t.Context(), "blog")
		f.step("blog")
	}
	f.push(map[string]string{"index.html": "two"})
	f.store.refuse = `"live":6`
	f.step("blog")
	f.expect("/", "one")
	if s := f.List()[0]; s.Live != 5 || s.Deployments[0].State != Failed || !strings.Contains(s.Deployments[0].Error, "disk is full") {
		t.Errorf("live %d, newest %+v", s.Live, s.Deployments[0])
	}
	if _, err := os.Stat(f.files("blog", 1)); err != nil {
		t.Errorf("the oldest files are gone: %v", err)
	}
	if _, err := os.Stat(f.files("blog", 6)); err == nil {
		t.Error("the files that nobody can use are still there")
	}
	f.restart()
	f.expect("/", "one")
	if d := f.List()[0].Deployments[0]; d.State != Failed {
		t.Errorf("after a restart: %+v", d)
	}

	f.store.refuse = `"live":1`
	if err := f.GoTo("blog", 1); err == nil {
		t.Error("no word about the failure")
	}
	if raw, _ := os.ReadFile(filepath.Join(f.folder("blog"), liveFile)); !strings.Contains(string(raw), ":5") {
		t.Errorf("visitors get %s", raw)
	}

	// The other way round: visitors cannot be led to the new files.
	f.store.refuse = `"live":5` // and going back cannot be saved either
	if err := os.Mkdir(filepath.Join(f.folder("blog"), liveFile+".new"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := f.GoTo("blog", 1); err == nil || f.List()[0].Live != 5 {
		t.Errorf("%v, live %d", err, f.List()[0].Live)
	}
	f.store.refuse = ""
	f.restart() // takes the obstacle away
	if err := f.GoTo("blog", 1); err != nil || f.List()[0].Live != 1 {
		t.Errorf("%v, live %d", err, f.List()[0].Live)
	}
}

func TestDeletionStopsTheBuild(t *testing.T) {
	f := setup(t)
	c := blog
	c.Command = "npm run build"
	if err := f.Create(t.Context(), c, nil); err != nil {
		t.Fatal(err)
	}
	f.look(t.Context(), "blog")
	f.builder.block = make(chan struct{})
	ended := make(chan struct{})
	go func() { defer close(ended); f.buildNext(t.Context()) }()
	<-f.builder.block
	if err := f.Delete(t.Context(), "blog"); err != nil {
		t.Fatal(err)
	}
	<-ended
	if _, err := os.Stat(f.private("blog")); err == nil || len(f.List()) != 0 {
		t.Error("something is left")
	}
}

func TestFailedChecksSlowDownAndAreReportedOnce(t *testing.T) {
	f := setup(t)
	if err := f.Create(t.Context(), blog, nil); err != nil {
		t.Fatal(err)
	}
	works := f.repository
	f.repository = func(Config) deploykey.Repository { return deploykey.Repository{Address: "file:///nowhere"} }
	for i := range 8 {
		f.checkSoon("blog")
		f.look(t.Context(), "blog")
		pause := time.Until(f.checks["blog"].next)
		if want := checkEvery << min(i+1, maxDoublings); pause > want || pause < want-10*time.Second {
			t.Errorf("pause %d is %v", i, pause)
		}
	}
	if len(f.notices) != 1 || f.List()[0].Error == "" {
		t.Errorf("notices %q", f.notices)
	}
	f.repository = works
	f.step("blog")
	if len(f.notices) != 3 || f.List()[0].Error != "" { // it works again, and it is live
		t.Errorf("notices %q", f.notices)
	}
}

func archive(t *testing.T, headers ...tar.Header) io.Reader {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, h := range headers {
		body := "body"
		if h.Typeflag != tar.TypeReg {
			body = ""
		}
		h.Size, h.Mode = int64(len(body)), 0o777
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, body)
	}
	w.Close()
	return &b
}

func TestUnpackTakesOnlyOrdinaryFiles(t *testing.T) {
	unixtest.Needs(t, "modes of files")
	target := filepath.Join(t.TempDir(), "x")
	file := func(name string) tar.Header { return tar.Header{Name: name, Typeflag: tar.TypeReg} }
	link := func(name, to string, kind byte) tar.Header {
		return tar.Header{Name: name, Linkname: to, Typeflag: kind}
	}
	var log bytes.Buffer
	err := unpack(archive(t, file("./index.html"), link("passwd", "/etc/passwd", tar.TypeSymlink), link("up", "../../..", tar.TypeSymlink), link("hard", "/etc/passwd", tar.TypeLink),
		link("pipe", "", tar.TypeFifo), link("disk", "", tar.TypeBlock), file(".env"), file("a/.git/config"), file(".well-known/security.txt"), file("up/a.txt")), target, &log)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	_ = filepath.WalkDir(filepath.Join(target, filesFolder), func(path string, d os.DirEntry, err error) error {
		if !d.IsDir() {
			info, _ := d.Info()
			if !info.Mode().IsRegular() || info.Mode().Perm()&0o137 != 0 {
				t.Errorf("%s is %v", path, info.Mode())
			}
			rel, _ := filepath.Rel(filepath.Join(target, filesFolder), path)
			found = append(found, rel)
		}
		return err
	})
	if got := strings.Join(found, " "); got != ".well-known/security.txt index.html up/a.txt" {
		t.Errorf("found %s", got)
	}
	if strings.Count(log.String(), "Left out") != 5 {
		t.Errorf("log %s", log.String())
	}
	for name, headers := range map[string][]tar.Header{
		"up": {file("../evil")}, "deep up": {file("a/../../evil")}, "absolute": {file("/tmp/evil")}, "backslash": {file(`a\..\b`)}, "line": {file("a\nb")},
		"twice": {file("a"), file("a")}, "file as folder": {file("a"), file("a/b")}, "long": {file(strings.Repeat("a/", 300) + "b")},
	} {
		dir := t.TempDir()
		if err := unpack(archive(t, headers...), filepath.Join(dir, "in", "x"), io.Discard); err == nil {
			t.Errorf("%s was accepted", name)
		}
		if left, _ := os.ReadDir(dir); len(left) != 1 {
			t.Errorf("%s wrote outside: %v", name, left)
		}
	}
}

func TestUnpackHasLimits(t *testing.T) {
	endless := func(size int64, count int) io.Reader {
		r, w := io.Pipe()
		go func() {
			out := tar.NewWriter(w)
			var err error
			for i := 0; i < count && err == nil; i++ {
				err = out.WriteHeader(&tar.Header{Name: fmt.Sprintf("%d/%d", i/1000, i), Typeflag: tar.TypeReg, Size: size})
				if err == nil {
					_, err = io.CopyN(out, zeros{}, size)
				}
			}
			w.CloseWithError(errors.Join(err, out.Close()))
		}()
		t.Cleanup(func() { r.Close() })
		return r
	}
	if err := unpack(endless(1<<40, 1), filepath.Join(t.TempDir(), "x"), io.Discard); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("size: %v", err)
	}
	if err := unpack(endless(0, maxFiles+1), filepath.Join(t.TempDir(), "x"), io.Discard); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Errorf("count: %v", err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

func TestServing(t *testing.T) {
	folder := t.TempDir()
	long := strings.Repeat("a long text ", 500)
	put := func(names ...string) {
		var headers bytes.Buffer
		w := tar.NewWriter(&headers)
		for _, name := range names {
			body := name + "\n" + long
			_ = w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Size: int64(len(body))})
			_, _ = io.WriteString(w, body)
		}
		w.Close()
		if err := unpack(&headers, filepath.Join(folder, "1"), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	put("index.html", "about.html", "docs.html", "docs/index.html", "guide/index.html", "assets/index-B7f_x2Qa.js", "assets/holidays.jpg", "data.weird", "a b.txt")
	point := func(isSinglePage bool) {
		raw, _ := json.Marshal(live{1, isSinglePage})
		_ = os.WriteFile(filepath.Join(folder, liveFile), raw, 0o600)
	}
	point(false)
	get := func(path string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		handler(folder).ServeHTTP(w, r)
		return w
	}
	const forever, always = "public, max-age=31536000, immutable", "public, max-age=0, must-revalidate"
	for _, tc := range []struct {
		path        string
		status      int
		shows, kind string
		caching     string
	}{
		{"/", 200, "index.html", "text/html; charset=utf-8", always},
		{"/about", 200, "about.html", "text/html; charset=utf-8", always},
		{"/about.html", 200, "about.html", "text/html; charset=utf-8", always},
		{"/docs/", 200, "docs/index.html", "text/html; charset=utf-8", always},
		{"/docs", 200, "docs.html", "text/html; charset=utf-8", always},
		{"/about/", 200, "about.html", "text/html; charset=utf-8", always},
		{"/guide?a=b", 301, "", "", ""},
		{"/assets/index-B7f_x2Qa.js", 200, "assets/index-B7f_x2Qa.js", "text/javascript; charset=utf-8", forever},
		{"/assets/holidays.jpg", 200, "assets/holidays.jpg", "image/jpeg", always},
		{"/data.weird", 200, "data.weird", "application/octet-stream", always},
		{"/a%20b.txt", 200, "a b.txt", "text/plain; charset=utf-8", always},
		{"/shop", 404, "", "", ""}, {"/assets", 404, "", "", ""}, {"/..%5c1", 404, "", "", ""}, {"/%00", 404, "", "", ""},
	} {
		w := get(tc.path)
		first, _, _ := strings.Cut(w.Body.String(), "\n")
		if w.Code != tc.status || tc.status == 200 && (first != tc.shows || w.Header().Get("Content-Type") != tc.kind || w.Header().Get("Cache-Control") != tc.caching) {
			t.Errorf("%s = %d %q %v", tc.path, w.Code, first, w.Header())
		}
	}
	if to := get("/guide?a=b").Header().Get("Location"); to != "/guide/?a=b" {
		t.Errorf("redirect to %q", to)
	}
	if to := get("//guide").Header().Get("Location"); to != "/guide/" {
		t.Errorf("redirect to %q", to)
	}

	w := get("/", "Accept-Encoding", "br, gzip")
	z, err := gzip.NewReader(w.Body)
	if err != nil || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("%v, %v", err, w.Header())
	}
	if text, _ := io.ReadAll(z); string(text) != "index.html\n"+long {
		t.Errorf("compressed: %.20q", text)
	}
	if w := get("/", "Accept-Encoding", "gzip;q=0"); w.Header().Get("Content-Encoding") != "" {
		t.Error("compressed for somebody who does not want that")
	}
	if again := get("/", "Accept-Encoding", "gzip", "If-None-Match", w.Header().Get("ETag")); again.Code != 304 {
		t.Errorf("not changed = %d", again.Code)
	}
	if plain := get("/").Header().Get("ETag"); plain == w.Header().Get("ETag") {
		t.Error("two versions with one ETag")
	}
	if w := get("/data.weird", "Range", "bytes=0-3"); w.Code != 206 || w.Body.String() != "data" {
		t.Errorf("range = %d %.10q", w.Code, w.Body)
	}
	if w := httptest.NewRecorder(); true {
		handler(folder).ServeHTTP(w, httptest.NewRequest("POST", "/", nil))
		if w.Code != 405 {
			t.Errorf("POST = %d", w.Code)
		}
	}

	point(true)
	if w := get("/user/7"); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "index.html") {
		t.Errorf("single page = %d", w.Code)
	}
	if w := get("/assets/gone-B7f_x2Qa.js", "Accept", "*/*"); w.Code != 404 {
		t.Errorf("a missing script = %d", w.Code)
	}
	point(false)
	if err := os.WriteFile(filepath.Join(folder, "1", filesFolder, "404.html"), []byte("my own page"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := get("/nowhere"); w.Code != 404 || w.Body.String() != "my own page" {
		t.Errorf("404 page = %d %q", w.Code, w.Body)
	}
}

func TestCaching(t *testing.T) {
	for name, forever := range map[string]bool{
		"/assets/index-B7f_x2Qa.js": true, "/en/assets/index-D4f-_x9Z.css": true, "/_astro/hoisted.B7f.js": true, "/static/js/main.3f9a1c02.js": true, "/static/js/2.3f9a1c02.chunk.js": true,
		"/index.html": false, "/index-B7f_x2Qa.js": false, "/assets/main-overview.css": false, "/assets/photo-20260101.jpg": false, "/assets/Overview.png": false,
		"/report.20260101.pdf": false, "/x/_astro/a.js": false, "/assets/hero-iPhone15.png": false, "/assets/hero-15iPhone.jpg": false, "/assets/player-Version2.js": false,
	} {
		if got := strings.Contains(caching(name), "immutable"); got != forever {
			t.Errorf("%s is kept for ever: %v", name, got)
		}
	}
}

func TestServerFollowsTheFolders(t *testing.T) {
	public := t.TempDir()
	sockets, err := os.MkdirTemp("", "s") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockets)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error)
	go func() { ended <- Serve(ctx, public, sockets) }()
	socket := filepath.Join(sockets, "blog.sock")
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) { return net.Dial("unix", socket) }}}
	wait := func(want bool) {
		t.Helper()
		for range 50 {
			res, err := client.Get("http://x/")
			if err == nil {
				res.Body.Close()
			}
			if (err == nil) == want {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("never became %v", want)
	}
	_ = os.Mkdir(filepath.Join(public, "blog"), 0o750)
	wait(true)
	if info, err := os.Stat(socket); err != nil || !unixtest.HasMode(info, 0o660) {
		t.Errorf("%v, %v", info, err)
	}
	_ = os.Remove(filepath.Join(public, "blog"))
	wait(false)
	cancel()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}
