package functions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-control/internal/project"
)

// thisComputer stands for the machine of everybody. It needs systemd, and is thrown away afterwards.
type thisComputer struct {
	Machine
	isMade bool
}

func (c *thisComputer) EnsureFunctions(context.Context, string, project.Limits, io.Writer) (isNew bool, err error) {
	isNew, c.isMade = !c.isMade, true
	return isNew, nil
}
func (*thisComputer) DeleteFunctions(context.Context, string) error { return nil }
func (*thisComputer) CleanFunctionBuilds(context.Context) error     { return nil }
func (*thisComputer) PeopleWithFunctions(context.Context) ([]string, error) {
	return []string{real1}, nil
}
func (*thisComputer) SetFunctionDoors(context.Context, string, []project.Door) error { return nil }
func (*thisComputer) RunInFunctions(ctx context.Context, _ string, in io.Reader, out, log io.Writer, command ...string) error {
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = in, out, log, 5*time.Second
	return cmd.Run()
}

const (
	real1 = "m-real-functions-one"
	real2 = "m-real-functions-two"
)

const realCode = `
import { readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { connect } from 'node:net'
const tries = what => { try { return String(what()).slice(0, 200) } catch (error) { return error.code } }
const sleep = ms => new Promise(done => setTimeout(done, ms))
const knock = to => new Promise(done => connect(to).on('connect', function () { this.destroy(); done('open') }).on('error', error => done(error.code)).setTimeout(3000, function () { this.destroy(); done('timeout') }))
export default async request => {
  const url = new URL(request.url)
  switch (url.pathname) {
    case '/env': return Response.json(process.env)
    case '/trigger': return new Response(request.headers.get('kerness-trigger') ?? 'nobody')
    case '/say': console.log('I say ' + url.searchParams.get('what') + ' and ' + process.env.NASTY); return 'said'
    case '/memory': { const all = []; while (true) { all.push(Buffer.alloc(8 << 20, 1)); await sleep(1) } }
    case '/loop': while (true);
    case '/slow': await sleep(1500); return 'slow'
    case '/echo': return new Response(request.method + ' ' + await request.text())
    case '/knock': return new Response(await knock(url.searchParams.has('path') ? { path: url.searchParams.get('path') } : { host: url.searchParams.get('host'), port: Number(url.searchParams.get('port')) }))
    case '/write': return tries(() => { writeFileSync(url.searchParams.get('path'), 'x'); return 'written' })
    case '/cache': return [readdirSync(process.env.NODE_COMPILE_CACHE).length, tries(() => { writeFileSync(process.env.NODE_COMPILE_CACHE + '/x', 'x'); return 'written' })].join(' ')
    case '/walls': return Response.json({
      others: tries(() => readdirSync('/srv/functions')), code: tries(() => readdirSync('/srv/functions/snake')), secrets: tries(() => readdirSync('/etc/kerness-functions')),
      own: tries(() => writeFileSync(new URL('x', import.meta.url), 'x')), etc: tries(() => writeFileSync('/etc/x', 'x')), shadow: tries(() => readFileSync('/etc/shadow')),
      environments: tries(() => readdirSync('/proc').filter(id => +id && id !== String(process.pid)).filter(id => { try { readFileSync('/proc/' + id + '/environ'); return true } catch { return false } }).length),
      user: process.getuid(), tmp: tries(() => { writeFileSync('/tmp/x', 'x'); return 'ok' }),
    })
  }
  return 'VERSION'
}`

const realPython = `
import os, sys
def handler(request):
    if request.path == "/cache":
        try: open(sys.pycache_prefix + "/x", "w").close()
        except OSError as error: return f"{len(os.listdir(sys.pycache_prefix))} {error.strerror}"
        return "written"
    return "snake " + os.environ.get("WHO", "")
`

// TestReal has functions in a real machine. FUNCTIONS_FOR_REAL is "incus" for one as people have it, which needs a VPS, or
// "systemd" for this computer.
func TestReal(t *testing.T) {
	kind := os.Getenv("FUNCTIONS_FOR_REAL")
	if kind == "" {
		t.Skip("needs FUNCTIONS_FOR_REAL, and a computer that is thrown away")
	}
	f := setup(t)
	f.limits = Limits{Count: -1, Limits: project.Limits{CPU: 1, MemoryGB: 1, DiskGB: 5}}
	var machine Machine = &thisComputer{}
	isReal := kind == "incus"
	if isReal {
		machine = project.New(project.Socket, func() uint64 { return 8 << 30 })
		t.Cleanup(func() {
			for _, id := range []string{real1, real2} {
				if err := machine.DeleteFunctions(context.Background(), id); err != nil {
					t.Error(err)
				}
			}
			if left, err := machine.PeopleWithFunctions(context.Background()); err != nil || slices.Contains(left, real1) {
				t.Errorf("%v %v", left, err)
			}
		})
	}
	restart := func() {
		f.restart()
		f.machine = machine
	}
	restart()

	sh := func(id, script string) string {
		t.Helper()
		var out strings.Builder
		if err := machine.RunInFunctions(t.Context(), id, nil, &out, &out, "sh", "-c", script); err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out.String())
		}
		return strings.TrimSpace(out.String())
	}
	deploy := func(name string) View {
		t.Helper()
		begin := time.Now()
		f.step()
		v := f.view(name)
		t.Logf("deployment %d of %s: %s after %.1f s %s", v.Deployments[0].Number, name, v.State, time.Since(begin).Seconds(), v.Deployments[0].Error)
		if v.State != Ready {
			log, _ := f.Log(name, v.Deployments[0].Number)
			t.Fatalf("%s\n%s", log, f.notices)
		}
		return v
	}
	client := func(name string) *http.Client {
		t.Helper()
		f.must(f.OpenView(t.Context(), name))
		return &http.Client{Timeout: time.Minute, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if isReal {
				return new(net.Dialer).DialContext(ctx, "unix", project.ViewSocket(name, project.FunctionPort))
			}
			return new(net.Dialer).DialContext(ctx, "unix", "/run/kerness-functions/"+name+".visit.sock")
		}}}
	}
	visit := func(c *http.Client, path string) (int, string, error) {
		r, err := http.NewRequest("GET", "http://function"+path, nil)
		f.must(err)
		r.Header.Set("Kerness-Trigger", "schedule")
		answer, err := c.Do(r)
		if err != nil {
			return 0, "", err
		}
		defer answer.Body.Close()
		body, err := io.ReadAll(answer.Body)
		return answer.StatusCode, string(body), err
	}
	expect := func(c *http.Client, path string, status int, want string) {
		t.Helper()
		code, body, err := visit(c, path)
		if err != nil || code != status || !strings.Contains(body, want) {
			t.Errorf("%s: %d %q %v, want %d %q", path, code, body, err, status, want)
		}
	}

	nasty := "a \"b\" 'c' $HOME `id` \\n %h ;#\nsecond \\\n\ttiếng Việt ${X}"
	c := Config{Runtime: Node, Code: strings.Replace(realCode, "VERSION", "one", 1), Timeout: 3, MemoryMB: 128, Concurrency: 50, Schedules: []Schedule{{Cron: "0 0 1 1 *", Path: "/trigger"}}}
	f.must(f.Create(t.Context(), real1, "hook", c, map[string]*string{"NASTY": &nasty}))
	deploy("hook")
	who := "one"
	f.must(f.Create(t.Context(), real1, "snake", Config{Runtime: Python, Code: realPython}, map[string]*string{"WHO": &who}))
	deploy("snake")
	hook, snake := client("hook"), client("snake")

	// The first call, which starts the function, and one more.
	for name, c := range map[string]*http.Client{"hook": hook, "snake": snake} {
		want := map[string]string{"hook": "one", "snake": "snake one"}[name]
		var first, second []string
		for range 5 {
			sh(real1, "systemctl stop fn-"+name+".service")
			begin := time.Now()
			expect(c, "/", 200, want)
			first = append(first, fmt.Sprint(time.Since(begin).Milliseconds()))
			if begin = time.Now(); true {
				expect(c, "/", 200, want)
			}
			second = append(second, fmt.Sprint(time.Since(begin).Milliseconds()))
			if took := time.Since(begin); took > 5*time.Second {
				t.Errorf("a call took %v", took)
			}
		}
		t.Logf("%s: the first call took %s ms, the next one %s ms, and it uses %s bytes of memory", name, strings.Join(first, " "), strings.Join(second, " "), sh(real1, "systemctl show -P MemoryCurrent fn-"+name+".service"))
	}

	_, raw, _ := visit(hook, "/env")
	env := map[string]string{}
	_ = json.Unmarshal([]byte(raw), &env)
	if env["NASTY"] != nasty {
		t.Errorf("the variable is %q, want %q", env["NASTY"], nasty)
	}
	for name := range env {
		if strings.HasPrefix(name, "KERNESS_") || strings.HasPrefix(name, "LISTEN_") {
			t.Errorf("the function sees %s", name)
		}
	}
	_, walls, _ := visit(hook, "/walls")
	t.Log(walls)
	var wall map[string]any
	f.must(json.Unmarshal([]byte(walls), &wall))
	for what, want := range map[string][]any{"others": {"hook"}, "code": {"ENOENT"}, "secrets": {"EACCES"}, "own": {"EROFS", "EACCES"}, "etc": {"EROFS", "EACCES"}, "shadow": {"EACCES"}, "environments": {"0"}, "tmp": {"ok"}} {
		if !slices.Contains(want, wall[what]) {
			t.Errorf("%s is %v, want %v", what, wall[what], want)
		}
	}
	if user, _ := wall["user"].(float64); user < 1000 {
		t.Errorf("runs as %v", user)
	}

	// What a call writes never runs in another one: the cache is only from the check.
	expect(hook, "/cache", 200, "1 E")
	expect(snake, "/cache", 200, " Read-only")
	if left := sh(real1, "ls -d /var/cache/fn* /var/cache/private/fn* 2>/dev/null || true; ls -d /srv/functions/hook/*.cache"); left != "/srv/functions/hook/1.cache" {
		t.Errorf("caches: %s", left)
	}

	// Only the VPS gets to the doors, also to that of another function and that of a schedule. And no function has a port.
	expect(hook, "/trigger", 200, "nobody")
	for _, door := range []string{"hook.visit", "hook.schedule", "snake.visit", "snake.schedule"} {
		sh(real1, "test -S /run/kerness-functions/"+door+".sock")
		if code, body, err := visit(hook, "/knock?path=/run/kerness-functions/"+door+".sock"); code != 200 || body != "EACCES" {
			t.Errorf("a function at the door %s: %q %v", door, body, err)
		}
	}
	if ports := sh(real1, "systemctl show -P Listen fn-hook.socket fn-snake.socket | grep -v '^/run/kerness-functions/.*Stream.$' || true"); ports != "" {
		t.Errorf("more doors: %s", ports)
	}
	f.runSchedule(t.Context(), f.entries()[0].Key)
	if r := f.view("hook").LastRuns[0]; r.By != "schedule" || r.Status != 200 || r.Error != "" {
		t.Errorf("%+v", r)
	}
	a, err := f.Try(t.Context(), "hook", "PUT", "/echo?a=[1]&b={2}", "text/plain", "'some'\n\"body\"")
	if err != nil || a.Status != 200 || a.Body != "PUT 'some'\n\"body\"" {
		t.Errorf("%+v %v", a, err)
	}
	t.Logf("a call from the page took %d ms", a.MS)

	expect(hook, "/say?what=hello", 200, "said")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		text, err := f.Output(t.Context(), "hook")
		f.must(err)
		if strings.Contains(text, "I say hello and") {
			if strings.Contains(text, "second \\") {
				t.Errorf("the output shows a variable: %s", text)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no output: %s", text)
		}
	}

	// What goes wrong in one call does not stay.
	if code, body, err := visit(hook, "/memory"); err == nil && code == 200 {
		t.Errorf("more memory than it may have: %d %q", code, body)
	}
	expect(hook, "/", 200, "one")
	expect(snake, "/", 200, "snake one")
	begin := time.Now()
	if code, body, err := visit(hook, "/loop"); err == nil && code == 200 {
		t.Errorf("a loop: %d %q", code, body)
	}
	if took := time.Since(begin); took > 10*time.Second {
		t.Errorf("a loop went on for %v", took)
	}
	expect(hook, "/", 200, "one")

	// Visitors notice nothing of a new version, not even those who are being answered.
	var good, bad, isNew atomic.Int64
	var all sync.WaitGroup
	visiting, enough := context.WithCancel(t.Context())
	for i := range 8 {
		all.Go(func() {
			for visiting.Err() == nil {
				path := "/"
				if i%2 == 0 {
					path = "/slow"
				}
				code, body, err := visit(hook, path)
				if code != 200 {
					bad.Add(1)
					t.Logf("%s: %d %q %v", path, code, body, err)
					continue
				}
				good.Add(1)
				if body == "two" {
					isNew.Add(1)
				}
			}
		})
	}
	time.Sleep(time.Second)
	c.Code = strings.Replace(realCode, "VERSION", "two", 1)
	f.must(f.Update(t.Context(), "hook", c))
	deploy("hook")
	c.Timeout = 5
	f.must(f.Update(t.Context(), "hook", c))
	deploy("hook")
	time.Sleep(2 * time.Second)
	enough()
	all.Wait()
	t.Logf("%d visits during two new versions, %d of the new one, %d failed", good.Load(), isNew.Load(), bad.Load())
	if bad.Load() > 0 || isNew.Load() == 0 {
		t.Error("visitors noticed the new version")
	}

	// What does not start changes nothing.
	for code, want := range map[string]string{
		"export default 1": exits[87], "nonsense(": exits[87], "while (true);": exits[86],
		"const all = []; while (true) all.push(Buffer.alloc(8 << 20, 1)); export default () => 1": exits[85],
	} {
		broken := c
		broken.Code = code
		f.must(f.Update(t.Context(), "hook", broken))
		f.step()
		d := f.view("hook").Deployments[0]
		log, _ := f.Log("hook", d.Number)
		if d.State != Failed || d.Error != want || want == exits[87] && !strings.Contains(log, "rror") {
			t.Errorf("%s: %+v\n%s", code, d, log)
		}
		expect(hook, "/", 200, "two")
	}
	f.must(f.Back("hook", 1))
	deploy("hook")
	expect(hook, "/", 200, "one")

	// The dashboard starts again, and then the machine does.
	before := sh(real1, "systemctl show -P MainPID fn-hook.service")
	restart()
	f.keepOne(t.Context(), real1)
	if f.view("hook").State != Ready || sh(real1, "systemctl show -P MainPID fn-hook.service") != before {
		t.Error("a restart of the dashboard changed something")
	}
	stale(t, steps{machine, real1, nil}, sh)
	if isReal {
		realMore(t, f, machine, sh, deploy, client, expect)
	}

	f.must(f.Delete(t.Context(), "snake"))
	if left := sh(real1, "ls /srv/functions /etc/kerness-functions /etc/systemd/system | grep snake || true; systemctl list-units --all --plain --no-legend '*snake*'"); left != "" {
		t.Errorf("left of a function: %s", left)
	}
	if _, _, err := visit(snake, "/"); err == nil {
		t.Error("a function answers that was deleted")
	}
	expect(hook, "/", 200, "one")
	if !isReal {
		_, err := steps{machine, real1, nil}.run(t.Context(), quickly, nil, "remove", "hook")
		f.must(err)
	}
}

// stale has steps that the dashboard has given up, and that go on while their function is removed.
func stale(t *testing.T, s steps, sh func(id, script string) string) {
	t.Helper()
	finished, err := pack(map[string]string{"index.mjs": realCode})
	if err != nil {
		t.Fatal(err)
	}
	raw := finished.Bytes()
	in, out := io.Pipe()
	var all sync.WaitGroup
	all.Go(func() {
		_, _ = s.run(t.Context(), quickly, in, "code", "late", "1")
		in.Close() // or writing to it would wait for ever
	})
	_, _ = out.Write(raw[:600])
	time.Sleep(500 * time.Millisecond)
	all.Go(func() { _, _ = s.run(t.Context(), quickly, bytes.NewReader(raw), "code", "late", "2") })
	time.Sleep(500 * time.Millisecond)
	all.Go(func() {
		if _, err := s.run(t.Context(), quickly, nil, "remove", "late"); err != nil {
			t.Error(err)
		}
	})
	time.Sleep(2 * time.Second)
	_, _ = out.Write(raw[600:])
	out.Close()
	all.Wait()
	if left := sh(real1, "ls -d /srv/functions/late* 2>/dev/null || true"); left != "" {
		t.Errorf("a step went on after the removal: %s", left)
	}

	// One that began before the removal, and gets its turn after it.
	all.Go(func() {
		sh(real1, "mkdir -p /run/kerness-steps; exec 9>>/run/kerness-steps/gone.lock; flock 9; sleep 2; echo x >/run/kerness-steps/gone.removed")
	})
	time.Sleep(time.Second)
	if _, err := s.run(t.Context(), quickly, bytes.NewReader(raw), "code", "gone", "1"); err == nil || err.Error() != exits[83] {
		t.Errorf("a step of a function that was removed: %v", err)
	}
	all.Wait()
}

// realMore is what needs Incus.
func realMore(t *testing.T, f *fixture, machine Machine, sh func(id, script string) string, deploy func(name string) View, client func(name string) *http.Client, expect func(c *http.Client, path string, status int, want string)) {
	hook := client("hook")
	if out, err := exec.Command("incus", "restart", "vps-control-functions-of-person-"+real1).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	begin := time.Now()
	for time.Since(begin) < time.Minute {
		if answer, err := hook.Get("http://function/"); err == nil {
			answer.Body.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	expect(hook, "/", 200, "one")
	t.Logf("after a restart of the machine it took %.1f s until the function answered", time.Since(begin).Seconds())

	f.repo = t.TempDir()
	f.git("init", "-q", "-b", "main")
	f.push(map[string]string{
		"node/index.ts":              "import { nanoid } from 'nanoid'\nimport { built } from './built.mjs'\nexport default (request: Request): string => `${built} ${nanoid().length}`\n",
		"node/package.json":          `{"type": "module", "scripts": {"build": "echo \"export const built = 'built'\" > built.mjs"}, "dependencies": {"nanoid": "5.1.5"}}`,
		"python/main.py":             "import idna\ndef handler(request):\n    return 'idna ' + idna.encode('tiếng').decode()\n",
		"python/requirements.txt":    "idna==3.10\n",
		"python/unused/package.json": "{}",
	})
	f.repository = repositoryAt(f.repo)
	f.must(f.Create(t.Context(), real1, "node", Config{Runtime: Node, Repository: "someone/all", Branch: "main", Folder: "node", Entry: "index.ts"}, nil))
	deploy("node")
	expect(client("node"), "/", 200, "built 21")
	f.must(f.Create(t.Context(), real1, "python", Config{Runtime: Python, Repository: "someone/all", Branch: "main", Folder: "python"}, nil))
	deploy("python")
	expect(client("python"), "/", 200, "idna xn--")

	// Somebody else has another machine, and neither gets to the other, nor to the VPS.
	c := Config{Runtime: Node, Code: strings.Replace(realCode, "VERSION", "two", 1), Timeout: 5, MemoryMB: 128, Concurrency: 50}
	f.must(f.Create(t.Context(), real2, "theirs", c, nil))
	deploy("theirs")
	theirs := client("theirs")
	expect(theirs, "/", 200, "two")
	address := sh(real1, "hostname -I | cut -d' ' -f1")
	gateway := sh(real2, "ip route | awk '/^default/ { print $3 }'")
	for _, to := range []string{"host=" + address + "&port=22", "host=" + gateway + "&port=22", "host=" + gateway + "&port=53"} {
		answer, err := theirs.Get("http://function/knock?" + to)
		f.must(err)
		body, _ := io.ReadAll(answer.Body)
		answer.Body.Close()
		t.Logf("%s: %s", to, body)
		if string(body) == "open" && !strings.HasSuffix(to, "port=53") {
			t.Errorf("a function gets to %s", to)
		}
	}
	expect(theirs, "/knock?host=registry.npmjs.org&port=443", 200, "open")
	f.must(f.Delete(t.Context(), "theirs"))
	if people, err := machine.PeopleWithFunctions(t.Context()); err != nil || slices.Contains(people, real2) {
		t.Errorf("%v %v", people, err)
	}
	readings, err := machine.(*project.Manager).FunctionReadings(t.Context())
	t.Logf("%+v %v", readings, err)
}
