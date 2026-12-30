package apps

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"vps-control/internal/project"
)

// commands is a computer that is thrown away. APPS_MACHINE is what comes before a program that runs there, for example
// "docker exec -i NAME", or "env" for this computer.
type commands []string

func (commands) IsRunning(context.Context, string) (bool, error) { return true, nil }

func (r commands) Run(ctx context.Context, _ string, in io.Reader, out, log io.Writer, command ...string) error {
	all := append(append([]string{}, r...), command...)
	cmd := exec.CommandContext(ctx, all[0], all[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = in, out, log, 5*time.Second
	return cmd.Run()
}

type realMachine struct{ Machine }

func (r realMachine) sh(t *testing.T, script string) string {
	t.Helper()
	var out, log strings.Builder
	if err := r.Run(t.Context(), "shop", nil, &out, &log, "sh", "-c", script); err != nil {
		t.Fatalf("%s: %v\n%s%s", script, err, out.String(), log.String())
	}
	return strings.TrimSpace(out.String())
}

// visits counts what visitors got who asked all the time. A slow computer makes longest longer, also when all is well.
type visits struct {
	good, failed int
	longest      time.Duration // between two good answers
}

func (v visits) String() string {
	return fmt.Sprintf("%d visits, %d of them failed, at most %v between two good answers", v.good+v.failed, v.failed, v.longest)
}

// visit asks the app all the time, until stop.
func (r realMachine) visit(t *testing.T) (stop func() visits) {
	r.sh(t, "rm -f /tmp/enough")
	var out strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.Run(t.Context(), "shop", nil, &out, nil, "timeout", "600", "sh", "-c", `while [ ! -f /tmp/enough ]; do s=$(curl -s -m 2 -o /dev/null -w '%{http_code}' http://127.0.0.1:3000/); echo "$(date +%s%3N) $s"; sleep 0.02; done`)
	}()
	time.Sleep(time.Second)
	return func() visits {
		time.Sleep(time.Second)
		r.sh(t, "touch /tmp/enough")
		<-done
		v, last := visits{}, int64(0)
		for line := range strings.Lines(out.String()) {
			at, code, _ := strings.Cut(strings.TrimSpace(line), " ")
			if now, _ := strconv.ParseInt(at, 10, 64); code == "200" {
				if last > 0 {
					v.longest = max(v.longest, time.Duration(now-last)*time.Millisecond)
				}
				last, v.good = now, v.good+1
			} else if code != "" {
				v.failed++
			}
		}
		if v.good < 10 {
			t.Fatalf("only %d answers:\n%.2000s", v.good, out.String())
		}
		return v
	}
}

func (f *fixture) realStep(state State, version, live int) {
	f.t.Helper()
	begin := time.Now()
	f.step()
	d := f.last(state, version, live)
	waited := "nothing before"
	if d.WaitedMS != nil {
		waited = fmt.Sprintf("%d ms", *d.WaitedMS)
	}
	f.t.Logf("deployment %d: %s after %.1f s, the dashboard says that visitors waited: %s %s", d.Number, d.State, time.Since(begin).Seconds(), waited, d.Error)
}

const page = "FROM busybox:1.37\nCOPY index.html /www/\nCMD [\"sh\", \"-c\", \"exec httpd -f -p $PORT -h /www\"]\n"

// realProject makes a project as the dashboard does, with what APPS_PROJECT names, for example "debian/13".
func realProject(t *testing.T, image string) *project.Manager {
	projects := project.New(project.Socket, func() uint64 { return 4 << 30 })
	if err := projects.Create(t.Context(), "shop", image, project.Limits{CPU: 2, MemoryGB: 3, DiskGB: 15}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := projects.Delete(context.WithoutCancel(t.Context()), "shop"); err != nil {
			t.Error(err)
		}
	})
	return projects
}

// TestReal runs the script for real. It installs Docker in the machine if there is none, and leaves its data there.
func TestReal(t *testing.T) {
	words, image := strings.Fields(os.Getenv("APPS_MACHINE")), os.Getenv("APPS_PROJECT")
	r := realMachine{commands(words)}
	restart := func() {}
	switch {
	case image != "":
		projects := realProject(t, image)
		r.Machine = projects
		restart = func() {
			t.Helper()
			if err := projects.Restart(t.Context(), "shop"); err != nil {
				t.Fatal(err)
			}
			begin := time.Now()
			r.sh(t, "for i in $(seq 240); do ! curl -s -m 2 -o /dev/null http://127.0.0.1:3000/ || exit 0; sleep 0.5; done; exit 1")
			t.Logf("after a restart of the project the app answers within %.0f s", time.Since(begin).Seconds())
		}
	case len(words) == 0:
		t.Skip("needs APPS_PROJECT and Incus, or APPS_MACHINE, a computer that is thrown away")
	}
	f := setup(t)
	f.open(f.dir)
	f.machine = nil
	f.Manager.machine = r.Machine
	shows := func(want string) {
		t.Helper()
		if got := r.sh(t, "curl -s -m 5 http://127.0.0.1:3000/ || true"); got != want {
			t.Fatalf("visitors see %q, want %q", got, want)
		}
	}

	f.push(map[string]string{"Dockerfile": page, "index.html": "one"})
	nasty := "a'b\"c\\d$e ${HOME} `x`\nsecond \\n line"
	f.must(f.Save(t.Context(), "shop", shop, map[string]*string{"NASTY": &nasty}))
	f.realStep(Ready, 1, 1)
	shows("one")
	if got := r.sh(t, "docker exec vps-app-1-app-1 printenv NASTY"); got != nasty {
		t.Errorf("the variable is %q", got)
	}
	f.push(map[string]string{"index.html": "two"})
	stop := r.visit(t)
	f.realStep(Ready, 2, 2)
	seen := stop()
	if t.Logf("Dockerfile, a new version: %v", seen); seen.failed > 0 {
		t.Error("visitors got no answer during the change")
	}
	shows("two")
	r.sh(t, "docker exec vps-app-2-app-1 sh -c 'echo kept >/data/file'")

	f.push(map[string]string{"Dockerfile": "FROM busybox:1.37\nRUN echo this is why; exit 3\n"})
	stop = r.visit(t)
	f.realStep(Failed, 3, 2)
	t.Logf("Dockerfile, a build that fails: %v", stop())
	if log, _ := f.Log("shop", 3); !strings.Contains(log, "this is why") {
		t.Errorf("the log does not say why:\n%s", log)
	}
	f.push(map[string]string{"Dockerfile": "FROM busybox:1.37\nCMD [\"sh\", \"-c\", \"echo cannot start; exit 1\"]\n"})
	stop = r.visit(t)
	f.realStep(Failed, 4, 2)
	t.Logf("Dockerfile, a version that ends at once: %v", stop())
	if log, _ := f.Log("shop", 4); !strings.Contains(log, "cannot start") {
		t.Errorf("the log does not have the output of the app:\n%s", log)
	}
	f.push(map[string]string{"Dockerfile": "FROM busybox:1.37\nCMD [\"sleep\", \"1000\"]\n"})
	f.realStep(Failed, 5, 2)
	shows("two")

	stop = r.visit(t)
	f.must(f.GoTo(t.Context(), "shop", 1))
	f.settle()
	f.last(Ready, 1, 1)
	t.Logf("Dockerfile, going back: %v", stop())
	shows("one")
	if got := r.sh(t, "docker exec vps-app-1-app-1 cat /data/file"); got != "kept" {
		t.Errorf("the data: %q", got)
	}

	for kind := range strings.FieldsSeq(os.Getenv("APPS_DATABASES")) {
		begin := time.Now()
		f.must(f.AddDatabase(t.Context(), "shop", kind))
		f.settle()
		if d := f.Get("shop").Databases; d[len(d)-1].State != Running {
			t.Fatalf("%s: %+v", kind, d)
		}
		t.Logf("%s runs after %.0f s", kind, time.Since(begin).Seconds())
		a, _ := f.get("shop")
		e := engines[kind]
		ask := map[string]string{
			"postgres": `psql "$URL" -tAc "select 41+1"`, "mysql": `mysql --ssl-mode=REQUIRED -h vps-mysql -u app -p"$PASSWORD" app -Ne "select 41+1"`,
			"redis": `redis-cli -u "$URL" eval "return 42" 0`,
		}[kind]
		script := fmt.Sprintf(`docker run --rm --network vps-app -e URL=%q -e PASSWORD=%q %s sh -c %s 2>/dev/null`, a.variables()[e.variable], a.Databases[a.database(kind)].Password, e.service["image"], "'"+ask+"'")
		if got := r.sh(t, script); got != "42" {
			t.Errorf("%s answers %q", kind, got)
		}
		if got := r.sh(t, "docker ps --filter name=vps-db- --format '{{.Ports}}'"); strings.Contains(got, "->") {
			t.Errorf("%s has an open port: %s", kind, got)
		}
		if got := r.sh(t, "docker exec $(docker ps -q --filter label=com.docker.compose.project=vps-app-1 --filter label=com.docker.compose.project=vps-app-2 | head -1) true 2>/dev/null; ps axww -o args"); strings.Contains(got, a.Databases[a.database(kind)].Password) {
			t.Errorf("the password of %s is in the list of processes", kind)
		}
		f.last(Ready, 1, 1)
	}
	shows("one")

	compose := "services:\n  web:\n    build: .\n    ports: ['3000:80']\n    environment: {PORT: '80', SAYS: '${NASTY}'}\n    volumes: ['./files:/files', 'named:/named']\n  other:\n    image: busybox:1.37\n    command: ['sleep', '1000']\n    stop_grace_period: 1s\nvolumes: {named: {}}\n"
	f.push(map[string]string{"compose.yaml": compose, "Dockerfile": page, "index.html": "three"})
	first := f.Get("shop").Last() + 1
	f.realStep(Ready, first, first)
	shows("three")
	r.sh(t, "docker exec vps-app-web-1 sh -c 'echo kept >/files/file; echo kept >/named/file'")
	restart()
	shows("three")
	if got := r.sh(t, "docker exec vps-app-web-1 printenv SAYS"); got != nasty {
		t.Errorf("the variable is %q", got)
	}
	f.push(map[string]string{"index.html": "four"})
	stop = r.visit(t)
	f.realStep(Ready, first+1, first+1)
	t.Logf("Compose, a new version: %v", stop())
	if d := f.Get("shop").Deployments[0]; d.WaitedMS == nil || *d.WaitedMS == 0 {
		t.Error("the dashboard says that nobody waited, which nobody can know")
	}
	shows("four")
	if got := r.sh(t, "docker exec vps-app-web-1 cat /files/file /named/file"); got != "kept\nkept" {
		t.Errorf("the data: %q", got)
	}
	f.push(map[string]string{"compose.yaml": "services: [\n"})
	stop = r.visit(t)
	f.realStep(Failed, first+2, first+1)
	t.Logf("Compose, a file that is wrong: %v", stop())
	f.push(map[string]string{"compose.yaml": compose, "Dockerfile": "FROM busybox:1.37\nCMD [\"false\"]\n"})
	stop = r.visit(t)
	f.realStep(Failed, first+3, first+1)
	t.Logf("Compose, a version that ends at once: %v", stop())
	shows("four")
	stop = r.visit(t)
	f.must(f.GoTo(t.Context(), "shop", first))
	f.settle()
	f.last(Ready, first, first)
	t.Logf("Compose, going back: %v", stop())
	shows("three")
	stop = r.visit(t)
	f.must(f.GoTo(t.Context(), "shop", 1))
	f.settle()
	f.last(Ready, 1, 1)
	t.Logf("from Compose to a Dockerfile: %v", stop())
	shows("one")

	restart()
	shows("one")
	// The same without systemd: the rules are gone.
	r.sh(t, "iptables -w -t nat -F VPS-APP; sh /var/lib/vps-app/app.sh boot")
	shows("one")
	if text, err := f.Output(t.Context(), "shop"); err != nil {
		t.Errorf("the output: %q, %v", text, err)
	}
	f.must(f.Disconnect(t.Context(), "shop"))
	shows("")
}
