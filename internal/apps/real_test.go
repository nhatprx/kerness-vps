package apps

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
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

// builder builds in the same computer that is thrown away. The real one needs Incus.
type builder struct{ commands }

func (builder) Turn(context.Context, string, func()) (func(), error)            { return func() {}, nil }
func (builder) ForgetCache(context.Context, string) error                       { return nil }
func (builder) CleanAppBuilds(context.Context, func(project string) bool) error { return nil }
func (b builder) BuildApp(ctx context.Context, _ string, log io.Writer, use func(project.Runner) error) error {
	if err := b.Run(ctx, "", nil, log, log, "rm", "-rf", "/build"); err != nil {
		return err
	}
	return use(func(ctx context.Context, in io.Reader, out, log io.Writer, command ...string) error {
		return b.Run(ctx, "", in, out, log, command...)
	})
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
	f.Manager.machine, f.Manager.builder = r.Machine, builder{commands(words)}
	if real, ok := r.Machine.(*project.Manager); ok {
		f.Manager.builder = real
	}
	f.machine, f.builds = nil, nil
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

// samples are small apps of the kinds that have to work without a Dockerfile, with what they show at "/".
var samples = []struct {
	name, technology, shows string
	files                   map[string]string
}{
	{"node", "Express 5", "node shop.example", map[string]string{
		"package.json": `{"scripts":{"start":"node index.js"},"dependencies":{"express":"^5.1.0"}}`,
		"index.js":     `require("express")().get("/", (_, res) => res.send("node " + process.env.NEXT_PUBLIC_SITE)).listen(process.env.PORT)`,
	}},
	{"react", "React with Vite", "/assets/index-", map[string]string{
		"package.json":   `{"scripts":{"build":"vite build"},"dependencies":{"react":"^19.0.0","react-dom":"^19.0.0"},"devDependencies":{"vite":"^7.0.0"}}`,
		"index.html":     `<div id="root"></div><script type="module" src="/main.js"></script>`,
		"main.js":        `import { createRoot } from "react-dom/client"; createRoot(document.getElementById("root")).render("react " + import.meta.env.VITE_SITE)`,
		"vite.config.js": "export default {}",
	}},
	{"next", "Next.js 15", "next shop.example", map[string]string{
		"package.json":  `{"scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"^15.5.0","react":"^19.0.0","react-dom":"^19.0.0"}}`,
		"app/layout.js": "export default function Layout({ children }) { return <html><body>{children}</body></html> }",
		"app/page.js":   "export default function Page() { return <p>{`next ${process.env.NEXT_PUBLIC_SITE}`}</p> }",
	}},
	{"python", "FastAPI", "python", map[string]string{
		"requirements.txt": "fastapi\nuvicorn\n",
		"main.py":          "from fastapi import FastAPI\napp = FastAPI()\n@app.get(\"/\")\ndef root():\n    return \"python\"\n",
	}},
	{"php", "PHP", "php 8", map[string]string{"index.php": `<?php echo "php ", PHP_VERSION;`}},
	{"java", "Spring Boot", "java", map[string]string{
		"pom.xml": `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>
<parent><groupId>org.springframework.boot</groupId><artifactId>spring-boot-starter-parent</artifactId><version>3.5.0</version></parent>
<groupId>demo</groupId><artifactId>demo</artifactId><version>1</version><properties><java.version>21</java.version></properties>
<dependencies><dependency><groupId>org.springframework.boot</groupId><artifactId>spring-boot-starter-web</artifactId></dependency></dependencies>
<build><plugins><plugin><groupId>org.springframework.boot</groupId><artifactId>spring-boot-maven-plugin</artifactId></plugin></plugins></build></project>`,
		"src/main/java/demo/App.java": `package demo;
import org.springframework.boot.*; import org.springframework.boot.autoconfigure.*; import org.springframework.web.bind.annotation.*;
@SpringBootApplication @RestController public class App {
  @GetMapping("/") String root() { return "java"; }
  public static void main(String[] args) { SpringApplication.run(App.class, args); }
}`,
	}},
	{"dotnet", ".NET 8", "dotnet", map[string]string{
		"shop.csproj": `<Project Sdk="Microsoft.NET.Sdk.Web"><PropertyGroup><TargetFramework>net8.0</TargetFramework><ImplicitUsings>enable</ImplicitUsings></PropertyGroup></Project>`,
		"Program.cs":  `var app = WebApplication.Create(args); app.MapGet("/", () => "dotnet"); app.Run();`,
	}},
}

// TestRealRailpack builds the samples that APPS_RAILPACK names, one after the other in the same app.
func TestRealRailpack(t *testing.T) {
	wanted, image := strings.Fields(os.Getenv("APPS_RAILPACK")), os.Getenv("APPS_PROJECT")
	if len(wanted) == 0 || image == "" {
		t.Skip("needs APPS_RAILPACK, APPS_PROJECT and Incus, on a computer that is thrown away")
	}
	projects := realProject(t, image)
	r := realMachine{projects}
	f := setup(t)
	f.Manager.machine, f.Manager.builder, f.machine, f.builds = projects, projects, nil, nil
	t.Cleanup(func() {
		if err := projects.CleanAppBuilds(context.WithoutCancel(t.Context()), func(string) bool { return false }); err != nil {
			t.Error(err)
		}
	})
	site, hidden := "shop.example", "a-secret-that-nobody-sees"
	f.must(f.Save(t.Context(), "shop", shop, map[string]*string{"NEXT_PUBLIC_SITE": &site, "VITE_SITE": &site, "API_KEY": &hidden}))
	version := 0
	for _, one := range samples {
		if !slices.Contains(wanted, one.name) {
			continue
		}
		f.git("rm", "-r", "-q", "--ignore-unmatch", ".")
		f.push(one.files)
		// What everybody on the VPS can read, during the whole build.
		watching, stop := context.WithCancel(t.Context())
		seen := make(chan bool)
		go func() {
			found := false
			for watching.Err() == nil {
				out, _ := exec.Command("ps", "axww", "-o", "args").Output()
				found = found || strings.Contains(string(out), hidden)
				time.Sleep(100 * time.Millisecond)
			}
			seen <- found
		}()
		version++
		begin := time.Now()
		f.step()
		stop()
		if <-seen {
			t.Errorf("%s: a variable was in the list of processes", one.name)
		}
		d := f.last(Ready, version, version)
		log, _ := f.Log("shop", version)
		if d.Kind != Railpack || !strings.Contains(log, "Found "+one.technology) || strings.Contains(log, hidden) {
			t.Errorf("%s: %+v\n%s", one.name, d, log)
		}
		page := r.sh(t, "curl -s -m 5 http://127.0.0.1:3000/")
		if !strings.Contains(page, one.shows) {
			t.Errorf("%s shows %q", one.name, page)
		}
		if one.name == "react" {
			if script := r.sh(t, "curl -s http://127.0.0.1:3000$(curl -s http://127.0.0.1:3000/ | grep -o '/assets/[^\"]*js')"); !strings.Contains(script, site) {
				t.Error("the build of Vite did not get its variable")
			}
		}
		t.Logf("%s is live after %.0f s", one.name, time.Since(begin).Seconds())
	}
	// Once more: from the cache, and visitors notice nothing.
	f.push(nil)
	stop, begin := r.visit(t), time.Now()
	f.step()
	f.last(Ready, version+1, version+1)
	if seen := stop(); seen.failed > 0 {
		t.Errorf("visitors got no answer: %v", seen)
	}
	t.Logf("the same once more is live after %.0f s", time.Since(begin).Seconds())
}
