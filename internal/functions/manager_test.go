package functions

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/disk"
	"vps-control/internal/github"
	"vps-control/internal/project"
	"vps-control/internal/unixtest"
)

type memory struct {
	mu     sync.Mutex
	raw    []byte
	refuse string // fails to save anything that contains this
}

func (m *memory) Functions(v any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}

func (m *memory) SetFunctions(v any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, err := json.Marshal(v)
	if err != nil || m.refuse != "" && bytes.Contains(raw, []byte(m.refuse)) {
		return errors.Join(err, errors.New("the disk is full"))
	}
	m.raw = raw
	return nil
}

type exit int

func (e exit) Error() string { return fmt.Sprintf("exit %d", int(e)) }
func (e exit) ExitCode() int { return int(e) }

// box is the machine of one person, as step.sh would have it.
type box struct {
	code  map[string]map[string]string // by NAME/NUMBER, then by the name of a file
	live  map[string]string            // the words of the step live
	env   map[string]string
	doors []project.Door
	setUp int
}

type fakeMachine struct {
	mu     sync.Mutex
	boxes  map[string]*box
	limits map[string]project.Limits
	fail   map[string]error // by step
	steps  []string         // all that were asked for
	builds []project.Build
	away   error
	block  map[string]chan struct{} // a step that lasts until it is stopped, and says that it has begun
	answer string
	says   string // what the step check prints
	making func() // while a machine gets ready
}

func (f *fakeMachine) EnsureFunctions(_ context.Context, person string, limits project.Limits, _ io.Writer) (bool, error) {
	if f.making != nil {
		f.making()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.away != nil {
		return false, f.away
	}
	f.limits[person] = limits
	if f.boxes[person] != nil {
		return false, nil
	}
	f.boxes[person] = &box{code: map[string]map[string]string{}, live: map[string]string{}, env: map[string]string{}}
	return true, nil
}

func (f *fakeMachine) DeleteFunctions(_ context.Context, person string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.away == nil {
		delete(f.boxes, person)
	}
	return f.away
}

func (f *fakeMachine) PeopleWithFunctions(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.boxes)), f.away
}

func (f *fakeMachine) CleanFunctionBuilds(context.Context) error { return nil }

func (f *fakeMachine) SetFunctionDoors(_ context.Context, person string, doors []project.Door) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.away == nil {
		f.boxes[person].doors = doors
		f.steps = append(f.steps, "doors")
	}
	return f.away
}

func (f *fakeMachine) Build(_ context.Context, b project.Build) error {
	f.mu.Lock()
	f.builds = append(f.builds, b)
	f.mu.Unlock()
	return b.Receive(b.Source)
}

func (f *fakeMachine) RunInFunctions(ctx context.Context, person string, in io.Reader, out, log io.Writer, command ...string) error {
	words := command[slices.Index(command, "step.sh")+1:]
	step, words := words[0], words[1:]
	raw, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.steps = append(f.steps, strings.Join(append([]string{step}, words...), " "))
	block := f.block[step]
	f.mu.Unlock()
	if block != nil {
		close(block)
		<-ctx.Done()
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail[step]; err != nil {
		return err
	}
	b := f.boxes[person]
	switch step {
	case "setup":
		b.setUp++
	case "state":
		for name, live := range b.live {
			fmt.Fprintln(out, name, strings.Fields(live)[1])
		}
	case "code":
		files := map[string]string{}
		for r := tar.NewReader(bytes.NewReader(raw)); ; {
			h, err := r.Next()
			if err != nil {
				break
			}
			text, _ := io.ReadAll(r)
			files[h.Name] = string(text)
		}
		b.code[words[0]+"/"+words[1]] = files
	case "again":
		if b.code[words[0]+"/"+words[1]] == nil {
			return exit(83)
		}
		b.code[words[0]+"/"+words[2]] = b.code[words[0]+"/"+words[1]]
	case "check":
		fmt.Fprintln(log, f.says)
		files := b.code[words[0]+"/"+words[1]]
		if files[words[3]] == "" {
			return exit(84)
		}
		if strings.Contains(files[words[3]], "broken") {
			return exit(87)
		}
		b.env[words[0]+"/"+words[1]] = string(raw)
	case "live":
		b.live[words[0]] = strings.Join(words, " ")
	case "prune":
		for version := range b.code {
			if name, number, _ := strings.Cut(version, "/"); name == words[0] && !slices.Contains(words[1:], number) {
				delete(b.code, version)
			}
		}
	case "remove":
		delete(b.live, words[0])
		maps.DeleteFunc(b.code, func(version string, _ map[string]string) bool { return strings.HasPrefix(version, words[0]+"/") })
	case "output":
		io.WriteString(out, "hello secret-value\n")
	case "call":
		io.WriteString(out, f.answer)
	}
	return nil
}

type fixture struct {
	*Manager
	t       *testing.T
	store   *memory
	box     *fakeMachine
	limits  Limits
	repo    string
	mu      sync.Mutex
	notices []string
}

func setup(t *testing.T) *fixture {
	f := &fixture{t: t, store: &memory{}, limits: Limits{Count: 2, Limits: project.Limits{CPU: 1, MemoryGB: 1, DiskGB: 5}},
		box: &fakeMachine{boxes: map[string]*box{}, limits: map[string]project.Limits{}, fail: map[string]error{}, block: map[string]chan struct{}{}, answer: "200 0.0123\nhi"}}
	f.restart()
	return f
}

func (f *fixture) restart() {
	f.t.Helper()
	dir := f.t.TempDir()
	if f.Manager != nil {
		dir = f.dir
	}
	m, err := New(f.store, f.box, dir, func(string) Limits { return f.limits }, func(_, message string, _ bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.notices = append(f.notices, message)
	})
	f.must(err)
	if f.repo != "" {
		m.repository = repositoryAt(f.repo)
	}
	f.Manager = m
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func repositoryAt(dir string) func(function) deploykey.Repository {
	return func(function) deploykey.Repository { return deploykey.Repository{Address: "file://" + dir} }
}

// step does all that Run would do now.
func (f *fixture) step() {
	for _, one := range f.all("") {
		f.checkSoon(one.Name)
	}
	f.lookAtAll(f.t.Context())
	for _, id := range f.waiting() {
		for f.deployNext(f.t.Context(), id) {
		}
	}
}

func (f *fixture) view(name string) View {
	f.t.Helper()
	v, err := f.Get(name)
	f.must(err)
	return v
}

// expect looks at what visitors get, and at what the page shows.
func (f *fixture) expect(name string, state State, live int, code string) {
	f.t.Helper()
	v := f.view(name)
	if v.State != state || v.Live != live {
		f.t.Errorf("%s is %s with %d, want %s with %d: %+v", name, v.State, v.Live, state, live, v.Deployments)
	}
	if live == 0 {
		return
	}
	b := f.box.boxes[v.Owner]
	words := strings.Fields(b.live[name])
	if len(words) < 4 || words[1] != fmt.Sprint(live) {
		f.t.Fatalf("live in the machine: %q", b.live[name])
	}
	if got := b.code[name+"/"+words[1]][words[3]]; got != code {
		f.t.Errorf("visitors get %q, want %q", got, code)
	}
}

func hello(code string) Config { return Config{Runtime: Node, Code: code} }

func TestFunctionFromStartToEnd(t *testing.T) {
	f := setup(t)
	secret := "a \"b\" $c `d` \\e\nsecond line"
	f.must(f.Create(t.Context(), "m-lan", "hook", hello("one"), map[string]*string{"KEY": &secret}))
	f.expect("hook", Deploying, 0, "")
	f.step()
	f.expect("hook", Ready, 1, "one")
	b := f.box.boxes["m-lan"]
	if got, want := b.live["hook"], "hook 1 node index.mjs 128 30 10 300"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := b.env["hook/1"], "KEY=\"a \\\"b\\\" \\$c \\`d\\` \\\\e\nsecond line\"\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if f.box.limits["m-lan"] != f.limits.Limits || b.setUp != 1 || len(b.doors) != 0 {
		t.Errorf("%+v %+v", f.box.limits, b)
	}
	if v := f.view("hook"); len(v.Env) != 1 || v.Env[0] != "KEY" || v.Config.Entry != "index.mjs" {
		t.Errorf("%+v", v)
	}
	if raw, _ := json.Marshal(f.List("")); strings.Contains(string(raw), "second line") {
		t.Error("the page gets the value of a variable")
	}

	f.must(f.Update(t.Context(), "hook", hello("broken")))
	f.step()
	f.expect("hook", Failed, 1, "one")
	if d := f.view("hook").Deployments[0]; d.Error != exits[87] || d.Kept {
		t.Errorf("%+v", d)
	}
	if log, err := f.Log("hook", 2); err != nil || !strings.Contains(log, "Failed: "+exits[87]) {
		t.Errorf("%q %v", log, err)
	}
	f.must(f.Update(t.Context(), "hook", hello("three")))
	f.step()
	f.expect("hook", Ready, 3, "three")
	f.must(f.Back("hook", 1))
	f.step()
	f.expect("hook", Ready, 4, "one")
	if f.Back("hook", 2) == nil {
		t.Error("went back to one that failed")
	}

	// Settings of a version that works need no build, and a schedule nothing at all.
	c := hello("three")
	c.MemoryMB = 256
	f.must(f.Update(t.Context(), "hook", c))
	f.step()
	f.expect("hook", Ready, 5, "one")
	c.Schedules = []Schedule{{Cron: "0 3 * * *", Zone: "Asia/Ho_Chi_Minh"}}
	f.must(f.Update(t.Context(), "hook", c))
	f.step()
	f.expect("hook", Ready, 5, "one")
	if e := f.entries(); len(e) != 1 || e[0].Zone != "Asia/Ho_Chi_Minh" {
		t.Errorf("%+v", e)
	}
	f.must(f.AddEnv(t.Context(), "hook", map[string]string{"MORE": "1"}))
	f.step()
	f.expect("hook", Ready, 6, "one")
	if env := b.env["hook/6"]; !strings.Contains(env, `MORE="1"`) || !strings.Contains(env, "second line") {
		t.Errorf("%q", env)
	}

	for range keptHistory + 2 {
		f.must(f.Deploy(t.Context(), "hook"))
		f.step()
	}
	v := f.view("hook")
	kept := 0
	for _, d := range v.Deployments {
		if d.Kept {
			kept++
		}
	}
	if len(v.Deployments) != keptHistory || kept != keptVersions || len(b.code) != keptVersions {
		t.Errorf("%d deployments, %d kept, %d in the machine", len(v.Deployments), kept, len(b.code))
	}
	if logs, _ := filepath.Glob(filepath.Join(f.private("hook"), "*.log")); len(logs) != keptHistory {
		t.Errorf("%d logs", len(logs))
	}

	f.must(f.Create(t.Context(), "m-lan", "other", hello("x"), nil))
	f.step()
	f.must(f.Delete(t.Context(), "hook"))
	if f.Exists("hook") || b.live["hook"] != "" || b.live["other"] == "" {
		t.Errorf("%+v", b.live)
	}
	if _, err := os.Stat(f.private("hook")); !os.IsNotExist(err) {
		t.Error("its folder is still there")
	}
	f.must(f.DeletePerson(t.Context(), "m-lan"))
	if len(f.List("")) != 0 || len(f.box.boxes) != 0 {
		t.Error("something is left")
	}
}

func TestLimitsAndPeople(t *testing.T) {
	f := setup(t)
	f.must(f.Create(t.Context(), "m-lan", "one", hello("1"), nil))
	f.must(f.Create(t.Context(), "m-lan", "two", hello("2"), nil))
	if err := f.Create(t.Context(), "m-lan", "three", hello("3"), nil); err == nil || !strings.Contains(err.Error(), "at most 2") {
		t.Error(err)
	}
	if err := f.Create(t.Context(), "m-be", "one", hello("1"), nil); err != errTaken {
		t.Error(err)
	}
	f.must(f.Create(t.Context(), "m-be", "four", hello("4"), nil))
	f.step()
	if len(f.List("m-lan")) != 2 || len(f.List("")) != 3 || f.PersonOf("four") != "m-be" || f.Count("m-be") != 1 {
		t.Errorf("%+v", f.List(""))
	}
	if b := f.box.boxes["m-be"]; len(b.live) != 1 {
		t.Errorf("%+v", b.live)
	}
	f.limits = Limits{Count: -1, Limits: project.Limits{CPU: 2, MemoryGB: 2, DiskGB: 9}}
	f.must(f.Fit(t.Context(), "m-lan"))
	f.must(f.Fit(t.Context(), "m-nobody"))
	if f.box.limits["m-lan"].DiskGB != 9 || f.box.limits["m-be"].DiskGB != 5 || f.box.boxes["m-nobody"] != nil {
		t.Errorf("%+v", f.box.limits)
	}
	f.must(f.Create(t.Context(), "m-lan", "three", hello("3"), nil))
}

// What somebody who was removed has left does not get all of the VPS, also not in a new machine or from a backup.
func TestLimitsOfSomebodyWhoIsGone(t *testing.T) {
	f := setup(t)
	f.must(f.Create(t.Context(), "m-lan", "one", hello("1"), nil))
	f.step()
	last := project.Limits{CPU: 3, MemoryGB: 4, DiskGB: 7}
	f.limits = Limits{Count: 2, Limits: last}
	f.must(f.Fit(t.Context(), "m-lan"))

	usual := project.Limits{CPU: 1, MemoryGB: 1, DiskGB: 5}
	f.limits = Limits{Count: -1, Limits: usual, IsGone: true}
	check := func(when string, want project.Limits) {
		t.Helper()
		f.box.limits = map[string]project.Limits{}
		f.must(f.Deploy(t.Context(), "one"))
		f.step()
		if got := f.box.limits["m-lan"]; got != want {
			t.Errorf("%s: %+v, want %+v", when, got, want)
		}
	}
	check("after the removal", last)
	f.restart()
	delete(f.box.boxes, "m-lan")
	check("with a new machine", last)
	c := f.view("one").Config
	c.MemoryMB = 1024
	f.must(f.Update(t.Context(), "one", c))

	old := f.store
	f.store, f.box.boxes = &memory{}, map[string]*box{}
	f.restart()
	f.must(f.Restore(old, t.TempDir(), func(string) bool { return false }))
	check("from a backup", last)
	for i := range f.functions {
		f.functions[i].Room = project.Limits{}
	}
	check("when nobody knows them", usual)
}

func TestVariablesThatAreSetDuringADeployment(t *testing.T) {
	f := setup(t)
	before := "before-this"
	f.must(f.Create(t.Context(), "m-lan", "hook", hello("one"), map[string]*string{"OLD": &before}))
	f.box.making = func() {
		f.box.making = nil
		f.must(f.AddEnv(t.Context(), "hook", map[string]string{"NEW": "set-meanwhile"}))
	}
	f.box.says = "before-this set-meanwhile"
	f.step()
	log, err := f.Log("hook", 1)
	f.must(err)
	if env := f.box.boxes["m-lan"].env["hook/1"]; !strings.Contains(env, "set-meanwhile") || strings.Contains(log, "this") || strings.Contains(log, "meanwhile") || !strings.Contains(log, "*** ***") {
		t.Errorf("%q %s", env, log)
	}
}

func TestWhatIsNotAccepted(t *testing.T) {
	f := setup(t)
	text := func(change func(*Config)) Config { c := hello("x"); change(&c); return c }
	repo := func(change func(*Config)) Config {
		c := Config{Runtime: Python, Repository: "a/b", Branch: "main", Private: true}
		change(&c)
		return c
	}
	for what, c := range map[string]Config{
		"runtime":     {Runtime: "ruby", Code: "x"},
		"code":        hello(" \n"),
		"much code":   hello(strings.Repeat("x", maxCode+1)),
		"no text":     hello("\xff"),
		"outside":     text(func(c *Config) { c.Entry = "../x.mjs" }),
		"absolute":    text(func(c *Config) { c.Entry = "/etc/x.mjs" }),
		"space":       text(func(c *Config) { c.Entry = "a b.mjs" }),
		"percent":     text(func(c *Config) { c.Entry = "%h.mjs" }),
		"line":        text(func(c *Config) { c.Entry = "a.mjs\nUser=root.mjs" }),
		"ending":      text(func(c *Config) { c.Entry = "main.py" }),
		"memory":      text(func(c *Config) { c.MemoryMB = 32 }),
		"much memory": text(func(c *Config) { c.MemoryMB = 2048 }),
		"time":        text(func(c *Config) { c.Timeout = 301 }),
		"calls":       text(func(c *Config) { c.Concurrency = -1 }),
		"cron":        text(func(c *Config) { c.Schedules = []Schedule{{Cron: "* * *"}} }),
		"zone":        text(func(c *Config) { c.Schedules = []Schedule{{Cron: "* * * * *", Zone: "../x"}} }),
		"path":        text(func(c *Config) { c.Schedules = []Schedule{{Cron: "* * * * *", Path: "http://x"}} }),
		"schedules":   text(func(c *Config) { c.Schedules = make([]Schedule, 11) }),
		"both":        repo(func(c *Config) { c.Code = "x" }),
		"repository":  repo(func(c *Config) { c.Repository = "https://x" }),
		"branch":      repo(func(c *Config) { c.Branch = "-x" }),
		"folder":      repo(func(c *Config) { c.Folder = "../x" }),
		"via":         repo(func(c *Config) { c.Via = "gitlab" }),
	} {
		if err := f.Create(t.Context(), "m-lan", "hook", c, nil); !errors.As(err, new(project.InputError)) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, name := range []string{"", "A", "a b", "-a", "../a", strings.Repeat("a", 31)} {
		if f.Create(t.Context(), "m-lan", name, hello("x"), nil) == nil {
			t.Errorf("accepted the name %q", name)
		}
	}
	for name, value := range map[string]string{"KERNESS_X": "1", "LISTEN_FDS": "1", "A B": "1", "NUL": "\x00", "BYTES": "\xff", "LONG": strings.Repeat("x", maxVariables)} {
		if f.Create(t.Context(), "m-lan", "hook", hello("x"), map[string]*string{name: &value}) == nil {
			t.Errorf("accepted the variable %s", name)
		}
	}
	if len(f.List("")) != 0 {
		t.Error("something was added")
	}
}

func TestMachineThatIsLost(t *testing.T) {
	f := setup(t)
	f.must(f.Create(t.Context(), "m-lan", "hook", hello("one"), nil))
	f.must(f.Create(t.Context(), "m-lan", "job", hello("job"), nil))
	f.step()
	f.must(f.Update(t.Context(), "hook", hello("two")))
	f.step()
	f.must(f.SetPorts(t.Context(), "hook", []int{project.FunctionPort}))

	// A restart of the dashboard changes nothing, but everything is looked at again.
	f.restart()
	f.keepOne(t.Context(), "m-lan")
	f.step()
	f.expect("hook", Ready, 2, "two")
	if b := f.box.boxes["m-lan"]; b.setUp != 2 || len(b.doors) != 1 {
		t.Errorf("%+v", b)
	}
	// What nobody knows goes, and what is missing comes again.
	b := f.box.boxes["m-lan"]
	b.live["old"] = "old 3"
	delete(b.live, "job")
	f.restart()
	f.keepOne(t.Context(), "m-lan")
	f.step()
	f.expect("job", Ready, 2, "job")
	if b.live["old"] != "" {
		t.Error("an old function is still there")
	}

	delete(f.box.boxes, "m-lan")
	f.must(f.Back("hook", 1))
	f.step()
	f.expect("hook", Ready, 3, "two") // the code of 1 is gone with the machine
	f.expect("job", Ready, 3, "job")
	if b := f.box.boxes["m-lan"]; len(b.doors) != 1 || b.doors[0] != (project.Door{Name: "hook", IsOpen: true}) {
		t.Errorf("%+v", b.doors)
	}

	f.box.boxes["m-gone"] = &box{}
	f.must(f.tidy(t.Context()))
	if f.box.boxes["m-gone"] != nil || f.box.boxes["m-lan"] == nil {
		t.Error("the wrong machine was deleted")
	}

	f.box.away = errors.New("Incus does not answer")
	for range toleratedFailures + 1 {
		f.keepOne(t.Context(), "m-lan")
	}
	f.box.away = nil
	f.keepOne(t.Context(), "m-lan")
	if n := f.notices[len(f.notices)-2:]; !strings.Contains(n[0], "do not run: Incus does not answer") || n[1] != "The functions run again" {
		t.Errorf("%q", f.notices)
	}
}

func TestRestartDuringADeployment(t *testing.T) {
	f := setup(t)
	f.must(f.Create(t.Context(), "m-lan", "hook", hello("one"), nil))
	for _, want := range []State{Deploying, Failed} {
		begun := make(chan struct{})
		f.box.block["check"] = begun
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan struct{})
		f.waiting()
		go func() { defer close(ended); f.deployNext(ctx, "m-lan") }()
		<-begun
		stop()
		<-ended
		f.restart()
		if got := f.view("hook").State; got != want {
			t.Fatalf("%s, want %s", got, want)
		}
	}
	delete(f.box.block, "check")
	f.must(f.Deploy(t.Context(), "hook"))
	f.step()
	f.expect("hook", Ready, 2, "one")
}

func TestDeleteDuringADeployment(t *testing.T) {
	f := setup(t)
	f.must(f.Create(t.Context(), "m-lan", "hook", hello("one"), nil))
	begun := make(chan struct{})
	f.box.block["check"] = begun
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); f.Run(ctx) }()
	<-begun
	f.box.mu.Lock()
	delete(f.box.block, "check")
	f.box.mu.Unlock()
	f.must(f.Delete(t.Context(), "hook"))
	f.must(f.Create(t.Context(), "m-lan", "hook", hello("new"), nil))
	for end := time.Now().Add(10 * time.Second); f.view("hook").State != Ready && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-ended
	f.expect("hook", Ready, 1, "new")

	// A machine that does not answer keeps the function in the list, so that its person can try again.
	f.box.away = errors.New("Incus does not answer")
	if f.Delete(t.Context(), "hook") == nil || !f.Exists("hook") {
		t.Error("the function is gone without its machine")
	}
	f.box.away = nil
	f.must(f.Delete(t.Context(), "hook"))
}

func TestDatabaseThatIsFull(t *testing.T) {
	f := setup(t)
	f.must(f.Create(t.Context(), "m-lan", "hook", hello("one"), nil))
	f.store.refuse = `"state":"ready"`
	f.step()
	if v := f.view("hook"); v.State != Failed || !strings.Contains(v.Deployments[0].Error, "the disk is full") {
		t.Errorf("%+v", v)
	}
	f.store.refuse = ""
	f.must(f.Deploy(t.Context(), "hook"))
	f.step()
	f.expect("hook", Ready, 2, "one")
}

func TestDoors(t *testing.T) {
	f := setup(t)
	f.limits.Count = -1
	f.must(f.Create(t.Context(), "m-lan", "hook", hello("one"), nil))
	if err := f.OpenView(t.Context(), "hook"); err != errNotLive {
		t.Error(err)
	}
	f.must(f.SetPorts(t.Context(), "hook", []int{project.FunctionPort})) // before there is anything
	f.step()
	doors := func() []project.Door { return f.box.boxes["m-lan"].doors }
	if d := doors(); len(d) != 1 || !d[0].IsOpen || d[0].IsSeen {
		t.Errorf("%+v", d)
	}
	f.must(f.OpenView(t.Context(), "hook"))
	f.must(f.SetPorts(t.Context(), "hook", nil))
	if d := doors(); len(d) != 1 || d[0].IsOpen || !d[0].IsSeen {
		t.Errorf("%+v", d)
	}
	before := len(f.box.steps)
	f.must(f.OpenView(t.Context(), "hook"))
	if len(f.box.steps) != before {
		t.Error("the same doors were set again")
	}
	for _, name := range []string{"a", "b", "c"} {
		f.must(f.Create(t.Context(), "m-lan", name, hello("x"), nil))
		f.step()
		f.must(f.OpenView(t.Context(), name))
	}
	if d := doors(); len(d) != maxSeen || slices.ContainsFunc(d, func(d project.Door) bool { return d.Name == "hook" }) {
		t.Errorf("%+v", d)
	}
	f.must(f.Delete(t.Context(), "a"))
	if d := doors(); len(d) != maxSeen-1 {
		t.Errorf("%+v", d)
	}
}

func TestCalls(t *testing.T) {
	f := setup(t)
	value := "secret-value"
	c := hello("one")
	c.Schedules = []Schedule{{Cron: "* * * * *", Path: "/daily"}}
	f.must(f.Create(t.Context(), "m-lan", "hook", c, map[string]*string{"KEY": &value}))
	if _, err := f.Try(t.Context(), "hook", "GET", "/", "", ""); err != errNotLive {
		t.Error(err)
	}
	if len(f.entries()) != 0 {
		t.Error("a schedule without a version")
	}
	f.step()
	a, err := f.Try(t.Context(), "hook", "POST", "/a?b=1", "text/plain", "body")
	if err != nil || a != (Answer{200, "hi", 13}) {
		t.Errorf("%+v %v", a, err)
	}
	if got := f.box.steps[len(f.box.steps)-1]; got != "call hook POST /a?b=1 text/plain 45 visit 1048576" {
		t.Errorf("%q", got)
	}
	for _, bad := range [][2]string{{"HEAD", "/"}, {"GET", "x"}, {"GET", "/a b"}, {"GET", "/\n"}} {
		if _, err := f.Try(t.Context(), "hook", bad[0], bad[1], "", ""); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := f.Try(t.Context(), "hook", "GET", "/", "a\r\nb: c", ""); err == nil {
		t.Error("accepted a type with two lines")
	}

	f.notices = nil
	key := f.entries()[0].Key
	f.runSchedule(t.Context(), key)
	if got := f.box.steps[len(f.box.steps)-1]; !strings.HasPrefix(got, "call hook POST /daily ") || !strings.Contains(got, " schedule ") {
		t.Errorf("%q", got)
	}
	f.box.answer = "500 0.1\noh"
	f.runSchedule(t.Context(), key)
	f.runSchedule(t.Context(), key)
	f.box.fail["call"] = exit(88)
	f.runSchedule(t.Context(), key)
	delete(f.box.fail, "call")
	f.box.answer = "204 0.1\n"
	f.runSchedule(t.Context(), key)
	f.runSchedule(t.Context(), "gone 0")
	f.runSchedule(t.Context(), "hook 7")
	if len(f.notices) != 2 || !strings.Contains(f.notices[0], "status 500") || !strings.Contains(f.notices[1], "works again") {
		t.Errorf("%q", f.notices)
	}
	runs := f.view("hook").LastRuns
	if len(runs) != 6 || runs[0].Status != 204 || runs[1].Error != exits[88] || runs[1].Status != 0 || runs[5].By != "try" {
		t.Errorf("%+v", runs)
	}

	text, err := f.Output(t.Context(), "hook")
	if err != nil || text != "hello ***\n" {
		t.Errorf("%q %v", text, err)
	}
	f.person("m-lan").asked = maxAsked
	if _, err := f.Output(t.Context(), "hook"); err != errBusy {
		t.Error(err)
	}
}

func (f *fixture) git(args ...string) {
	f.t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		f.t.Skip("needs git")
	}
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
		f.must(errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)))
	}
	f.git("add", "-A")
	f.git("commit", "-q", "-m", "Change it")
}

func TestFunctionsFromRepositories(t *testing.T) {
	unixtest.Needs(t, "ulimit, for git")
	f := setup(t)
	f.repo = t.TempDir()
	f.git("init", "-q", "-b", "main")
	f.push(map[string]string{"index.mjs": "one", "api/main.py": "api", "api/requirements.txt": "requests"})
	f.restart()

	c := Config{Runtime: Node, Repository: "someone/hook", Branch: "main"}
	if err := f.Create(t.Context(), "m-lan", "hook", Config{Runtime: Node, Repository: "someone/hook", Branch: "none"}, nil); err == nil || !strings.Contains(err.Error(), "no branch none") {
		t.Error(err)
	}
	f.must(f.Create(t.Context(), "m-lan", "hook", c, nil))
	f.step()
	f.expect("hook", Ready, 1, "one")
	if d := f.view("hook").Deployments[0]; len(d.Commit) != 40 || d.Message != "Change it" {
		t.Errorf("%+v", d)
	}
	if len(f.box.builds) != 0 {
		t.Error("built without a need")
	}
	f.step()
	f.expect("hook", Ready, 1, "one") // no new commit
	f.push(map[string]string{"index.mjs": "two", "package.json": "{}"})
	f.step()
	f.expect("hook", Ready, 2, "two")
	if len(f.box.builds) != 1 || !f.box.builds[0].IsFunction || f.box.builds[0].Person != "m-lan" || !strings.Contains(f.box.builds[0].Script, "npm ci") {
		t.Errorf("%+v", f.box.builds)
	}
	f.must(f.Deploy(t.Context(), "hook"))
	f.step()
	f.expect("hook", Ready, 3, "two")

	value := "it's"
	f.must(f.Create(t.Context(), "m-lan", "api", Config{Runtime: Python, Repository: "someone/hook", Branch: "main", Folder: "api", Private: true}, map[string]*string{"KEY": &value}))
	if v := f.view("api"); !strings.HasPrefix(v.Key, "ssh-ed25519 ") {
		t.Errorf("%+v", v)
	}
	f.step()
	f.expect("api", Ready, 1, "api")
	if s := f.box.builds[len(f.box.builds)-1].Script; !strings.Contains(s, `export KEY='it'\''s'`) || !strings.Contains(s, "pip install") {
		t.Errorf("%s", s)
	}

	// The keys and all settings come back from a backup.
	dir := t.TempDir()
	f.must(f.Export(dir))
	raw, err := os.ReadFile(filepath.Join(dir, "api", "key"))
	f.must(err)
	old := f.store
	key := f.view("api").Key
	f.Manager = nil
	f.store, f.box.boxes = &memory{}, map[string]*box{}
	f.restart()
	f.must(f.Restore(old, dir, func(name string) bool { return name == "hook" }))
	if f.Exists("hook") || f.view("api").Key != key {
		t.Errorf("%+v", f.List(""))
	}
	if again, err := os.ReadFile(f.keyFile("api")); err != nil || !bytes.Equal(raw, again) {
		t.Errorf("the key is not the same: %v", err)
	}
	f.step()
	f.expect("api", Ready, 1, "api")
	f.must(f.Restore(old, dir, func(string) bool { return false }))
	f.step()
	f.expect("hook", Ready, 1, "two")

	// Another repository gets another key, and pasted code none.
	moved := f.view("api").Config
	moved.Repository = "someone/else"
	f.must(f.Update(t.Context(), "api", moved))
	if got := f.view("api").Key; got == key || got == "" {
		t.Error("the same key for two repositories")
	}
	f.must(f.Update(t.Context(), "api", Config{Runtime: Python, Code: "pasted"}))
	f.step()
	f.expect("api", Ready, 2, "pasted")
	if _, err := os.Stat(f.keyFile("api")); !os.IsNotExist(err) || f.view("api").Key != "" {
		t.Error("the key is still there")
	}
}

func TestCodeThatIsTooLarge(t *testing.T) {
	l := &limited{from: strings.NewReader("12345"), left: 4}
	if _, err := io.ReadAll(l); err == nil || l.left >= 0 {
		t.Errorf("%v, %d", err, l.left)
	}
	l = &limited{from: strings.NewReader("12345"), left: 5}
	if all, err := io.ReadAll(l); err != nil || string(all) != "12345" {
		t.Errorf("%q %v", all, err)
	}
}

func TestRepositoriesDoNotFillTheVPS(t *testing.T) {
	unixtest.Needs(t, "ulimit, for git")
	f := setup(t)
	f.repo = t.TempDir()
	f.git("init", "-q", "-b", "main")
	f.push(map[string]string{"index.mjs": "one"})
	f.restart()
	c := Config{Runtime: Node, Repository: "someone/hook", Branch: "main"}
	f.must(f.Create(t.Context(), "m-lan", "hook", c, nil))
	if got := f.reader(f.functions[0]).(deploykey.Repository).MaxMB; got != 300 {
		t.Errorf("git may write %d MB", got)
	}
	if got := f.reader(function{Config: Config{Via: github.Via}}).(github.Reader).MaxMB; got != 300 {
		t.Errorf("git may write %d MB through the GitHub App", got)
	}

	f.space = func(string) (disk.Space, error) { return disk.Space{Available: 1 << 30}, nil }
	f.step()
	if d := f.view("hook").Deployments[0]; d.State != Failed || !strings.Contains(d.Error, "less than 2 GB") {
		t.Errorf("%+v", d)
	}
	f.space = func(string) (disk.Space, error) { return disk.Space{Available: 1 << 40}, nil }

	// While two others get their code, this one waits.
	var others []func()
	for _, id := range []string{"m-1", "m-2"} {
		done, err := f.fetches.Take(t.Context(), id, nil)
		f.must(err)
		others = append(others, done)
	}
	f.must(f.Deploy(t.Context(), "hook"))
	ended := make(chan struct{})
	go func() { defer close(ended); f.waiting(); f.deployNext(t.Context(), "m-lan") }()
	select {
	case <-ended:
		t.Errorf("three at once: %+v", f.view("hook").Deployments[0])
	case <-time.After(500 * time.Millisecond):
	}
	for _, done := range others {
		done()
	}
	<-ended
	f.expect("hook", Ready, 2, "one")

}
