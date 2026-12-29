package poolsetup

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"vps-control/internal/unixtest"
)

type entry struct {
	name, content string
	kind          byte
}

func file(name, content string) entry { return entry{name, content, tar.TypeReg} }

func releaseOf(version string, more ...entry) []entry {
	return append([]entry{{"pax_global_header", "", tar.TypeXGlobalHeader}, {"src/", "", tar.TypeDir},
		file("package.json", `{"version":"`+version+`"}`), file("src/server/server.mjs", "server"), file("engine/a.js", "a"), file("assets/logo.svg", "logo")}, more...)
}

func pack(t *testing.T, entries []entry) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: 0o6777, Size: int64(len(e.content))}
		switch e.kind {
		case tar.TypeSymlink, tar.TypeLink:
			h.Linkname, h.Size = "/etc/passwd", 0
		case tar.TypeXGlobalHeader:
			h = &tar.Header{Typeflag: e.kind, PAXRecords: map[string]string{"comment": "commit"}}
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			w.Write([]byte(e.content))
		}
	}
	w.Close()
	return out.Bytes()
}

// vps is a folder that stands for the VPS, with a systemctl that only takes notes.
type vps struct {
	t *testing.T
	Installer
	dir    string
	calls  []string
	starts bool
	noNode bool
}

func newVPS(t *testing.T) *vps {
	unixtest.Needs(t, "disk.Sync and the exchange of two folders")
	dir := t.TempDir()
	v := &vps{t: t, dir: dir, starts: true}
	for _, name := range []string{"inbox/" + Folder, "opt", "data"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	v.Installer = Installer{
		inbox: filepath.Join(dir, "inbox"), program: filepath.Join(dir, "opt", "agent-pool"), unit: filepath.Join(dir, "unit"), status: filepath.Join(dir, "status"),
		data:  []string{filepath.Join(dir, "data")},
		fonts: fstest.MapFS{"assets/questrial-latin-400-normal-a-MLHEiy.woff2": {Data: []byte("font")}},
		run: func(_ context.Context, name string, args ...string) error {
			v.calls = append(v.calls, strings.Join(append([]string{filepath.Base(name)}, args...), " "))
			if name == "/usr/bin/node" && v.noNode {
				return errors.New("no node")
			}
			return nil
		},
		answers: func(context.Context) bool { return v.starts },
	}
	return v
}

func (v *vps) put(name string, content []byte) {
	v.t.Helper()
	if err := os.WriteFile(filepath.Join(v.inbox, Folder, name), content, 0o600); err != nil {
		v.t.Fatal(err)
	}
}

func (v *vps) ask(request string, entries []entry) error {
	v.t.Helper()
	v.calls = nil
	if entries != nil {
		v.put(codeFile, pack(v.t, entries))
	}
	v.put(requestFile, []byte(request))
	err := v.Run(v.t.Context())
	if _, left := os.Lstat(filepath.Join(v.inbox, Folder, requestFile)); left == nil {
		v.t.Error("the request is still there")
	}
	var s status
	raw, _ := os.ReadFile(v.status)
	if json.Unmarshal(raw, &s) != nil || s.Step != "" || (err == nil) != (s.Error == "") {
		v.t.Errorf("status %s after %v", raw, err)
	}
	return err
}

func (v *vps) installed() string {
	raw, _ := os.ReadFile(filepath.Join(v.program, "package.json"))
	return string(raw)
}

func (v *vps) expect(version string) {
	v.t.Helper()
	if got := v.installed(); !strings.Contains(got, version) || version == "" && got != "" {
		v.t.Errorf("installed %q, want %q", got, version)
	}
	if left, _ := filepath.Glob(filepath.Join(v.dir, "opt", "*.new")); len(left) > 0 {
		v.t.Errorf("left over: %v", left)
	}
	if _, err := os.Lstat(filepath.Join(v.program, trial)); err == nil {
		v.t.Error("still on trial")
	}
}

const doInstall = `{"action":"install"}`

func TestInstallUpdateRemove(t *testing.T) {
	v := newVPS(t)
	if err := v.ask(doInstall, releaseOf("1.0.0")); err != nil {
		t.Fatal(err)
	}
	v.expect("1.0.0")
	for name, want := range map[string]string{"run.mjs": "Runs Agent Pool", "node_modules/@fontsource/questrial/files/questrial-latin-400-normal.woff2": "font", "engine/a.js": "a"} {
		raw, err := os.ReadFile(filepath.Join(v.program, name))
		if err != nil || !strings.Contains(string(raw), want) {
			t.Errorf("%s: %q, %v", name, raw, err)
		}
	}
	if info, err := os.Stat(filepath.Join(v.program, "engine/a.js")); err != nil || info.Mode() != 0o644 {
		t.Errorf("mode %v, %v: the download must not choose it", info.Mode(), err)
	}
	if !slices.Contains(v.calls, "systemctl enable -q agent-pool.service") || !slices.Contains(v.calls, "systemctl restart agent-pool.service") {
		t.Errorf("%q", v.calls)
	}

	if err := v.ask(doInstall, releaseOf("1.1.0")); err != nil {
		t.Fatal(err)
	}
	v.expect("1.1.0")

	if err := v.ask(`{"action":"remove"}`, nil); err != nil {
		t.Fatal(err)
	}
	v.expect("")
	if _, err := os.Stat(v.data[0]); err != nil {
		t.Error("the accounts are gone, though they were to stay")
	}
	if _, err := os.Stat(v.unit); err == nil || !slices.Contains(v.calls, "systemctl disable --now agent-pool.service") {
		t.Errorf("the service is still there: %q", v.calls)
	}
	if err := v.ask(`{"action":"remove","deleteAccounts":true}`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(v.data[0]); err == nil {
		t.Error("the accounts are still there")
	}
}

func TestVersionThatDoesNotStart(t *testing.T) {
	v := newVPS(t)
	v.starts = false
	if err := v.ask(doInstall, releaseOf("1.0.0")); err == nil || !strings.Contains(err.Error(), "is taken away") {
		t.Errorf("first: %v", err)
	}
	v.expect("")
	v.starts = true
	if err := v.ask(doInstall, releaseOf("1.0.0")); err != nil {
		t.Fatal(err)
	}
	v.starts = false
	if err := v.ask(doInstall, releaseOf("1.1.0")); err == nil || !strings.Contains(err.Error(), "from before is back") {
		t.Errorf("update: %v", err)
	}
	v.expect("1.0.0")
	if !slices.Contains(v.calls, "systemctl --no-block restart agent-pool.service") {
		t.Errorf("the old version was not started: %q", v.calls)
	}
}

// Killed at any command, the work stops there: nothing of the program itself runs after that.
func TestKilledAnywhere(t *testing.T) {
	for _, first := range []bool{true, false} {
		for at := range 10 {
			v := newVPS(t)
			want := ""
			if !first {
				want = "1.0.0"
				if err := v.ask(doInstall, releaseOf("1.0.0")); err != nil {
					t.Fatal(err)
				}
				os.WriteFile(v.unit, []byte("old unit"), 0o644)
			}
			healthy, left := v.run, at
			killed := false
			die := func() {
				if left--; left < 0 && !killed {
					killed = true
					panic("killed")
				}
			}
			v.run = func(ctx context.Context, name string, args ...string) error {
				die()
				return healthy(ctx, name, args...)
			}
			v.answers = func(context.Context) bool { die(); return true }
			v.put(codeFile, pack(t, releaseOf("1.1.0")))
			v.put(requestFile, []byte(doInstall))
			func() {
				defer func() { _ = recover() }()
				_ = v.Run(t.Context())
			}()
			if !killed {
				v.expect("1.1.0")
				if at < 4 {
					t.Errorf("only %d commands", at)
				}
				continue
			}
			v.Recover(t.Context())
			v.expect(want)
			if raw, _ := os.ReadFile(v.unit); first == (len(raw) > 0) || !first && string(raw) != "old unit" {
				t.Errorf("killed at %d: the service is %q", at, raw)
			}
			if raw, _ := os.ReadFile(v.status); !strings.Contains(string(raw), "cut short") {
				t.Errorf("status %s", raw)
			}
			v.Recover(t.Context()) // changes nothing any more
			v.expect(want)
		}
	}
}

func TestRefusedDownloads(t *testing.T) {
	v := newVPS(t)
	if err := v.ask(doInstall, releaseOf("1.0.0")); err != nil {
		t.Fatal(err)
	}
	for name, entries := range map[string][]entry{
		"a link":           releaseOf("6.6.6", entry{"src/link", "", tar.TypeSymlink}),
		"a hard link":      releaseOf("6.6.6", entry{"src/link", "", tar.TypeLink}),
		"a device":         releaseOf("6.6.6", entry{"src/dev", "", tar.TypeChar}),
		"outside":          releaseOf("6.6.6", file("../../unit", "x")),
		"outside, hidden":  releaseOf("6.6.6", file("src/../../../unit", "x")),
		"absolute":         releaseOf("6.6.6", file("/etc/x", "x")),
		"another folder":   releaseOf("6.6.6", file("node_modules/x", "x")),
		"another name":     releaseOf("6.6.6", file("srcs/x", "x")),
		"our own mark":     releaseOf("6.6.6", file(trial, "x")),
		"the same twice":   releaseOf("6.6.6", file("package.json", "x")),
		"another program":  {file("package.json", `{"version":"6.6.6"}`)},
		"nothing":          {},
		"a file as folder": releaseOf("6.6.6", file("engine/a.js/b", "x")),
	} {
		if err := v.ask(doInstall, entries); err == nil {
			t.Errorf("%s was accepted", name)
		}
		v.expect("1.0.0")
		if slices.ContainsFunc(v.calls, func(call string) bool { return strings.Contains(call, "restart") }) {
			t.Errorf("%s: %q", name, v.calls)
		}
	}
	v.put(codeFile, []byte("not a tar file, but long enough to be read as one"+strings.Repeat("x", 2000)))
	if err := v.ask(doInstall, nil); err == nil {
		t.Error("rubbish was accepted")
	}
	v.expect("1.0.0")
}

func TestRefusedRequests(t *testing.T) {
	v := newVPS(t)
	for _, request := range []string{"secret", `{"action":"secret"}`, `{"action":"install","program":"/etc"}`, strings.Repeat(" ", maxRequest) + doInstall} {
		if err := v.ask(request, releaseOf("1.0.0")); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%.40q: %v", request, err)
		}
		v.expect("")
	}
	// Links lead root to files that the dashboard may not read.
	secret := filepath.Join(v.dir, "secret")
	os.WriteFile(secret, []byte(doInstall), 0o600)
	link := filepath.Join(v.inbox, Folder, requestFile)
	os.Symlink(secret, link)
	if err := v.Run(t.Context()); err == nil || len(v.calls) > 0 {
		t.Errorf("a link: %v %q", err, v.calls)
	}
	os.Remove(link)
	code := filepath.Join(v.inbox, Folder, codeFile)
	os.Remove(code)
	os.WriteFile(secret, pack(t, releaseOf("1.0.0")), 0o600)
	os.Symlink(secret, code)
	if err := v.ask(doInstall, nil); err == nil {
		t.Error("a link to the code was followed")
	}
	// The same with the folder itself.
	os.Rename(filepath.Join(v.inbox, Folder), filepath.Join(v.dir, "elsewhere"))
	os.Symlink(filepath.Join(v.dir, "elsewhere"), filepath.Join(v.inbox, Folder))
	os.WriteFile(filepath.Join(v.dir, "elsewhere", requestFile), []byte(`{"action":"remove","deleteAccounts":true}`), 0o600)
	if err := v.Run(t.Context()); err == nil {
		t.Error("a folder outside was used")
	}
	if _, err := os.Stat(v.data[0]); err != nil {
		t.Error("the accounts are gone")
	}
}

func TestNoRequest(t *testing.T) {
	v := newVPS(t)
	if err := v.Run(t.Context()); err != nil || len(v.calls) > 0 {
		t.Errorf("%v %q", err, v.calls)
	}
	os.RemoveAll(v.inbox) // a VPS where the dashboard never ran
	if err := v.Run(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestNodeThatIsTooOld(t *testing.T) {
	v := newVPS(t)
	v.noNode = true
	if err := v.ask(doInstall, releaseOf("1.0.0")); err == nil || !strings.Contains(err.Error(), "Node.js 22.15") {
		t.Error(err)
	}
	v.expect("")
}

// systemd ends the installer with a signal when it takes too long, which cancels ctx.
func TestStoppedWhileTrying(t *testing.T) {
	v := newVPS(t)
	if err := v.ask(doInstall, releaseOf("1.0.0")); err != nil {
		t.Fatal(err)
	}
	note := v.run
	v.run = func(ctx context.Context, name string, args ...string) error {
		if ctx.Err() != nil { // like exec.CommandContext
			return ctx.Err()
		}
		return note(ctx, name, args...)
	}
	ctx, cancel := context.WithCancel(t.Context())
	v.answers = func(context.Context) bool { cancel(); return false }
	v.put(codeFile, pack(t, releaseOf("1.1.0")))
	v.put(requestFile, []byte(doInstall))
	if v.Run(ctx) == nil {
		t.Error("no error")
	}
	v.Recover(t.Context()) // ExecStopPost of the unit
	v.expect("1.0.0")
	if !slices.Contains(v.calls, "systemctl --no-block restart agent-pool.service") {
		t.Errorf("the version that failed still runs: %q", v.calls)
	}
}
