package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/unixtest"
)

const (
	oldVersion = "2026.12.01-0000"
	newVersion = "2026.12.02-0000"
)

// owner makes a key that this package trusts during the test.
func owner(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	public, private, _ := ed25519.GenerateKey(nil)
	before, version := publicKey, Version
	publicKey, Version = base64.StdEncoding.EncodeToString(public)+"\n", oldVersion
	t.Cleanup(func() { publicKey, Version = before, version })
	return private
}

func archive(t *testing.T, files map[string]string, add ...tar.Header) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	w := tar.NewWriter(zipped)
	for name, text := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(text))}); err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, text)
	}
	for _, h := range add {
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func releaseOf(version string, archive []byte) Release {
	sum := sha256.Sum256(archive)
	return Release{Version: version, Arch: runtime.GOARCH, Size: int64(len(archive)), SHA256: hex.EncodeToString(sum[:]), Notes: "Better"}
}

func seal(t *testing.T, r Release, key ed25519.PrivateKey) []byte {
	t.Helper()
	raw, err := Seal(r, key)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func serve(manifest, archive []byte) fetcher {
	return func(_ context.Context, version string, out io.Writer) error {
		what := manifest
		if version != "" {
			what = archive
		}
		_, err := out.Write(what)
		return err
	}
}

func TestOnlyTheOwnersReleasesCount(t *testing.T) {
	key := owner(t)
	good := releaseOf(newVersion, []byte("archive"))
	sealed := seal(t, good, key)
	if r, err := serve(sealed, nil).latest(t.Context()); err != nil || r != good {
		t.Errorf("a good release: %+v, %v", r, err)
	}
	_, stranger, _ := ed25519.GenerateKey(nil)
	for name, raw := range map[string][]byte{
		"another key":   seal(t, good, stranger),
		"changed":       bytes.Replace(sealed, []byte("Better"), []byte("Worse!"), 1),
		"not signed":    []byte(`{"release":"{}"}`),
		"empty":         nil,
		"far too long":  append(sealed, bytes.Repeat([]byte(" "), maxManifest)...),
		"plain release": []byte(`{"version":"2027.01.01-0000"}`),
	} {
		if r, err := serve(raw, nil).latest(t.Context()); err == nil {
			t.Errorf("%s: accepted %+v", name, r)
		}
	}
	publicKey = "\n"
	if _, err := serve(sealed, nil).latest(t.Context()); !errors.Is(err, errNoKey) {
		t.Errorf("without a public key: %v", err)
	}
}

func TestSealRefusesHalfARelease(t *testing.T) {
	key := owner(t)
	for _, change := range []func(*Release){
		func(r *Release) { r.Version = "1.0" }, func(r *Release) { r.Notes = " \n" }, func(r *Release) { r.SHA256 = "ab" }, func(r *Release) { r.Size = 0 }, func(r *Release) { r.Arch = "" },
		func(r *Release) { r.Size = maxArchive + 1 },
	} {
		r := releaseOf(newVersion, []byte("archive"))
		if change(&r); r.check() == nil {
			t.Errorf("%+v passed", r)
		}
		if _, err := Seal(r, key); err == nil {
			t.Errorf("signed %+v", r)
		}
	}
}

func TestIsNews(t *testing.T) {
	for _, tc := range []struct {
		version, arch, installed string
		want                     bool
	}{
		{newVersion, runtime.GOARCH, oldVersion, true},
		{oldVersion, runtime.GOARCH, oldVersion, false},
		{oldVersion, runtime.GOARCH, newVersion, false},
		{newVersion, "other", oldVersion, false},
		{newVersion, runtime.GOARCH, "", false}, // a build without a version
	} {
		if got := (Release{Version: tc.version, Arch: tc.arch}).isNews(tc.installed); got != tc.want {
			t.Errorf("%+v = %v", tc, got)
		}
	}
}

func TestDownloadKeepsOnlyWhatWasSigned(t *testing.T) {
	content := []byte("the archive")
	r := releaseOf(newVersion, content)
	path := filepath.Join(t.TempDir(), "archive")
	for name, sent := range map[string][]byte{"altered": []byte("the ARCHIVE"), "longer": append(content, 'x'), "shorter": content[1:]} {
		if err := serve(nil, sent).download(t.Context(), r, path); err == nil || exists(path) {
			t.Errorf("%s: %v, and the file is there: %v", name, err, exists(path))
		}
	}
	if err := serve(nil, content).download(t.Context(), r, path); err != nil || !exists(path) {
		t.Error(err)
	}
}

func TestUnpackTakesPlainFilesOnly(t *testing.T) {
	for name, h := range map[string]tar.Header{
		"parent": {Name: "../evil"}, "absolute": {Name: "/etc/evil"}, "folder": {Name: "a/b"}, "hidden": {Name: ".evil"},
		"link": {Name: "evil", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, "hard link": {Name: "evil", Typeflag: tar.TypeLink, Linkname: "install.sh"},
		"directory": {Name: "evil", Typeflag: tar.TypeDir}, "twice": {Name: "install.sh"},
	} {
		dir := t.TempDir()
		file := filepath.Join(dir, "archive")
		os.WriteFile(file, archive(t, map[string]string{"install.sh": "x"}, h), 0o600)
		work := filepath.Join(dir, "work")
		os.Mkdir(work, 0o700)
		if err := unpack(file, work); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The user of the dashboard must not make root read or write another file.
func TestCopyFolderFollowsNoLinks(t *testing.T) {
	unixtest.Needs(t, "owners of files")
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("secret"), 0o600)
	data, kept := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(data, "config.json"), []byte("config"), 0o600)
	os.Symlink(secret, filepath.Join(data, "link"))
	os.Mkdir(filepath.Join(data, "folder"), 0o700)
	if err := copyFolder(data, kept); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(kept); len(entries) != 1 {
		t.Errorf("copied %v", entries)
	}
	os.Remove(filepath.Join(data, "config.json"))
	os.Symlink(secret, filepath.Join(data, "config.json"))
	os.Symlink(secret, filepath.Join(data, ".update.new"))
	os.WriteFile(filepath.Join(data, "dashboard.db-wal"), []byte("new"), 0o600)
	if err := copyFolder(kept, data); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(secret); string(raw) != "secret" {
		t.Errorf("wrote through a link: %s", raw)
	}
	if raw, _ := os.ReadFile(filepath.Join(data, "config.json")); string(raw) != "config" || exists(filepath.Join(data, "dashboard.db-wal")) || !exists(filepath.Join(data, "folder")) {
		t.Errorf("not put back: %s", raw)
	}
}

// vps is a file system with an old version. Its commands act on files only.
type vps struct {
	root
	t       *testing.T
	calls   []string
	cutAt   int // the step at which the power goes; 0 for never
	step    int
	broken  bool // the new version
	started bool
}

type powerCut struct{}

func newVPS(t *testing.T, release Release, archive []byte, key ed25519.PrivateKey) *vps {
	unixtest.Needs(t, "flock and owners of files")
	v := &vps{t: t}
	v.root = root{top: t.TempDir(), installed: oldVersion, sync: v.cut}
	v.fetch = func(string) fetcher { return serve(seal(t, release, key), archive) }
	v.run = func(_ context.Context, name string, args ...string) (string, error) {
		v.cut()
		v.calls = append(v.calls, strings.ReplaceAll(strings.Join(append([]string{name}, args...), " "), v.top, ""))
		switch {
		case name == "sh" && args[2] == "parts":
			v.write(unitFolder+"vps-control-web.service", "new web")
			v.cut()
			v.write(unitFolder+"vps-control-more.service", "more")
			v.write("/usr/local/lib/vps-control/tool", "new tool")
			_ = os.Remove(v.path(unitFolder + "vps-control-gone.service"))
		case name == "sh":
			v.write(unitFolder+dashboardUnit, "new unit")
			v.cut()
			v.write(program, newVersion)
		case args[0] == "show":
			return "vps\n", nil
		case args[0] == "is-enabled":
			return "enabled\n", nil
		case args[0] == "stop" && args[1] == dashboardUnit:
			v.started = false
		case slices.Contains(args, "start") && slices.Contains(args, dashboardUnit):
			v.start()
		}
		return "", nil
	}
	v.works = func(_ context.Context, version string) error {
		v.cut()
		if v.broken && version == newVersion {
			return errors.New("it is broken")
		}
		return nil
	}
	for path, text := range map[string]string{
		unitFolder + dashboardUnit: "old unit /usr/local/bin/vps-control", unitFolder + "vps-control-web.service": "old web", unitFolder + "vps-control-firewall.service": "firewall",
		unitFolder + sitesUnit: "sites /usr/local/bin/vps-control", unitFolder + "vps-control-gone.service": "gone",
		unitFolder + recoverUnit: "recover", program: oldVersion, "/usr/local/lib/vps-control/tool": "old tool",
		"/etc/sudoers.d/vps-control": "rule", dataFolder + "/dashboard.db": "old data", folder + "/x": "",
	} {
		v.write(path, text)
	}
	v.started = true
	return v
}

// start is what a new version may do to the data.
func (v *vps) start() {
	v.started = true
	if v.read(program) == newVersion {
		v.write(dataFolder+"/dashboard.db", "new data")
		v.write(dataFolder+"/dashboard.db-wal", "new wal")
	}
}

func (v *vps) cut() {
	if v.step++; v.step == v.cutAt {
		panic(powerCut{})
	}
}

func (v *vps) write(path, text string) {
	os.MkdirAll(filepath.Dir(v.path(path)), 0o755)
	if err := os.WriteFile(v.path(path), []byte(text), 0o600); err != nil {
		v.t.Fatal(err)
	}
}

func (v *vps) read(path string) string {
	raw, _ := os.ReadFile(v.path(path))
	return string(raw)
}

func (v *vps) state() string {
	return fmt.Sprintln(v.read(program), v.read(unitFolder+dashboardUnit), v.read(unitFolder+"vps-control-web.service"), exists(v.path(unitFolder+"vps-control-more.service")),
		v.read("/usr/local/lib/vps-control/tool"), v.read(dataFolder+"/dashboard.db"), exists(v.path(dataFolder+"/dashboard.db-wal")))
}

// survives runs work until the power goes.
func (v *vps) survives(work func() error) (err error, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, isCut := r.(powerCut); !isCut {
				panic(r)
			}
			ok = false
		}
	}()
	return work(), true
}

const (
	allOld = "2026.12.01-0000 old unit /usr/local/bin/vps-control old web false old tool old data false\n"
	allNew = "2026.12.02-0000 new unit new web true new tool new data true\n"
)

func TestUpdateAndGoingBack(t *testing.T) {
	key := owner(t)
	content := archive(t, map[string]string{"install.sh": "x"})
	for _, broken := range []bool{false, true} {
		v := newVPS(t, releaseOf(newVersion, content), content, key)
		v.broken = broken
		if err := v.apply(t.Context(), newVersion); err != nil {
			t.Fatal(err)
		}
		want, stage := allNew, Done
		if broken {
			want, stage = allOld, Undone
		}
		if got := v.state(); got != want {
			t.Errorf("broken %v:\n got %swant %s", broken, got, want)
		}
		if s, err := readStatus(v.folder()); err != nil || s.Stage != stage || (s.Error != "") != broken || s.From != oldVersion {
			t.Errorf("broken %v: %+v, %v", broken, s, err)
		}
		if !v.started || exists(v.previous()) {
			t.Error("not finished")
		}
		all := strings.Join(v.calls, "\n")
		for _, unit := range []string{"vps-control-firewall.service", sitesUnit} {
			if strings.Contains(all, "stop "+unit) || strings.Contains(all, "restart --no-block vps-control-firewall") {
				t.Errorf("a unit that did not change was away: %s", all)
			}
		}
		for _, call := range []string{"systemctl restart --no-block " + sitesUnit, "systemctl enable vps-control-gone.service", "systemctl disable --now vps-control-more.service"} {
			if strings.Contains(all, call) != broken {
				t.Errorf("broken %v, %s: %s", broken, call, all)
			}
		}
	}
}

func TestRefusalsChangeNothing(t *testing.T) {
	key := owner(t)
	_, stranger, _ := ed25519.GenerateKey(nil)
	content := archive(t, map[string]string{"install.sh": "x"})
	older := "2026.11.01-0000"
	for name, tc := range map[string]struct {
		release Release
		archive []byte
		key     ed25519.PrivateKey
		ask     string
	}{
		"another key":            {releaseOf(newVersion, content), content, stranger, newVersion},
		"altered archive":        {releaseOf(newVersion, content), append([]byte("x"), content[1:]...), key, newVersion},
		"older":                  {releaseOf(older, content), content, key, older},
		"the same":               {releaseOf(oldVersion, content), content, key, oldVersion},
		"older under a new name": {releaseOf(older, content), content, key, newVersion},
		"newer than asked for":   {releaseOf("2026.12.03-0000", content), content, key, newVersion},
		"not a version":          {releaseOf(newVersion, content), content, key, "-data"},
		"something in it":        {releaseOf(newVersion, archive(t, map[string]string{"../x": ""})), archive(t, map[string]string{"../x": ""}), key, newVersion},
	} {
		v := newVPS(t, tc.release, tc.archive, tc.key)
		if err := v.apply(t.Context(), tc.ask); (err != nil) != (name == "not a version") {
			t.Errorf("%s: %v", name, err)
		}
		if got := v.state(); got != allOld || !v.started || exists(v.previous()) || exists(v.folder("work")) {
			t.Errorf("%s: changed something: %s", name, got)
		}
		for _, call := range v.calls {
			if !strings.HasPrefix(call, "systemctl show") {
				t.Errorf("%s: ran %s", name, call)
			}
		}
		if s, _ := readStatus(v.folder()); name != "not a version" && (s == nil || s.Stage != Refused || s.Error == "") {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

// An old program with the data of a new one could give somebody more rights.
func TestOldProgramNeverGetsNewData(t *testing.T) {
	key := owner(t)
	content := archive(t, map[string]string{"install.sh": "x"})
	v := newVPS(t, releaseOf(newVersion, content), content, key)
	v.works = func(context.Context, string) error {
		os.Remove(v.path(dataFolder + "/dashboard.db"))
		v.write(dataFolder+"/dashboard.db/x", "in the way")
		return errors.New("it is broken")
	}
	if err := v.apply(t.Context(), newVersion); err == nil {
		t.Error("no error")
	}
	if v.read(program) != newVersion || v.started || !exists(v.previous("data")) {
		t.Errorf("program %s, started %v", v.read(program), v.started)
	}
	os.RemoveAll(v.path(dataFolder + "/dashboard.db"))
	if err := v.recover(t.Context()); err != nil || v.state() != allOld || !v.started {
		t.Errorf("the next try: %v, %s", err, v.state())
	}
}

// The power goes at every step, and then once more at every step of the recovery.
func TestPowerCutAnywhere(t *testing.T) {
	key := owner(t)
	content := archive(t, map[string]string{"install.sh": "x"})
	for _, broken := range []bool{false, true} {
		for first := 1; ; first++ {
			isLast := false
			for second := 0; ; second++ {
				v := newVPS(t, releaseOf(newVersion, content), content, key)
				v.broken, v.cutAt = broken, first
				if _, ok := v.survives(func() error { return v.apply(t.Context(), newVersion) }); ok {
					isLast = true
					break
				}
				v.step, v.cutAt = 0, second
				boot := func() bool {
					if v.installed = v.read(program); exists(v.previous("files")) {
						v.installed = oldVersion // the program in there does it
					}
					v.started = false
					_, ok := v.survives(func() error { return v.recover(t.Context()) })
					return ok
				}
				ok := boot()
				if !ok {
					v.cutAt = 0
					boot()
				}
				v.start() // as systemd does at the end
				got := v.state()
				s, err := readStatus(v.folder())
				if err != nil || s == nil || !s.ended() || exists(v.previous()) {
					t.Fatalf("cut at %d and %d: status %+v, %v", first, second, s, err)
				}
				if (got != allOld || s.Stage == Done) && (got != allNew || s.Stage != Done || broken) {
					t.Fatalf("cut at %d and %d, broken %v: %s says %s", first, second, broken, s.Stage, got)
				}
				if ok && second > 0 {
					break // the recovery has fewer steps than this
				}
			}
			if isLast {
				if first < 15 {
					t.Errorf("only %d steps", first)
				}
				break
			}
		}
	}
}

type memory struct{ raw []byte }

func (m *memory) Update(value any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, value)
}
func (m *memory) SetUpdate(value any) (err error) { m.raw, err = json.Marshal(value); return err }

func TestDashboardTellsEachThingOnce(t *testing.T) {
	key := owner(t)
	st, dir := &memory{}, t.TempDir()
	notices := make(chan string, 10)
	var begun []string
	open := func() *Updater {
		u, err := New(dir, st, func(_ context.Context, unit string) error { begun = append(begun, unit); return nil }, func(message string, _ bool) { notices <- message })
		if err != nil {
			t.Fatal(err)
		}
		u.folder, u.fetch = dir, serve(seal(t, releaseOf(newVersion, []byte("x")), key), nil)
		return u
	}
	u := open()
	if err := u.Start(t.Context(), newVersion); !errors.Is(err, ErrNoOffer) {
		t.Errorf("started what is not on offer: %v", err)
	}
	for range 2 {
		if err := u.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err := open().Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := <-notices; !strings.Contains(got, newVersion) {
		t.Error(got)
	}
	if err := u.Start(t.Context(), "2026.12.05-0000"); !errors.Is(err, ErrNoOffer) {
		t.Errorf("started another version: %v", err)
	}
	if err := u.Start(t.Context(), newVersion); err != nil {
		t.Fatal(err)
	}
	if err := u.Start(t.Context(), newVersion); !errors.Is(err, ErrRunning) {
		t.Errorf("started twice: %v", err)
	}
	if want := []string{"vps-control-update@" + newVersion + ".service"}; !slices.Equal(begun, want) {
		t.Errorf("began %q", begun)
	}
	if s, err := u.State(); err != nil || !s.IsRunning || s.Run.Stage != Starting {
		t.Errorf("%+v, %v", s, err)
	}
	time.Sleep(2 * time.Millisecond)
	if err := writeStatus(dir, Status{Stage: Undone, Version: newVersion, From: oldVersion, Error: "it broke"}); err != nil {
		t.Fatal(err)
	}
	if s, err := u.State(); err != nil || s.IsRunning || s.Run.Stage != Undone {
		t.Errorf("%+v, %v", s, err)
	}
	for range 2 { // two starts of the dashboard
		u := open()
		run, _, _ := u.progress()
		u.tell(*run)
	}
	if got := <-notices; !strings.Contains(got, "it broke") {
		t.Error(got)
	}
	time.Sleep(20 * time.Millisecond)
	if len(notices) != 0 {
		t.Errorf("told again: %s", <-notices)
	}
}

func TestDeployKey(t *testing.T) {
	owner(t)
	dir := t.TempDir()
	u, err := New(dir, &memory{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	u.folder = dir
	if err := u.CreateKey(); err != nil {
		t.Fatal(err)
	}
	if err := u.CreateKey(); !errors.Is(err, ErrHasKey) {
		t.Errorf("replaced a key: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, keyFile))
	if err != nil || !unixtest.HasMode(info, 0o600) {
		t.Errorf("%v %v", info, err)
	}
	s, err := u.State()
	raw, _ := json.Marshal(s)
	if err != nil || !strings.HasPrefix(s.DeployKey, "ssh-ed25519 ") || strings.Contains(string(raw), "PRIVATE") {
		t.Errorf("%s, %v", raw, err)
	}
	if err := u.DeleteKey(); err != nil {
		t.Fatal(err)
	}
	if s, err := u.State(); err != nil || s.DeployKey != "" {
		t.Errorf("%+v, %v", s, err)
	}
}

// Every unit is shipped, but install.sh has to install it, and its name decides whether an update can put it back.
func TestUnitsAreInstalledAndCanBePutBack(t *testing.T) {
	script, err := os.ReadFile("../../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	units, _ := filepath.Glob("../../deploy/*.service")
	for _, path := range units {
		name := filepath.Base(path)
		if !strings.Contains(string(script), name) {
			t.Errorf("install.sh does not install %s", name)
		}
		if !strings.HasPrefix(name, "vps-control") {
			t.Errorf("%s has to start with vps-control", name)
		}
	}
	if len(units) == 0 {
		t.Error("no units")
	}
}

// SSH sessions through the tunnel end when their device is gone. The settings of all others stay as they are, also those
// that come later in the file of Ubuntu.
func TestSSHSettings(t *testing.T) {
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		t.Skip("needs an SSH server")
	}
	script, err := os.ReadFile("../../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	const file = "/etc/ssh/sshd_config.d/vps-control.conf"
	_, rest, _ := strings.Cut(string(script), "config="+file+"\n")
	_, rest, _ = strings.Cut(rest, "<<'CONFIG'\n")
	ours, _, ok := strings.Cut(rest, "CONFIG\n")
	if !ok || !slices.Contains(systemFiles, file) {
		t.Fatal("install.sh does not write the settings, or an update cannot put them back")
	}
	dir := t.TempDir()
	key, main := filepath.Join(dir, "key"), filepath.Join(dir, "sshd_config")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "vps-control.conf"), []byte(ours), 0o600),
		os.WriteFile(main, []byte("Include "+dir+"/*.conf\nHostKey "+key+"\nPrintMotd no\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	for from, interval := range map[string]string{"127.0.0.1": "60", "192.0.2.7": "0"} {
		out, err := exec.Command(sshd, "-T", "-f", main, "-C", "user=vps,host=x,addr="+from).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		for _, want := range []string{"clientaliveinterval " + interval, "clientalivecountmax 3", "printmotd no"} {
			if !strings.Contains(string(out), want+"\n") {
				t.Errorf("from %s: no %q", from, want)
			}
		}
	}
}

// A server that finds a mistake in its files does not start again, and the owner would be locked out.
func TestSSHRestartsOnlyWithGoodSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	script, err := os.ReadFile("../../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(script), "config=/etc/ssh/sshd_config.d/vps-control.conf\n")
	part, _, ok := strings.Cut(rest, "\nfi\n")
	if !ok {
		t.Fatal("install.sh does not write the settings")
	}
	for check, want := range map[string]string{"exit 0": "try-restart ssh\n", "exit 255": ""} {
		dir := t.TempDir()
		config, calls := filepath.Join(dir, "vps-control.conf"), filepath.Join(dir, "calls")
		if err := errors.Join(os.WriteFile(calls, nil, 0o600),
			os.WriteFile(filepath.Join(dir, "sshd"), []byte("#!/bin/sh\n[ \"$*\" = -t ] || exit 0\n"+check+"\n"), 0o700),
			os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\necho \"$@\" >>'"+calls+"'\n"), 0o700)); err != nil {
			t.Fatal(err)
		}
		// Twice, because settings that are there already need no restart.
		for range 2 {
			cmd := exec.Command("sh", "-euc", "config='"+config+"'\n"+part+"\nfi\n")
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("sshd -t: %s: %v: %s", check, err, out)
			}
		}
		if got, err := os.ReadFile(calls); err != nil || string(got) != want {
			t.Errorf("sshd -t: %s: systemctl got %q, not %q, %v", check, got, want, err)
		}
		if _, err := os.Stat(config); err != nil {
			t.Error(err)
		}
	}
}

func TestReadGetsOneFileOfABranch(t *testing.T) {
	unixtest.Needs(t, "ulimit, for git")
	origin := t.TempDir()
	want := "\x00 not text \n\n"
	for name, text := range map[string]string{ManifestFile: want, ".gitattributes": ManifestFile + " export-ignore\n"} {
		if err := os.WriteFile(filepath.Join(origin, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q", "-b", "vps-latest"}, {"add", "."}, {"-c", "user.name=x", "-c", "user.email=x@example.com", "commit", "-qm", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", origin}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	source := deploykey.Repository{Address: "file://" + origin}
	var got bytes.Buffer
	if err := read(t.Context(), source, "refs/heads/vps-latest", ManifestFile, &got); err != nil || got.String() != want {
		t.Errorf("%q, %v", got.String(), err)
	}
	if err := read(t.Context(), source, "refs/heads/vps-latest", ManifestFile, &limited{&got, 5}); err == nil {
		t.Error("took more than allowed")
	}
	if err := read(t.Context(), source, "refs/heads/vps-latest", "missing", &got); err == nil {
		t.Error("found a file that is not there")
	}
}
