package detect

import (
	"cmp"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Answer is how the code can be built, for a form that a person can still change.
type Answer struct {
	// Kind is "static" for files that need no program to serve them, "railpack", "docker" or "compose" for an app, and ""
	// when nobody can tell.
	Kind       string `json:"kind"`
	Technology string `json:"technology"` // for people, such as "Next.js 15"
	Version    string `json:"version"`    // of the language, if the code asks for one
	// BuildCommand and StartCommand are what runs if nobody changes it, "" when only the build itself finds that out.
	BuildCommand string   `json:"buildCommand"`
	StartCommand string   `json:"startCommand"`
	Output       string   `json:"output"` // the folder with the files of a static site
	Port         int      `json:"port"`
	Variables    []string `json:"variables"` // the names in an example file
}

const (
	usualPort    = 3000
	maxVariables = 100
	maxCommand   = 200
)

// packages is what counts of a package.json.
type packages struct {
	Main         string            `json:"main"`
	Manager      string            `json:"packageManager"`
	Scripts      map[string]string `json:"scripts"`
	Dependencies map[string]string `json:"dependencies"`
	Development  map[string]string `json:"devDependencies"`
	Engines      map[string]string `json:"engines"`
}

func (p packages) version(name string) string {
	return cmp.Or(p.Dependencies[name], p.Development[name])
}
func (p packages) has(name string) bool { return p.version(name) != "" }

// Look says how the code is built.
func (f Files) Look() Answer {
	a := Answer{Port: usualPort, Variables: f.variables()}
	switch file := f.ComposeFile(); {
	case file != "":
		a.Kind, a.Technology, a.Port = "compose", "Docker Compose", cmp.Or(published(f.texts[file]), usualPort)
	case f.HasDockerfile():
		a.Kind, a.Technology, a.Port = "docker", "Dockerfile", cmp.Or(exposed(f.texts["Dockerfile"]), usualPort)
	default:
		f.language(&a)
	}
	return a
}

// language goes in the order of Railpack, so that the name fits what it does.
func (f Files) language(a *Answer) {
	a.Kind = "railpack"
	text := func(name string) string { return strings.ToLower(f.texts[name]) }
	switch python := text("requirements.txt") + text("pyproject.toml") + text("Pipfile"); {
	case f.has("composer.json", "index.php"):
		var c struct {
			Require map[string]string `json:"require"`
		}
		_ = json.Unmarshal([]byte(f.texts["composer.json"]), &c)
		a.Technology, a.Version = "PHP", number(c.Require["php"])
		if v := c.Require["laravel/framework"]; v != "" {
			a.Technology = named("Laravel", v)
		} else if v := c.Require["symfony/framework-bundle"]; v != "" {
			a.Technology = named("Symfony", v)
		}
	case f.has("go.mod", "go.work", "main.go"):
		a.Technology, a.Version = "Go", found(goVersion, f.texts["go.mod"])
	case f.has("gradlew", "pom.xml"):
		build := text("pom.xml") + text("build.gradle") + text("build.gradle.kts")
		a.Technology, a.Version = "Java", found(javaVersion, build)
		switch {
		case strings.Contains(build, "org.springframework.boot"):
			a.Technology = "Spring Boot"
		case strings.Contains(build, "io.quarkus"):
			a.Technology = "Quarkus"
		}
	case f.has("Cargo.toml"):
		a.Technology = "Rust"
	case f.has("Gemfile"):
		a.Technology, a.Version = "Ruby", number(f.texts[".ruby-version"])
		if strings.Contains(text("Gemfile"), `"rails"`) || strings.Contains(text("Gemfile"), `'rails'`) {
			a.Technology = "Ruby on Rails"
		}
	case f.has("mix.exs"):
		a.Technology = "Elixir"
		if strings.Contains(text("mix.exs"), ":phoenix") {
			a.Technology = "Phoenix"
		}
	case f.has("requirements.txt", "pyproject.toml", "Pipfile", "main.py", "app.py", "manage.py"):
		a.Technology, a.Version = "Python", cmp.Or(number(f.texts[".python-version"]), found(pythonVersion, python))
		for _, one := range [][2]string{{"django", "Django"}, {"fastapi", "FastAPI"}, {"flask", "Flask"}, {"streamlit", "Streamlit"}} {
			if strings.Contains(python, one[0]) {
				a.Technology = one[1]
				break
			}
		}
	case f.has("deno.json", "deno.jsonc"):
		a.Technology = "Deno"
	case len(f.fits("*.csproj")) > 0:
		a.Technology, a.Version = ".NET", found(dotnetVersion, f.texts[f.fits("*.csproj")[0]])
		a.Technology = strings.TrimSpace(a.Technology + " " + strings.TrimSuffix(a.Version, ".0"))
	case f.has("package.json"):
		f.node(a)
	case f.has("gleam.toml"):
		a.Technology = "Gleam"
	case f.has("CMakeLists.txt", "meson.build"):
		a.Technology = "C++"
	case f.has("build.zig"):
		a.Technology = "Zig"
	case f.has("index.html"):
		a.Kind, a.Technology, a.Output = "static", "HTML", "."
	case f.has("public/index.html"):
		a.Kind, a.Technology, a.Output = "static", "HTML", "public"
	case f.has("start.sh"):
		a.Technology = "Shell script"
	default:
		a.Kind = ""
	}
}

// frameworks of JavaScript by their package, the more special ones first. With an output, their build makes nothing but
// files, unless node finds a reason why not.
var frameworks = []struct{ name, label, output string }{
	{"next", "Next.js", ""},
	{"nuxt", "Nuxt", ""},
	{"@tanstack/react-start", "TanStack Start", ""},
	{"@remix-run/react", "Remix", ""},
	{"@react-router/dev", "React Router", ""},
	{"@sveltejs/kit", "SvelteKit", ""},
	{"@nestjs/core", "NestJS", ""},
	{"astro", "Astro", "dist"},
	{"@docusaurus/core", "Docusaurus", "build"},
	{"gatsby", "Gatsby", "public"},
	{"@11ty/eleventy", "Eleventy", "_site"},
	{"react-scripts", "React", "build"},
	{"@angular/core", "Angular", ""},
	{"vite", "Vite", "dist"},
}

// servers are packages of programs that answer visitors themselves.
var servers = []struct{ name, label string }{
	{"express", "Express"}, {"fastify", "Fastify"}, {"hono", "Hono"}, {"koa", "Koa"}, {"@hapi/hapi", "hapi"}, {"socket.io", "Socket.IO"},
}

func (f Files) node(a *Answer) {
	var p packages
	_ = json.Unmarshal([]byte(f.texts["package.json"]), &p) // one that is broken says nothing
	a.Technology, a.Version = "Node.js", cmp.Or(number(f.texts[".nvmrc"]), number(f.texts[".node-version"]), exact(p.Engines["node"]))
	run := f.manager(p)
	if run == "bun" {
		a.Technology, a.Version = "Bun", ""
	}
	if p.Scripts["build"] != "" {
		a.BuildCommand = run + " run build"
	}
	switch {
	case p.Scripts["start"] != "":
		a.StartCommand = run + " run start"
	case p.Main != "" && len(p.Main) <= maxCommand && plain.MatchString(p.Main):
		a.StartCommand = "node " + p.Main
	}
	server := ""
	for _, one := range servers {
		if p.Dependencies[one.name] != "" {
			server = named(one.label, p.Dependencies[one.name])
			break
		}
	}
	for _, one := range frameworks {
		if !p.has(one.name) {
			continue
		}
		output := one.output
		config := ""
		for _, name := range f.fits("*.config.*") {
			if strings.HasPrefix(name, strings.TrimPrefix(one.name, "@")+".") {
				config = f.texts[name]
			}
		}
		switch one.name {
		case "vite":
			if server != "" { // a server of its own that Vite only helps to build
				a.Technology = server
				return
			}
			if set := found(outDir, config); set != "" {
				output = set
			}
		case "next":
			if exported.MatchString(config) {
				output = "out"
			}
		case "astro":
			if serverOutput.MatchString(config) || strings.Contains(config, "adapter:") {
				output = ""
			}
		case "@angular/core":
			output = f.angular(p)
		}
		a.Technology = named(one.label, p.version(one.name))
		if one.name == "vite" {
			for _, view := range [][2]string{{"react", "React"}, {"vue", "Vue"}, {"svelte", "Svelte"}, {"solid-js", "Solid"}, {"preact", "Preact"}} {
				if p.has(view[0]) {
					a.Technology = view[1] + " with Vite"
					break
				}
			}
		} else if one.name == "react-scripts" {
			a.Technology = named("React", p.version("react"))
		}
		if output != "" && a.BuildCommand != "" && isFolder(output) {
			a.Kind, a.Output, a.StartCommand = "static", output, ""
			if run == "bun" { // which the machine for builds of sites does not have
				a.BuildCommand = "npm run build"
			}
		}
		return
	}
	if server != "" {
		a.Technology = server
	}
}

func (f Files) manager(p packages) string {
	if name, _, _ := strings.Cut(p.Manager, "@"); slices.Contains([]string{"npm", "pnpm", "yarn", "bun"}, name) {
		return name
	}
	switch {
	case f.has("pnpm-lock.yaml"):
		return "pnpm"
	case f.has("bun.lock", "bun.lockb"):
		return "bun"
	case f.has("yarn.lock"):
		return "yarn"
	}
	return "npm"
}

// angular returns the output folder of the only project. With server-side rendering there is none.
func (f Files) angular(p packages) string {
	var c struct {
		Projects map[string]struct {
			Architect map[string]struct {
				Builder string `json:"builder"`
			} `json:"architect"`
		} `json:"projects"`
	}
	if p.has("@angular/ssr") || json.Unmarshal([]byte(f.texts["angular.json"]), &c) != nil || len(c.Projects) != 1 {
		return ""
	}
	for name, one := range c.Projects {
		if strings.HasSuffix(one.Architect["build"].Builder, ":application") {
			return "dist/" + name + "/browser"
		}
		return "dist/" + name
	}
	return ""
}

// BuildIn changes an answer about a folder of a repository, because a static site is always built from the whole of it.
func (a Answer) BuildIn(folder string) Answer {
	if folder == "." || a.Kind != "static" {
		return a
	}
	a.Output = path.Join(folder, a.Output)
	if a.BuildCommand != "" {
		manager, _, _ := strings.Cut(a.BuildCommand, " ")
		a.BuildCommand = "cd '" + strings.ReplaceAll(folder, "'", `'\''`) + "' && " + manager + " install && " + a.BuildCommand
	}
	return a
}

var (
	goVersion     = regexp.MustCompile(`(?m)^go (\d+\.\d+)`)
	javaVersion   = regexp.MustCompile(`(?:<java\.version>|<maven\.compiler\.release>|<maven\.compiler\.source>|<release>|languageversion\.of\()\s*(\d+)`)
	pythonVersion = regexp.MustCompile(`(?:requires-python|python_version|python_full_version)\s*=\s*["'][=~^>]*\s*(\d\.\d+)`)
	dotnetVersion = regexp.MustCompile(`<TargetFramework>net(\d+\.\d+)`)
	outDir        = regexp.MustCompile(`outDir\s*:\s*["'\x60](?:\./)?([^"'\x60]+)["'\x60]`)
	exported      = regexp.MustCompile(`output\s*:\s*["'\x60]export["'\x60]`)
	serverOutput  = regexp.MustCompile(`output\s*:\s*["'\x60](server|hybrid)["'\x60]`)
	plain         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	digits        = regexp.MustCompile(`\d+(\.\d+){0,2}`)
	wholeNumber   = regexp.MustCompile(`^[v=^~ ]*(\d+(?:\.\d+){0,2})(?:\.x)?$`)
	expose        = regexp.MustCompile(`(?mi)^\s*EXPOSE\s+(\d{1,5})\b`)
	portOfCompose = regexp.MustCompile(`(?m)^\s*-\s*["']?(?:[0-9.]+:)?(\d{1,5}):\d{1,5}(?:/tcp)?["']?\s*(?:#.*)?$`)
	variable      = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]{0,99})\s*=`)
)

func found(pattern *regexp.Regexp, text string) string {
	if m := pattern.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// number is the first version in a text, such as "8.2" in "^8.2 || ^8.3".
func number(text string) string { return digits.FindString(text[:min(len(text), 100)]) }

// exact is a version, or "" for a text that allows several ones, such as ">=18". The newest that fits is better then.
func exact(text string) string { return found(wholeNumber, strings.TrimSpace(text)) }

// named adds the main number of a version to a name.
func named(name, version string) string {
	main, _, _ := strings.Cut(number(version), ".")
	return strings.TrimSpace(name + " " + main)
}

func isFolder(name string) bool {
	return len(name) <= maxCommand && plain.MatchString(strings.TrimPrefix(strings.TrimPrefix(name, "."), "_")) && !strings.Contains(name, "..") && path.Clean(name) == name
}

func port(text string) int {
	n, _ := strconv.Atoi(text)
	if n > 65535 {
		return 0
	}
	return n
}

func exposed(dockerfile string) int    { return port(found(expose, dockerfile)) }
func published(composeFile string) int { return port(found(portOfCompose, composeFile)) }

// variables are the names in the example of a file with variables. Its values stay out: some people put real ones there.
func (f Files) variables() []string {
	names := []string{}
	files := []string{}
	for name := range f.texts {
		if example.MatchString(strings.ToLower(name)) {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	for _, file := range files {
		for line := range strings.Lines(f.texts[file]) {
			name := found(variable, line)
			if name != "" && !slices.Contains(names, name) && len(names) < maxVariables {
				names = append(names, name)
			}
		}
	}
	return names
}

var example = regexp.MustCompile(`^(` + examples + `)$`)
