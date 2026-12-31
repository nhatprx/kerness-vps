package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/github"
	"vps-control/internal/project"
	"vps-control/internal/unixtest"
)

func TestRailpack(t *testing.T) {
	f := setup(t)
	f.use(Railpack)
	c := shop
	c.StartCommand, c.Version = "node it's.js", "22"
	f.must(f.Save(t.Context(), "shop", c, nil))
	f.step()
	if d := f.last(Ready, 1, 1); d.Kind != Railpack {
		t.Errorf("%+v", d)
	}
	if got, want := f.builds.did(), []string{"code .", "railpack vps-app:1 . 22", "save vps-app:1", "tidy 4"}; !slices.Equal(got, want) {
		t.Errorf("built with %q, want %q", got, want)
	}
	if got := f.builds.input["railpack"]; got != "RAILPACK_START_CMD\n"+`export RAILPACK_START_CMD='node it'\''s.js'`+"\n" {
		t.Errorf("the variables are %s", got)
	}
	// The same as with a Dockerfile, and "docker" also for a dashboard of before that comes back after an update.
	f.didInOrder("load vps-app:1", "start 1", "live docker 1 1 3000")
	if log, _ := f.Log("shop", 1); !strings.Contains(log, "Found Express 5") {
		t.Errorf("the log: %s", log)
	}

	// A command that changes is a new build, and a file in the repository goes first.
	c.StartCommand = ""
	f.must(f.Save(t.Context(), "shop", c, nil))
	f.step()
	f.last(Ready, 2, 2)
	f.use(Docker)
	f.step()
	if d := f.last(Ready, 3, 3); d.Kind != Docker {
		t.Errorf("%+v", d)
	}
	// Unless the person wants it otherwise.
	c.Kind = Railpack
	f.must(f.Save(t.Context(), "shop", c, nil))
	f.step()
	if d := f.last(Ready, 4, 4); d.Kind != Railpack {
		t.Errorf("%+v", d)
	}
	c.Kind = Compose
	f.must(f.Save(t.Context(), "shop", c, nil))
	f.step()
	if d := f.last(Failed, 5, 4); !strings.Contains(d.Error, "no compose.yaml") {
		t.Error(d.Error)
	}
}

func TestBuildWaitsForItsTurn(t *testing.T) {
	f := setup(t)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.look(t.Context(), "shop")
	f.builds.turn <- struct{}{}
	fetches := project.NewTurns(1)
	f.work(t.Context(), "shop", fetches)
	says := func(want string) {
		t.Helper()
		for range 1000 {
			if log, _ := f.Log("shop", 1); strings.Contains(log, want) {
				return
			}
			select {
			case <-t.Context().Done():
			case <-time.After(10 * time.Millisecond):
			}
		}
		log, _ := f.Log("shop", 1)
		t.Fatalf("the log does not say %q:\n%s", want, log)
	}
	says("waits for its turn")
	free, err := fetches.Take(t.Context(), "somebody else", func() { t.Error("nobody else gets code while this one waits") })
	f.must(err)
	free()
	f.push(map[string]string{"index.html": "newer"})
	<-f.builds.turn
	f.settle()
	f.last(Ready, 1, 1)
	if log, _ := f.Log("shop", 1); strings.Count(log, "Getting branch") != 2 {
		t.Errorf("does not have the code of now:\n%s", log)
	}
	if len(f.builds.turn) > 0 {
		t.Error("keeps its turn")
	}

	// A Compose app with nothing to build does not wait for others.
	f.use(Compose)
	f.machine.model = `{"services":{"web":{"image":"nginx","ports":[{"published":"3000"}]}}}`
	f.builds.did()
	f.builds.turn <- struct{}{}
	f.step()
	f.last(Ready, 2, 2)
	if did := f.builds.did(); len(did) > 0 {
		t.Errorf("built %q", did)
	}
}

func TestCarry(t *testing.T) {
	real := maxImages
	t.Cleanup(func() { maxImages = real })
	maxImages = 1000
	run := func(save, load func(in io.Reader, out io.Writer) error) error {
		on := func(work func(io.Reader, io.Writer) error) steps {
			return steps{builds{func(_ context.Context, in io.Reader, out, _ io.Writer, _ ...string) error { return work(in, out) }}, "", io.Discard, ""}
		}
		return carry(t.Context(), on(save), on(load), []string{"vps-app:1"})
	}
	write := func(size int, end error) func(io.Reader, io.Writer) error {
		return func(_ io.Reader, out io.Writer) error {
			for range size {
				if _, err := out.Write([]byte("x")); err != nil {
					return exit(1) // as a program does that nobody listens to
				}
			}
			return end
		}
	}
	read := func(in io.Reader, _ io.Writer) error {
		if _, err := io.ReadAll(in); err != nil {
			return exit(88)
		}
		return nil
	}
	if err := run(write(1000, nil), read); err != nil {
		t.Error(err)
	}
	if err := run(write(1001, nil), read); !errors.Is(err, errImages) {
		t.Errorf("too large: %v", err)
	}
	if err := run(write(10, exit(1)), read); err == nil {
		t.Error("half of an image is enough")
	}
	if err := run(write(1000, nil), func(io.Reader, io.Writer) error { return exit(88) }); err == nil || err.Error() != exits[88] {
		t.Errorf("a full disk: %v", err)
	}
}

func TestShellVariables(t *testing.T) {
	unixtest.Needs(t, "sh")
	env := map[string]string{"A": "it's $HOME `x`\nsecond \\n", "EMPTY": "", "PATH": "/evil", "LD_PRELOAD": "x", "NEXT_PUBLIC_A": "b"}
	names, variables, _ := strings.Cut(shellVariables(env), "\n")
	out, err := exec.Command("sh", "-c", variables+`printf '%s|%s' "$A" "`+names+`"`).Output()
	if want := env["A"] + "|A NEXT_PUBLIC_A"; err != nil || string(out) != want {
		t.Errorf("%q, want %q, %v", out, want, err)
	}
}

// An app can call its variables as image.sh calls its own.
func TestVariablesWithTheNamesOfTheScript(t *testing.T) {
	unixtest.Needs(t, "sh")
	top := t.TempDir()
	write := func(name, text string) {
		path := filepath.Join(top, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	write("code/web/Dockerfile", "FROM scratch\nARG version\nARG image\n")
	write("frontend", "the-frontend")
	// They say with what they run. The one that makes the plan fails the first time, as without a network.
	write("bin/docker", "#!/bin/sh\necho \"docker $*\"\nenv\n")
	write("bin/railpack", "#!/bin/sh\necho x >>"+top+"/plans\n[ \"$(wc -l <"+top+"/plans)\" -gt 1 ] || exit 75\necho \"railpack $*\"\nenv\n")
	write("bin/sleep", "#!/bin/sh\n")
	write("bin/jq", "#!/bin/sh\necho php\n")
	script := strings.NewReplacer("/build/code", top+"/code", "/etc/railpack-frontend", top+"/frontend").Replace(imageScript)
	env := map[string]string{"RAILPACK_PACKAGES": "jq"}
	for name := range strings.FieldsSeq("asked code command image language more name names out sum tries values version") {
		env[name] = "of the app; echo " + name
	}
	for step, options := range map[string][]string{
		"docker":   {"vps-app:7", "web"},
		"railpack": {"vps-app:7", "web", "8.4"},
	} {
		cmd := exec.Command("sh", append([]string{"-c", script, "sh", step}, options...)...)
		cmd.Stdin, cmd.Env = strings.NewReader(shellVariables(env)), []string{"PATH=" + top + "/bin:" + os.Getenv("PATH"), "TMPDIR=" + top}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", step, err, out)
		}
		want := []string{"docker buildx build --load -t vps-app:7 "}
		for name, value := range env {
			if name != "RAILPACK_PACKAGES" {
				want = append(want, name+"="+value+"\n")
			}
		}
		if step == "railpack" {
			want = append(want, "RAILPACK_PACKAGES=jq php@8.4\n", "--secret id=version,env=version ")
		} else {
			want = append(want, " --build-arg image --build-arg version .\n")
		}
		for _, part := range want {
			if !strings.Contains(string(out), part) {
				t.Errorf("%s: no %q in\n%s", step, part, out)
			}
		}
	}
}

func TestDetect(t *testing.T) {
	f := setup(t)
	f.git("rm", "-q", "Dockerfile")
	f.push(map[string]string{"web/package.json": `{"scripts":{"build":"astro build"},"dependencies":{"astro":"5"}}`, "web/.env.example": "API_KEY=secret"})
	s := Source{Repository: "someone/shop", Branch: "main", Folder: "web"}
	got, err := f.Detect(t.Context(), "lan", "", s)
	if err != nil || got.Kind != "static" || got.Output != "web/dist" || !slices.Equal(got.Variables, []string{"API_KEY"}) {
		t.Errorf("%+v, %v", got, err)
	}
	if left := f.leftovers(); len(left) > 0 {
		t.Errorf("left %q", left)
	}
	for name, edit := range map[string]func(*Source){
		"no such folder":      func(s *Source) { s.Folder = "api" },
		"no such branch":      func(s *Source) { s.Branch = "none" },
		"a folder outside":    func(s *Source) { s.Folder = "../x" },
		"an option":           func(s *Source) { s.Branch = "--x" },
		"private, but no key": func(s *Source) { s.Private = true },
	} {
		other := s
		edit(&other)
		if _, err := f.Detect(t.Context(), "lan", "shop", other); !errors.As(err, new(project.InputError)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	private := shop
	private.Private = true
	f.must(f.Save(t.Context(), "shop", private, nil))
	s.Private = true
	if _, err := f.Detect(t.Context(), "lan", "shop", s); err != nil {
		t.Errorf("with the key of the project: %v", err)
	}
	s.Repository = "someone/else"
	if _, err := f.Detect(t.Context(), "lan", "shop", s); !errors.Is(err, errNoKey) {
		t.Errorf("another private one: %v", err)
	}
}

// Only the account of the person who asks counts, not that of somebody who has chosen the repository before.
func TestDetectThroughTheGitHubApp(t *testing.T) {
	f := setup(t)
	s := Source{Repository: "someone/shop", Branch: "main", Folder: ".", Via: github.Via}
	if _, err := f.Detect(t.Context(), "m-minh", "", s); !errors.As(err, new(project.InputError)) {
		t.Errorf("without a GitHub App: %v", err)
	}
	f.atGitHub()
	if got, err := f.Detect(t.Context(), "m-minh", "", s); err != nil || got.Kind != "docker" {
		t.Errorf("%+v, %v", got, err)
	}
	if _, err := f.Detect(t.Context(), "m-lan", "", s); !errors.As(err, new(project.InputError)) {
		t.Errorf("somebody without the account: %v", err)
	}
	s.Branch = "none"
	if _, err := f.Detect(t.Context(), "m-minh", "", s); !errors.As(err, new(project.InputError)) {
		t.Errorf("no such branch: %v", err)
	}
	if left := f.leftovers(); len(left) > 0 {
		t.Errorf("left %q", left)
	}
}

func TestLooksAreLimited(t *testing.T) {
	var l looks
	for i := range looksInAWhile {
		end, err := l.begin("lan")
		if err != nil {
			t.Fatal(i, err)
		}
		end()
	}
	if _, err := l.begin("lan"); !errors.Is(err, errManyLooks) {
		t.Errorf("one more: %v", err)
	}
	for i := range looksAtOnce {
		if _, err := l.begin(fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.begin("minh"); !errors.Is(err, errBusyLooks) {
		t.Errorf("too many at once: %v", err)
	}
}

// Data of 1.3.0 knows nothing of all this.
func TestOldAppsStayAsTheyAre(t *testing.T) {
	f := setup(t)
	f.store.raw = []byte(`[{"repository":"someone/shop","branch":"main","private":false,"folder":".","kind":"docker","port":3000,"follow":true,"extra":null,"project":"shop","env":{},"key":"","extraKeys":[""],"seen":"","live":1,"last":1,
		"deployments":[{"number":1,"version":1,"state":"ready","kind":"docker","folder":".","kept":true}],"databases":null}]`)
	f.machine.live = "docker 1 2 3000"
	f.open(f.dir)
	f.must(f.GoTo(t.Context(), "shop", 1))
	f.settle()
	f.last(Ready, 1, 1)
	f.didInOrder("start 1", "live docker 1 1 3000", "stop vps-app-2 10")
	f.step()
	f.last(Ready, 3, 3)
}

// Whoever is root in a project can make every step there last for ever.
func TestSlowProjectKeepsNobodyWaiting(t *testing.T) {
	f := setup(t)
	f.OwnerOf = func(project string) string { return "the owner of " + project }
	f.use(Compose)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.look(t.Context(), "shop")
	f.machine.block = "code"
	fetches := project.NewTurns(maxFetches)
	ctx, stop := context.WithCancel(t.Context())
	f.work(ctx, "shop", fetches)
	<-f.machine.blocked
	waiting, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := fetches.Take(waiting, "the owner of shop", nil); err == nil {
		t.Error("the same person gets all places")
	}
	done, err := fetches.Take(t.Context(), "the owner of blog", func() { t.Error("somebody else has to wait") })
	f.must(err)
	done()
	if last := f.machine.commands[len(f.machine.commands)-1]; !strings.HasPrefix(last, "timeout -k 15 300 ") {
		t.Errorf("the step can last long: %.40s", last)
	}
	stop()
	f.interrupt("shop")
}

// Or one person with a slow repository could keep all others from looking.
func TestOnePersonLooksOnceAtATime(t *testing.T) {
	var l looks
	end, err := l.begin("lan")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.begin("lan"); !errors.Is(err, errBusyLooks) {
		t.Errorf("a second one of lan: %v", err)
	}
	if _, err := l.begin("minh"); err != nil {
		t.Errorf("minh: %v", err)
	}
	end()
	if _, err := l.begin("lan"); err != nil {
		t.Errorf("lan, after the first: %v", err)
	}
}
