package apps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/project"
	"vps-control/internal/unixtest"
)

type memory struct {
	mu  sync.Mutex
	raw []byte
}

func (m *memory) Apps(v any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetApps(v any) (err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.raw, err = json.Marshal(v)
	return err
}

type exit int

func (e exit) Error() string { return "exit" }
func (e exit) ExitCode() int { return int(e) }

// fakeMachine answers as the script would.
type fakeMachine struct {
	mu       sync.Mutex
	isOff    bool
	steps    []string          // with their arguments
	input    map[string]string // the last one of each step
	commands []string          // everything that others on the VPS could read
	live     string
	model    string
	says     string          // what each step writes into the log
	fails    map[string]exit // by step
	block    string          // the step that lasts until it is stopped
	blocked  chan struct{}
}

func (f *fakeMachine) IsRunning(_ context.Context, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "shop" && name != "blog" {
		return false, project.ErrMissing
	}
	return !f.isOff, nil
}

func (f *fakeMachine) Run(ctx context.Context, name string, in io.Reader, out, log io.Writer, command ...string) error {
	i := slices.Index(command, "app.sh")
	step, args := command[i+1], command[i+2:]
	raw, _ := io.ReadAll(in)
	f.mu.Lock()
	f.steps = append(f.steps, strings.Join(command[i+1:], " "))
	f.commands = append(f.commands, strings.Join(command, " "))
	if f.input == nil {
		f.input = map[string]string{}
	}
	f.input[step] = string(raw)
	says, code, isBlocked := f.says, f.fails[step], f.block == step
	f.mu.Unlock()
	if isBlocked {
		close(f.blocked)
		<-ctx.Done()
		return ctx.Err()
	}
	if log != nil {
		fmt.Fprintln(log, says)
	}
	if code != 0 {
		return code
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	answer := map[string]string{"state": f.live, "save": "the images", "model": f.model, "up": "1700\n", "output": says}[step]
	if step == "live" {
		f.live = strings.Join(args, " ")
	}
	_, err := io.WriteString(out, answer)
	return err
}

func (f *fakeMachine) did() (steps []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	steps, f.steps = f.steps, nil
	return steps
}

// fakeBuilder has a machine that answers as image.sh would.
type fakeBuilder struct {
	*fakeMachine
	turn      chan struct{}
	forgotten []string // the caches
}

func (b *fakeBuilder) Turn(ctx context.Context, _ string, waits func()) (func(), error) {
	done := func() { <-b.turn }
	select {
	case b.turn <- struct{}{}:
		return done, nil
	default:
	}
	waits()
	select {
	case b.turn <- struct{}{}:
		return done, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *fakeBuilder) BuildApp(_ context.Context, project string, _ io.Writer, use func(project.Runner) error) error {
	return use(func(ctx context.Context, in io.Reader, out, log io.Writer, command ...string) error {
		if in == nil {
			in = strings.NewReader("")
		}
		return b.Run(ctx, project, in, out, log, command...)
	})
}

func (b *fakeBuilder) ForgetCache(_ context.Context, project string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.forgotten = append(b.forgotten, project)
	return nil
}
func (b *fakeBuilder) CleanAppBuilds(context.Context, func(string) bool) error { return nil }

type fixture struct {
	*Manager
	t       *testing.T
	repo    string
	store   *memory
	machine *fakeMachine
	builds  *fakeBuilder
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
	f.git("commit", "-q", "--allow-empty", "-m", "Change the app")
}

// use has the repository be built in this way from now on.
func (f *fixture) use(kind Kind) {
	f.t.Helper()
	f.git("rm", "-q", "--ignore-unmatch", "Dockerfile", "compose.yaml", "package.json")
	switch kind {
	case Docker:
		f.push(map[string]string{"Dockerfile": "FROM scratch\n"})
	case Compose:
		f.push(map[string]string{"compose.yaml": "services: {}\n"})
	default:
		f.push(map[string]string{"package.json": `{"dependencies":{"express":"5"}}`})
	}
}

func newFixture(t *testing.T) *fixture {
	builds := &fakeBuilder{fakeMachine: &fakeMachine{blocked: make(chan struct{})}, turn: make(chan struct{}, 1)}
	return &fixture{t: t, store: &memory{}, machine: &fakeMachine{blocked: make(chan struct{})}, builds: builds}
}

func setup(t *testing.T) *fixture {
	unixtest.Needs(t, "ulimit, for git")
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	f := newFixture(t)
	f.repo = t.TempDir()
	f.git("init", "-q", "-b", "main")
	f.push(map[string]string{"Dockerfile": "FROM scratch\n"})
	f.open(filepath.Join(t.TempDir(), "apps"))
	return f
}

func (f *fixture) open(dir string) {
	f.t.Helper()
	m, err := New(f.store, f.machine, f.builds, dir, func(message string, _ bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.notices = append(f.notices, message)
	})
	if err != nil {
		f.t.Fatal(err)
	}
	m.repository = func(Source, string) repository { return deploykey.Repository{Address: "file://" + f.repo} }
	f.Manager = m
}

// settle does everything that waits, as Run would.
func (f *fixture) settle() {
	f.t.Helper()
	fetches := project.NewTurns(1)
	for range 20 {
		f.work(f.t.Context(), "shop", fetches)
		f.Manager.mu.Lock()
		now, isWorking := f.working["shop"]
		f.Manager.mu.Unlock()
		if !isWorking {
			return
		}
		<-now.done
	}
	f.t.Fatal("there is always more to do")
}

func (f *fixture) step() {
	f.t.Helper()
	f.checkSoon("shop")
	if a, _ := f.get("shop"); a.wantsCommits() {
		f.look(f.t.Context(), "shop")
	}
	f.settle()
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// last checks the newest deployment.
func (f *fixture) last(state State, version, live int) Deployment {
	f.t.Helper()
	v := f.Get("shop")
	if len(v.Deployments) == 0 {
		f.t.Fatal("no deployment")
	}
	d := v.Deployments[0]
	if d.State != state || d.Version != version || v.Live != live {
		text, _ := f.Log("shop", d.Number)
		f.t.Fatalf("deployment %+v, live %d; want %s, version %d, live %d\n%s", d, v.Live, state, version, live, text)
	}
	return d
}

func (f *fixture) didNot(steps ...string) {
	f.t.Helper()
	for _, one := range f.machine.did() {
		if step, _, _ := strings.Cut(one, " "); slices.Contains(steps, step) {
			f.t.Errorf("did %s", one)
		}
	}
}

func (f *fixture) didInOrder(want ...string) {
	f.t.Helper()
	did := f.machine.did()
	i := 0
	for _, one := range did {
		if i < len(want) && strings.HasPrefix(one, want[i]) {
			i++
		}
	}
	if i < len(want) {
		f.t.Errorf("did %q, and %q is missing", did, want[i])
	}
}

var shop = Config{Repository: "someone/shop", Branch: "main", Folder: ".", Kind: Automatic, Port: 3000, Follow: true}

func TestContainerFromPushToGoingBack(t *testing.T) {
	f := setup(t)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.step()
	if d := f.last(Ready, 1, 1); d.WaitedMS != nil || d.Message != "Change the app" || !d.Kept {
		t.Errorf("the first one: %+v", d)
	}
	if got, want := f.builds.did(), []string{"code .", "docker vps-app:1 .", "save vps-app:1", "tidy 4"}; !slices.Equal(got, want) {
		t.Errorf("built with %q, want %q", got, want)
	}
	if got := f.machine.input["load"]; got != "the images" {
		t.Errorf("the project got %q", got)
	}
	f.didInOrder("setup", "state", "load vps-app:1", "free 3000", "start 1", "live docker 1 1 3000", "tidy 1")
	f.step()
	if len(f.Get("shop").Deployments) != 1 {
		t.Error("deployed again without a push")
	}
	f.push(nil)
	f.step()
	if d := f.last(Ready, 2, 2); d.WaitedMS == nil || *d.WaitedMS != 0 {
		t.Errorf("the second one: %+v", d)
	}
	f.didInOrder("start 2", "live docker 2 2 3000", "stop vps-app-1 10")

	// Neither a build that fails nor a version that does not answer takes the one away that runs.
	for step, code := range map[string]exit{"docker": 1, "save": 1, "load": 88, "start": 90} {
		f.machine.fails, f.builds.fails = map[string]exit{step: code}, map[string]exit{step: code}
		f.push(nil)
		f.step()
		if d := f.last(Failed, f.Get("shop").Last(), 2); d.Error == "" {
			t.Error("no reason")
		}
		f.didNot("live", "stop vps-app-2")
	}
	f.machine.fails, f.builds.fails = nil, nil
	f.builds.did()

	f.must(f.GoTo(t.Context(), "shop", 1))
	f.settle()
	f.last(Ready, 1, 1)
	f.step()
	f.last(Ready, 1, 1) // stays until the next push
	if did := f.builds.did(); len(did) > 0 {
		t.Errorf("built again: %q", did)
	}
	if f.GoTo(t.Context(), "shop", 3) == nil || f.GoTo(t.Context(), "shop", 99) == nil {
		t.Error("went to a version that does not exist")
	}

	// Without following, a push does nothing, but a person can.
	c := shop
	c.Follow = false
	f.must(f.Save(t.Context(), "shop", c, nil))
	f.push(nil)
	f.step()
	f.last(Ready, 1, 1)
	f.must(f.Deploy(t.Context(), "shop"))
	f.settle()
	f.last(Ready, 8, 8)
}

// Last is the number of the newest deployment.
func (v View) Last() int { return v.Deployments[0].Number }

func TestCompose(t *testing.T) {
	f := setup(t)
	f.use(Compose)
	f.machine.model = `{"services":{"web":{"build":{"context":"/x"},"ports":[{"published":"3000","target":80,"protocol":"tcp"}]},"cache":{"image":"redis:8"}}}`
	f.builds.model = f.machine.model
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.step()
	f.last(Ready, 1, 1)
	f.push(nil)
	f.step()
	if d := f.last(Ready, 2, 2); d.WaitedMS == nil {
		t.Error("the page would say that nobody had to wait")
	}
	f.didInOrder("code 2 .", "model build .", "load vps-app:2-1", "images", "files 2", "model run .", "up 3000", "live compose 2 0 3000")

	f.machine.fails = map[string]exit{"up": 90}
	f.push(nil)
	f.step()
	f.last(Failed, 3, 2)
	f.didInOrder("up 3000", "back 2 3000")
	f.machine.fails = map[string]exit{"up": 90, "back": 90}
	f.push(nil)
	f.step()
	if d := f.last(Failed, 4, 2); !strings.Contains(d.Error, "could not start again either") {
		t.Errorf("does not say that nothing runs: %s", d.Error)
	}

	// The other way to build takes over without a gap, and Compose gives the place back to a container.
	f.machine.fails = nil
	f.use(Docker)
	f.step()
	f.last(Ready, 5, 5)
	f.didInOrder("live docker 5 1 3000", "stop vps-app 10")
	f.machine.fails = map[string]exit{"up": 91}
	f.use(Compose)
	f.step()
	f.last(Failed, 6, 5)
	f.didInOrder("up 3000", "stop vps-app 0", "live docker 5 1 3000")
}

func TestOldVersionsGo(t *testing.T) {
	f := setup(t)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.step()
	for range keptHistory + 3 {
		f.push(nil)
		f.step()
	}
	v := f.Get("shop")
	kept := 0
	for _, d := range v.Deployments {
		if d.Kept {
			kept++
		}
	}
	logs, _ := filepath.Glob(filepath.Join(f.private("shop"), "*.log"))
	if kept != keptVersions || len(v.Deployments) != keptHistory || len(logs) != keptHistory {
		t.Errorf("%d versions, %d deployments, %d logs", kept, len(v.Deployments), len(logs))
	}
	did := f.machine.did()
	if last := did[len(did)-1]; last != "tidy 24 24 23 22 21 20" {
		t.Errorf("the project keeps other files: %s", last)
	}
	// Going back many times must not push out what one can go back to, nor the version that runs.
	for range keptHistory + 2 {
		f.must(f.GoTo(t.Context(), "shop", 20))
		f.settle()
	}
	f.last(Ready, 20, 20)
	f.must(f.GoTo(t.Context(), "shop", 24))
}

const secret = "correct-horse-battery"

func TestSecretsStayInside(t *testing.T) {
	f := setup(t)
	value := secret
	f.machine.says = "the app says " + secret
	f.builds.says = "the build says " + secret
	f.use(Railpack)
	f.must(f.Save(t.Context(), "shop", shop, map[string]*string{"API_KEY": &value}))
	f.step()
	f.must(f.AddDatabase(t.Context(), "shop", "postgres"))
	f.settle()
	f.last(Ready, 1, 1) // once more, with the address of the database
	a, _ := f.get("shop")
	password := a.Databases[0].Password
	if len(password) < 20 || !strings.Contains(f.machine.input["start"], "postgres://app:"+password+"@vps-postgres") || !strings.Contains(f.machine.input["start"], secret) {
		t.Fatalf("the app did not get its variables: %s", f.machine.input["start"])
	}
	f.machine.says += " and " + password
	f.must(f.Deploy(t.Context(), "shop"))
	f.settle()
	view, _ := json.Marshal(f.Get("shop"))
	log, _ := f.Log("shop", 3)
	output, err := f.Output(t.Context(), "shop")
	f.must(err)
	if !strings.Contains(string(view), "API_KEY") || !strings.Contains(string(view), "DATABASE_URL") || !strings.Contains(log, "the app says ***") || !strings.Contains(output, "***") {
		t.Errorf("view %s\nlog %s\noutput %s", view, log, output)
	}
	if got := f.builds.input["railpack"]; !strings.Contains(got, "export API_KEY='"+secret+"'") || !strings.Contains(got, "API_KEY DATABASE_URL POSTGRES_URL\n") {
		t.Errorf("the build got %s", got)
	}
	for what, text := range map[string]string{"the processes of the build": strings.Join(f.builds.commands, "\n"), "the answer": string(view), "the log": log, "the output": output, "the events": strings.Join(f.notices, "\n"), "the list of processes": strings.Join(f.machine.commands, "\n")} {
		if strings.Contains(text, secret) || strings.Contains(text, password) {
			t.Errorf("a secret is in %s: %s", what, text)
		}
	}

	// A value that is not sent stays, and one that is left out goes.
	f.must(f.Save(t.Context(), "shop", shop, map[string]*string{"API_KEY": nil}))
	if a, _ := f.get("shop"); a.Env["API_KEY"] != secret {
		t.Error("lost the value")
	}
	if f.Save(t.Context(), "shop", shop, map[string]*string{"NEW": nil}) == nil {
		t.Error("accepted a variable without a value")
	}
}

func TestDatabases(t *testing.T) {
	f := setup(t)
	f.must(f.AddDatabase(t.Context(), "shop", "redis")) // also without an app
	f.settle()
	if f.AddDatabase(t.Context(), "shop", "redis") == nil || f.AddDatabase(t.Context(), "shop", "oracle") == nil {
		t.Error("accepted a second one, or one that nobody knows")
	}
	a, _ := f.get("shop")
	f.machine.fails, f.machine.says = map[string]exit{"database": 98}, "no room\nfor "+a.Databases[0].Password
	f.must(f.AddDatabase(t.Context(), "shop", "mysql"))
	f.settle()
	v := f.Get("shop")
	if got := v.Databases[1].Error; got != "It did not start. The last output:\nno room\nfor ***" {
		t.Errorf("the reason is %q", got)
	}
	if v.Databases[0].State != Running || v.Databases[1].State != Broken || !slices.Equal(v.Added, []string{"REDIS_URL"}) {
		t.Errorf("%+v", v)
	}
	f.machine.fails = nil
	f.must(f.AddDatabase(t.Context(), "shop", "mysql"))
	f.settle()
	f.must(f.DropDatabase(t.Context(), "shop", "redis"))
	f.settle()
	if v := f.Get("shop"); len(v.Databases) != 1 || !slices.Equal(v.Added, []string{"DATABASE_URL", "MYSQL_URL"}) {
		t.Errorf("%+v", v)
	}
	f.didInOrder("database redis", "database mysql", "database mysql", "drop redis")
	for kind, e := range engines {
		raw, _ := json.Marshal(e.model(kind, secret))
		if strings.Contains(string(raw), `"ports"`) || strings.Contains(string(raw), "host") && strings.Contains(string(raw), "network_mode") {
			t.Errorf("%s can be reached from outside of its network: %s", kind, raw)
		}
		var model struct {
			Services map[string]struct{ Command, Healthcheck any }
		}
		_ = json.Unmarshal(raw, &model)
		if said := fmt.Sprint(model.Services["database"]); strings.Contains(said, secret) {
			t.Errorf("the password of %s is in the arguments of a program: %s", kind, said)
		}
	}
}

func TestVariablesThatChangeDuringADeployment(t *testing.T) {
	f := setup(t)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.look(t.Context(), "shop")
	f.must(f.change("shop", func(a *app) error { a.Deployments[0].State = Building; return nil }))
	value := "new value"
	f.must(f.Save(t.Context(), "shop", shop, map[string]*string{"A": &value}))
	f.must(f.change("shop", func(a *app) error { a.Deployments[0].State = Waiting; return nil }))
	f.settle()
	if d := f.Get("shop").Deployments; len(d) != 2 || d[0].Version != 1 {
		t.Errorf("the app keeps its old variables: %+v", d)
	}
}

func TestSetEnv(t *testing.T) {
	f := setup(t)
	f.must(f.SetEnv(t.Context(), "shop", map[string]string{"A": "1", "B": "1"})) // before there is a repository
	if v := f.Get("shop"); !slices.Equal(v.Env, []string{"A", "B"}) || len(v.Deployments) != 0 {
		t.Errorf("without a repository: %+v", v)
	}
	f.must(f.Save(t.Context(), "shop", shop, map[string]*string{"A": nil, "B": nil}))
	f.look(t.Context(), "shop")
	f.settle()
	f.last(Ready, 1, 1)
	f.must(f.SetEnv(t.Context(), "shop", map[string]string{"B": "2", "C": ""}))
	f.settle()
	f.last(Ready, 1, 1)
	a, _ := f.get("shop")
	if a.Last != 2 || a.Env["A"] != "1" || a.Env["B"] != "2" || len(a.Env) != 3 || !strings.Contains(f.machine.input["start"], `"B":"2"`) {
		t.Errorf("the app has %v after %d deployments", a.Env, a.Last)
	}
	f.must(f.SetEnv(t.Context(), "shop", map[string]string{"B": "2"})) // nothing new, so nothing starts again
	if a, _ := f.get("shop"); a.Last != 2 {
		t.Error("the app starts again for nothing")
	}
	for _, bad := range []map[string]string{nil, {"1A": "x"}, {"A": "x\x00"}} {
		if err := f.SetEnv(t.Context(), "shop", bad); !errors.As(err, new(project.InputError)) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := f.SetEnv(t.Context(), "gone", map[string]string{"A": "1"}); err == nil || f.Exists("gone") {
		t.Errorf("a project that does not exist: %v", err)
	}
}

func TestStoppedProject(t *testing.T) {
	f := setup(t)
	f.machine.isOff = true
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.look(t.Context(), "shop")
	if v := f.Get("shop"); len(v.Deployments) != 0 || v.Error != errStopped.Error() {
		t.Errorf("%+v", v)
	}
	for name, err := range map[string]error{"deploy": f.Deploy(t.Context(), "shop"), "go to": f.GoTo(t.Context(), "shop", 1), "database": f.AddDatabase(t.Context(), "shop", "redis")} {
		if !errors.Is(err, errStopped) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := f.Save(t.Context(), "gone", shop, nil); !errors.Is(err, project.ErrMissing) || f.Exists("gone") {
		t.Errorf("a project that does not exist: %v", err)
	}
	f.machine.isOff = false
	f.step()
	f.last(Ready, 1, 1)
}

// A new project of the same name must get nothing of the old one, also when a deployment goes on.
func TestForget(t *testing.T) {
	f := setup(t)
	value := secret
	f.must(f.Save(t.Context(), "shop", shop, map[string]*string{"API_KEY": &value}))
	f.look(t.Context(), "shop")
	f.builds.block = "docker"
	f.work(t.Context(), "shop", project.NewTurns(1))
	<-f.builds.blocked
	f.must(f.Forget("shop"))
	if _, err := os.Stat(f.private("shop")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the files stay")
	}
	if f.Exists("shop") || bytes.Contains(f.store.raw, []byte(secret)) || len(f.working) != 0 {
		t.Error("something stays")
	}
	f.didNot("start", "live")
	if !slices.Contains(f.builds.forgotten, "shop") {
		t.Error("the next project of this name gets the cache")
	}
	f.must(f.Forget("shop"))
}

// Nothing but a name may become the path of files that go.
func TestForgetWithoutAName(t *testing.T) {
	f := setup(t)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	for _, name := range []string{"", ".", "..", "../shop", "shop/", "/"} {
		if err := f.Forget(name); !errors.Is(err, project.ErrBadName) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := os.Stat(f.private("shop")); err != nil {
		t.Error(err)
	}
}

func TestDisconnect(t *testing.T) {
	f := setup(t)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.step()
	f.must(f.AddDatabase(t.Context(), "shop", "redis"))
	f.settle()
	f.must(f.Disconnect(t.Context(), "shop"))
	f.didInOrder("remove")
	if v := f.Get("shop"); v.Repository != "" || len(v.Deployments) != 0 || len(v.Databases) != 1 {
		t.Errorf("%+v", v)
	}
	f.settle()
	if !errors.Is(f.Disconnect(t.Context(), "shop"), errNoApp) || !errors.Is(f.Deploy(t.Context(), "shop"), errNoApp) {
		t.Error("there is still an app")
	}
}

func TestRestartOfTheDashboard(t *testing.T) {
	f := setup(t)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.look(t.Context(), "shop")
	for _, want := range []State{Waiting, Failed} {
		f.must(f.change("shop", func(a *app) error { a.Deployments[0].State = Building; return nil }))
		f.open(f.dir)
		if d := f.Get("shop").Deployments[0]; d.State != want {
			t.Errorf("%+v, want %s", d, want)
		}
	}
}

func TestBackup(t *testing.T) {
	f := setup(t)
	private := shop
	private.Private = true
	value := secret
	f.must(f.Save(t.Context(), "shop", private, map[string]*string{"API_KEY": &value}))
	f.must(f.Save(t.Context(), "blog", shop, map[string]*string{"API_KEY": &value}))
	key := f.Get("shop").Key
	saved, old := t.TempDir(), &memory{raw: f.store.raw}
	f.must(f.Export(saved))
	f.store = &memory{}
	f.open(filepath.Join(t.TempDir(), "apps"))
	// There is a project "blog" here already, perhaps of somebody else.
	f.must(f.Restore(old, saved, func(name string) bool { return name == "blog" }))
	if got := f.Get("shop"); key == "" || got.Key != key || f.Exists("blog") {
		t.Errorf("%+v, blog %v", got, f.Exists("blog"))
	}
	if a, _ := f.get("shop"); a.Env["API_KEY"] != secret {
		t.Error("the variables did not come back")
	}
}

func TestBadInput(t *testing.T) {
	for name, edit := range map[string]func(*Config){
		"an option as branch":     func(c *Config) { c.Branch = "--upload-pack=x" },
		"another server":          func(c *Config) { c.Repository = "https://evil.example/a" },
		"no repository":           func(c *Config) { c.Repository = "" },
		"a folder outside":        func(c *Config) { c.Folder = "../x" },
		"an absolute folder":      func(c *Config) { c.Folder = "/etc" },
		"a folder with a newline": func(c *Config) { c.Folder = "a\nb" },
		"no folder":               func(c *Config) { c.Folder = "" },
		"another kind":            func(c *Config) { c.Kind = "sh" },
		"two lines of commands":   func(c *Config) { c.BuildCommand = "a\nb" },
		"a version with a quote":  func(c *Config) { c.Version = "2'2" },
		"no port":                 func(c *Config) { c.Port = 0 },
		"the port of Storage":     func(c *Config) { c.Port = 3900 },
		"another way to read":     func(c *Config) { c.Via = "gitlab" },
		"another way for extra":   func(c *Config) { c.Extra = []Source{{Repository: "a/b", Branch: "main", Folder: "b", Via: "x"}} },
	} {
		c := shop
		edit(&c)
		if c.check() == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := shop.check(); err != nil {
		t.Error(err)
	}
}

func TestAnswersOfAProjectAreNotTrusted(t *testing.T) {
	f := &fakeMachine{}
	s := steps{f, "shop", io.Discard, ""}
	for _, bad := range []string{"docker", "docker 1 0 3000", "docker 1 3 3000", "docker -1 1 3000", "sh 1 1 3000", "docker 1 1 99999", "docker 1 1 3000 ;", "compose x 0 3000"} {
		f.live = bad
		if r, err := s.running(t.Context()); err != nil || r != (running{}) {
			t.Errorf("%q = %+v, %v", bad, r, err)
		}
	}
	f.live = strings.Repeat("a", maxAnswer+1)
	if _, err := s.running(t.Context()); err == nil || !strings.Contains(err.Error(), "too much") {
		t.Errorf("an answer without an end: %v", err)
	}
	for _, bad := range []string{"", "[]", "{", `{"services":3}`, `{"services":{}}`, `{"services":{"a":3}}`, `{"services":{"a":{"ports":3}}}`, `{"services":{"a":{"ports":[3]}}}`, `{"services":{"a":{"ports":[{"published":"3001"}]}}}`, `{"services":{"a":{"ports":[{"published":"3000","protocol":"udp"}]}}}`} {
		if _, _, err := composed(bad, 1, 3000, nil, true); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestComposedKeepsVariablesAsTheyAre(t *testing.T) {
	text := `{"services":{"web":{"build":{},"image":"evil","environment":{"A":"own"},"ports":[{"published":"3000"}]},"db":{"image":"postgres:18","network_mode":"none"}},"networks":{"back":{}}}`
	model, built, err := composed(text, 7, 3000, map[string]string{"A": "x", "B": "a$b${C}"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(built, []string{"vps-app:7-1"}) {
		t.Errorf("built %q", built)
	}
	raw, _ := json.Marshal(model)
	for _, want := range []string{`"A":"own"`, `"B":"a$$b$${C}"`, `"image":"vps-app:7-1"`, `"back":{}`, `"vps-app":{"external":true`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("%s is missing in %s", want, raw)
		}
	}
	db := model["services"].(object)["db"].(object)
	if db["environment"] != nil || db["networks"] != nil || strings.Contains(string(raw), `"build"`) {
		t.Errorf("%s", raw)
	}
	if got := envFile(map[string]string{"B": `a"b\$c`}); got != `B="a\"b\\\$c"`+"\n" {
		t.Error(got)
	}
}

func TestOneOutputAtATimeForEachReader(t *testing.T) {
	f := setup(t)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	f.outputs["shop"] = maxOutputs
	if _, err := f.Output(t.Context(), "shop"); !errors.Is(err, errNoOutput) {
		t.Errorf("%v", err)
	}
}

func TestDraftWaitsForItsPerson(t *testing.T) {
	f := setup(t)
	draft := shop
	draft.Draft = true
	value := "secret"
	f.must(f.Save(t.Context(), "shop", draft, map[string]*string{"KEY": &value}))
	f.step()
	if v := f.Get("shop"); !v.Draft || len(v.Deployments) != 0 || !slices.Equal(v.Env, []string{"KEY"}) {
		t.Fatalf("%+v", v)
	}
	if err := f.Deploy(t.Context(), "shop"); err != errDraft {
		t.Error(err)
	}
	f.must(f.AddDatabase(t.Context(), "shop", "redis"))
	f.must(f.Save(t.Context(), "shop", shop, map[string]*string{"KEY": nil}))
	f.step()
	f.last(Ready, 1, 1)
	// An app that ran does not become a draft again.
	f.must(f.Save(t.Context(), "shop", draft, map[string]*string{"KEY": nil}))
	if f.Get("shop").Draft {
		t.Error("the app is a draft again")
	}
}

func TestRunDeploysByItself(t *testing.T) {
	f := setup(t)
	f.must(f.Save(t.Context(), "shop", shop, nil))
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx) }()
	for until := time.Now().Add(20 * time.Second); f.Get("shop").Live != 1; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("%+v", f.Get("shop"))
		}
	}
	stop()
	<-done
}
