package release

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The npm package can only have files of its own folder, so two of them are copies.
func TestCopiesInPackage(t *testing.T) {
	for original, copied := range map[string]string{"release.pub": "release.pub", "../../LICENSE": "LICENSE"} {
		want, err := os.ReadFile(original)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join("../../npm", copied)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("npm/%s is not the same as %s: %v", copied, original, err)
		}
	}
}

// What deploy/build.sh made has to be what the launcher asks for and starts. VPS_FILES is the folder with these files.
func TestLauncherStartsBuiltFiles(t *testing.T) {
	folder := os.Getenv("VPS_FILES")
	if folder == "" {
		t.Skip("VPS_FILES does not say where the files of deploy/build.sh are")
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]File{}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(folder, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = fileOf(string(raw))
	}
	keys, lines := newKeys(t, 1)
	list := mustSeal(t, Release{Version: "1.2.0", Notes: "New", Files: files}, keys[0])
	mux := http.NewServeMux()
	mux.HandleFunc("/latest/download/release.json", func(w http.ResponseWriter, _ *http.Request) { w.Write(list) })
	mux.Handle("/download/v1.2.0/", http.StripPrefix("/download/v1.2.0/", http.FileServer(http.Dir(folder))))
	server := httptest.NewServer(mux)
	defer server.Close()

	launcher, err := filepath.Abs("../../npm/launcher.js")
	if err != nil {
		t.Fatal(err)
	}
	const script = `import { pathToFileURL } from 'node:url'
const [launcher, key, base, cache, ...args] = process.argv.slice(1)
const { main } = await import(pathToFileURL(launcher))
process.exitCode = await main(args, { keys: [key], base, cache })`
	start := func(args ...string) (string, int) {
		options := []string{"--input-type=module", "-e", script, "--", launcher, strings.TrimSpace(lines[0]), server.URL, t.TempDir()}
		cmd := exec.CommandContext(t.Context(), "node", append(options, args...)...)
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}
	// An option that does not exist, so that vps-connect only says how to use it, and leaves this computer alone.
	if out, code := start("connect", "-x"); code != 2 || !strings.Contains(out, "vps-connect connect KEY_FILE.conf") {
		t.Errorf("vps-connect ended with %d: %s", code, out)
	}
	if _, ok := files[Program("vps-setup", runtime.GOOS, runtime.GOARCH)]; ok && runtime.GOOS != "windows" { // there it could ask for rights
		if out, code := start("/version"); code != 0 || strings.TrimSpace(out) == "" {
			t.Errorf("vps-setup ended with %d: %s", code, out)
		}
	}
}

// Otherwise the dashboard offers a release as an update to a newer change, and one click takes the change away again.
func TestDevBuildIsNewerThanReleases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The shell of Git for Windows would take its own curl")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("deploy/version.sh needs Node")
	}
	script, err := os.ReadFile("../../deploy/version.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, version, answer, want string }{
		{"no release yet", "1.0.0", base, "1.0.0"},
		{"the last one is out", "1.2.0", base + "/tag/v1.1.9", "1.2.0"},
		{"out already, and Git does not know", "1.0.0", base + "/tag/v1.0.0", "1.0.1"},
		{"compared as numbers", "1.10.0", base + "/tag/v1.9.0", "1.10.0"},
		{"an old clone", "1.9.0", base + "/tag/v1.10.3", "1.10.4"},
		{"another page", "1.0.0", "https://login.example/", "1.0.1"},
		{"no internet", "1.0.0", "", "1.0.1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			folder := t.TempDir()
			for name, text := range map[string]string{
				"deploy/version.sh": string(script),
				"package.json":      `{"version": "` + test.version + `"}`,
				// It only answers for the page that the dashboard goes by.
				"bin/curl": `#!/bin/sh
for last; do :; done
[ -n "$ANSWER" ] && [ "$last" = '` + base + `/latest' ] && printf %s "$ANSWER"
`,
			} {
				path := filepath.Join(folder, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), "sh", filepath.Join(folder, "deploy/version.sh"))
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(folder, "bin")+":"+os.Getenv("PATH"), "ANSWER="+test.answer)
			var warning strings.Builder
			cmd.Stderr = &warning
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%v: %s", err, &warning)
			}
			version := strings.TrimSpace(string(out))
			if !strings.HasPrefix(version, test.want+"-dev.") || !IsNewer(test.want, version) {
				t.Errorf("This is %q, and not a build before %s", version, test.want)
			}
			if _, tag, ok := strings.Cut(test.answer, "/tag/v"); ok && !IsNewer(version, tag) {
				t.Errorf("%s is not newer than %s", version, tag)
			}
			if known := strings.HasPrefix(test.answer, base); known != (warning.Len() == 0) {
				t.Errorf("It said: %q", &warning)
			}
		})
	}
}
