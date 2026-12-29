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
