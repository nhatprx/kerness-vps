package detect

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func pack(t *testing.T, files map[string]string) io.Reader {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(files[name]))}
		if target, isLink := strings.CutPrefix(files[name], "-> "); isLink {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, target, 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			_, _ = io.WriteString(w, files[name])
		}
	}
	_ = w.Close()
	return &b
}

func TestLook(t *testing.T) {
	node := func(rest string) string { return `{"scripts":{"build":"b","start":"s"},` + rest + `}` }
	for name, tc := range map[string]struct {
		files map[string]string
		want  Answer
	}{
		"Next.js": {map[string]string{"package.json": node(`"dependencies":{"next":"^15.1.7","react":"19"},"engines":{"node":">=20"}`)},
			Answer{Kind: "railpack", Technology: "Next.js 15", BuildCommand: "npm run build", StartCommand: "npm run start"}},
		"Next.js as files": {map[string]string{"package.json": node(`"dependencies":{"next":"16.0.0"}`), "next.config.ts": `export default { output: 'export' }`, "pnpm-lock.yaml": ""},
			Answer{Kind: "static", Technology: "Next.js 16", BuildCommand: "pnpm run build", Output: "out"}},
		"React": {map[string]string{"package.json": `{"scripts":{"build":"vite build"},"dependencies":{"react":"19"},"devDependencies":{"vite":"^7"}}`, "index.html": "", "vite.config.ts": `build: { outDir: './build' }`},
			Answer{Kind: "static", Technology: "React with Vite", BuildCommand: "npm run build", Output: "build"}},
		"Vite with bun": {map[string]string{"package.json": node(`"devDependencies":{"vite":"^7"}`), "bun.lock": ""},
			Answer{Kind: "static", Technology: "Vite 7", BuildCommand: "npm run build", Output: "dist"}},
		"a server that serves what Vite makes": {map[string]string{"package.json": node(`"dependencies":{"express":"^5.1"},"devDependencies":{"vite":"^7"}`)},
			Answer{Kind: "railpack", Technology: "Express 5", BuildCommand: "npm run build", StartCommand: "npm run start"}},
		"Astro":             {map[string]string{"package.json": node(`"dependencies":{"astro":"5"}`)}, Answer{Kind: "static", Technology: "Astro 5", BuildCommand: "npm run build", Output: "dist"}},
		"Astro on a server": {map[string]string{"package.json": node(`"dependencies":{"astro":"5"}`), "astro.config.mjs": `output: "server"`}, Answer{Kind: "railpack", Technology: "Astro 5", BuildCommand: "npm run build", StartCommand: "npm run start"}},
		"Angular": {map[string]string{"package.json": node(`"dependencies":{"@angular/core":"^20.1"}`), "angular.json": `{"projects":{"shop":{"architect":{"build":{"builder":"@angular/build:application"}}}}}`},
			Answer{Kind: "static", Technology: "Angular 20", BuildCommand: "npm run build", Output: "dist/shop/browser"}},
		"Express":              {map[string]string{"package.json": `{"main":"index.js","dependencies":{"express":"5"}}`, ".nvmrc": "v22.3\n"}, Answer{Kind: "railpack", Technology: "Express 5", Version: "22.3", StartCommand: "node index.js"}},
		"a broken file":        {map[string]string{"package.json": `{`}, Answer{Kind: "railpack", Technology: "Node.js"}},
		"FastAPI":              {map[string]string{"requirements.txt": "FastAPI\n", ".python-version": "3.12"}, Answer{Kind: "railpack", Technology: "FastAPI", Version: "3.12"}},
		"Laravel":              {map[string]string{"composer.json": `{"require":{"php":"^8.2","laravel/framework":"^12.0"}}`, "package.json": "{}"}, Answer{Kind: "railpack", Technology: "Laravel 12", Version: "8.2"}},
		"PHP":                  {map[string]string{"index.php": ""}, Answer{Kind: "railpack", Technology: "PHP"}},
		"Spring Boot":          {map[string]string{"pom.xml": "<groupId>org.springframework.boot</groupId><java.version>21</java.version>"}, Answer{Kind: "railpack", Technology: "Spring Boot", Version: "21"}},
		"Go":                   {map[string]string{"go.mod": "module x\n\ngo 1.25.1\n"}, Answer{Kind: "railpack", Technology: "Go", Version: "1.25"}},
		".NET":                 {map[string]string{"shop.csproj": "<TargetFramework>net8.0</TargetFramework>"}, Answer{Kind: "railpack", Technology: ".NET 8", Version: "8.0"}},
		"HTML":                 {map[string]string{"index.html": ""}, Answer{Kind: "static", Technology: "HTML", Output: "."}},
		"HTML in public":       {map[string]string{"public/index.html": ""}, Answer{Kind: "static", Technology: "HTML", Output: "public"}},
		"nothing that we know": {map[string]string{"README.md": "x"}, Answer{}},
		"a Dockerfile first":   {map[string]string{"Dockerfile": "FROM x\nexpose 8080/tcp\n", "package.json": "{}"}, Answer{Kind: "docker", Technology: "Dockerfile", Port: 8080}},
		"Compose first":        {map[string]string{"compose.yml": "    ports:\n      - \"127.0.0.1:4000:80\"\n", "Dockerfile": ""}, Answer{Kind: "compose", Technology: "Docker Compose", Port: 4000}},
		"a port too large":     {map[string]string{"Dockerfile": "EXPOSE 99999"}, Answer{Kind: "docker", Technology: "Dockerfile"}},
	} {
		f, err := Read(pack(t, tc.files), ".")
		if err != nil {
			t.Fatal(err)
		}
		if tc.want.Port == 0 {
			tc.want.Port = 3000
		}
		tc.want.Variables = []string{}
		if got := f.Look(); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n%+v, want\n%+v", name, got, tc.want)
		}
	}
}

func TestFolders(t *testing.T) {
	files := map[string]string{"Dockerfile": "FROM x", "web/package.json": `{"scripts":{"build":"b"},"dependencies":{"astro":"5"}}`, "webs/x": "", "link": "-> web"}
	f, err := Read(pack(t, files), "web")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Look().BuildIn("web"); got.Kind != "static" || got.Output != "web/dist" || got.BuildCommand != "cd 'web' && npm install && npm run build" {
		t.Errorf("%+v", got)
	}
	if _, err := Read(pack(t, files), "we"); !errors.Is(err, ErrNoFolder) {
		t.Errorf("a folder that is not there: %v", err)
	}
	if f, err := Read(pack(t, files), "link"); err != nil || f.Look().Kind != "" {
		t.Errorf("a folder behind a link: %v", err)
	}
}

func TestVariablesComeWithoutValues(t *testing.T) {
	f, err := Read(pack(t, map[string]string{
		".env":         "REAL=secret",
		".env.example": "# comment\nDATABASE_URL=postgres://user:secret@x\nexport API_KEY = secret\n\nDATABASE_URL=again\nBAD-NAME=1\n=x\n",
	}), ".")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Look().Variables; !slices.Equal(got, []string{"DATABASE_URL", "API_KEY"}) {
		t.Errorf("%q", got)
	}
}

func TestLargeFilesAreNotRead(t *testing.T) {
	f, err := Read(pack(t, map[string]string{"package.json": strings.Repeat(" ", maxFile+1), "sub/package.json": "{}", "a/b/c/deep": ""}), ".")
	if err != nil || f.texts["package.json"] != "" || f.has("a/b/c/deep") || !f.has("sub/package.json") {
		t.Errorf("%v %d", err, len(f.texts))
	}
	if _, err := Read(strings.NewReader(strings.Repeat("x", 2048)), "."); err == nil {
		t.Error("read something that is no tar file")
	}
}

// Many small files that compress well cost a repository next to nothing, but would fill the memory of the dashboard.
func TestReadKeepsLittle(t *testing.T) {
	var code bytes.Buffer
	to := tar.NewWriter(&code)
	add := func(name, text string) {
		if err := errors.Join(to.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(text)), Mode: 0o644}), func() error { _, err := to.Write([]byte(text)); return err }()); err != nil {
			t.Fatal(err)
		}
	}
	add("package.json", `{"scripts":{"start":"node ."}}`)
	large := strings.Repeat(" ", maxFile)
	for i := range 100 {
		add(fmt.Sprintf("%d.csproj", i), large)
	}
	long := strings.Repeat("x", 100<<10)
	for i := range 100 {
		add(fmt.Sprint(i, long), "")
	}
	add("Dockerfile", "EXPOSE 80")
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
	files, err := Read(&code, ".")
	if err != nil {
		t.Fatal(err)
	}
	kept := 0
	for name, text := range files.texts {
		kept += len(name) + len(text)
	}
	if kept > 5<<20 {
		t.Errorf("%d MB stay in memory", kept>>20)
	}
	if !files.HasDockerfile() || files.texts["package.json"] == "" {
		t.Error("the files that count are missing")
	}
}
