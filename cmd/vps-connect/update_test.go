package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-control/internal/release"
	"vps-control/internal/tunnel"
)

// The tests of updates make programs of several versions: copies of this one, with the version after their end. A word
// behind the version says what is wrong with it.
const versionMark = "\nTHIS IS VERSION "

func programOf(t *testing.T, version string) []byte {
	t.Helper()
	if runtime.GOOS == "darwin" {
		t.Skip("macOS may refuse a program that has something behind its signature")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, versionMark+version...)
}

// copyFile is how a test tells such a program, and the programs that it starts, what to do.
const copyFile = "TEST_VPS_CONNECT_COPY"

type copySettings struct {
	Keys, Releases, LocalHost string
	HasTunnel                 bool // without one, on Windows, only the connection is left out
}

// copiedVersion is what programOf wrote behind this program.
func copiedVersion() string {
	self, err1 := os.Executable()
	program, err2 := os.ReadFile(self)
	if err := errors.Join(err1, err2); err != nil {
		log.Fatal(err)
	}
	return string(program[bytes.LastIndex(program, []byte(versionMark))+len(versionMark):])
}

// actAsVersion is what a program of programOf does.
func actAsVersion(word, keyFile string) {
	var settings copySettings
	raw, err1 := os.ReadFile(os.Getenv(copyFile))
	self, err2 := os.Executable()
	if err := errors.Join(err1, err2, json.Unmarshal(raw, &settings)); err != nil {
		log.Fatal(err)
	}
	version, fault, _ := strings.Cut(copiedVersion(), " ")
	runs, err := os.OpenFile(os.Getenv(copyFile)+".runs", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Fprintln(runs, word, version)
	runs.Close()
	release.Version = version
	release.UseForTest(settings.Keys, settings.Releases)
	localHost, tunnel.Forwards = settings.LocalHost, nil
	checkEvery, retryEvery = 100*time.Millisecond, 100*time.Millisecond
	lookAfter, lookEvery, lookAgain, tryWithin = 100*time.Millisecond, 100*time.Millisecond, 100*time.Millisecond, 15*time.Second
	switch {
	case word == "try" && fault == "hangs":
		time.Sleep(time.Minute)
	case word == "try" && fault != "":
		log.Fatal("this one is ", fault)
	case word == "try" && settings.HasTunnel:
		err = reachVPS(context.Background(), keyFile)
	case word == "background" && settings.HasTunnel:
		err = background(context.Background(), keyFile)
	case word == "background":
		reach = func(context.Context, string) error { return nil }
		err = os.WriteFile(filepath.Join(filepath.Dir(self), pidFile), []byte(strconv.Itoa(os.Getpid())), 0o600)
		if stepBack(self, keyFile) {
			return
		}
		clean(self, ".old", ".new")
		look := &lookout{program: self}
		for end := time.Now().Add(time.Minute); err == nil && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			clean(self, ".old")
			found, _ := look.look(context.Background())
			if found != nil && look.takeOver(context.Background(), found, keyFile) {
				return
			}
		}
	}
	if err != nil {
		log.Fatal(err)
	}
}

// github has one release, and counts what it is asked for.
type github struct {
	keys, address string
	lists, files  atomic.Int32
}

// offer makes this program trust and ask a github with this version.
func offer(t *testing.T, version string, program []byte) *github {
	t.Helper()
	return offerFile(t, version, release.Program("vps-connect", runtime.GOOS, runtime.GOARCH), program)
}

func offerFile(t *testing.T, version, name string, program []byte) *github {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(program)
	list, err := release.Seal(release.Release{Version: version, Notes: "new", Files: map[string]release.File{
		name: {Size: int64(len(program)), SHA256: hex.EncodeToString(sum[:])}}}, private)
	if err != nil {
		t.Fatal(err)
	}
	g := &github{keys: base64.StdEncoding.EncodeToString(public)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest/download/release.json":
			g.lists.Add(1)
			w.Write(list)
		case "/download/v" + version + "/" + name:
			g.files.Add(1)
			w.Write(program)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	g.address = server.URL
	t.Cleanup(release.UseForTest(g.keys, g.address))
	return g
}

func is(t *testing.T, version string) {
	t.Helper()
	old := release.Version
	t.Cleanup(func() { release.Version = old })
	release.Version = version
}

// logged returns what this program wrote into its log during the test.
func logged(t *testing.T) *bytes.Buffer {
	t.Helper()
	out := &bytes.Buffer{}
	log.SetOutput(out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return out
}

func write(t *testing.T, path string, content []byte, mode os.FileMode) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, content, mode)); err != nil {
		t.Fatal(err)
	}
}

func filesIn(dir string) (names []string) {
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		names = append(names, file.Name())
	}
	return names
}

func TestLook(t *testing.T) {
	for _, tc := range []struct {
		why, own, list, skipped string
		takes                   bool
	}{
		{"newer", "1.0.0", "1.1.0", "", true},
		{"newer as a number", "1.9.0", "1.10.0", "", true},
		{"a build before the release", "1.1.0-dev.202612300000", "1.1.0", "", true},
		{"the same", "1.1.0", "1.1.0", "", false},
		{"an older list", "1.2.0", "1.1.0", "", false},
		{"did not work here", "1.0.0", "1.1.0", "1.1.0\n", false},
		{"the one before did not work here", "1.0.0", "1.1.0", "1.0.9\n", true},
	} {
		is(t, tc.own)
		g := offer(t, tc.list, []byte("the program"))
		program := filepath.Join(t.TempDir(), "vps-connect")
		if tc.skipped != "" {
			write(t, beside(program, skippedFile), []byte(tc.skipped), 0o600)
		}
		found, err := (&lookout{program: program}).look(t.Context())
		if err != nil || (found != nil) != tc.takes || g.files.Load() != map[bool]int32{true: 1}[tc.takes] {
			t.Errorf("%s: %v, %v, %d downloads", tc.why, found, err, g.files.Load())
		}
		if found == nil {
			continue
		}
		if raw, _ := os.ReadFile(found.path); found.version != tc.list || string(raw) != "the program" || filepath.Dir(found.path) != filepath.Dir(program) {
			t.Errorf("%s: %+v with %q", tc.why, found, raw)
		}
		if info, err := os.Stat(found.path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
			t.Errorf("%s: cannot be started: %v, %v", tc.why, info, err)
		}
	}
}

func TestLookTakesNothing(t *testing.T) {
	is(t, "1.0.0")
	program := filepath.Join(t.TempDir(), "vps-connect")
	offerFile(t, "1.1.0", "vps-connect-plan9-amd64", []byte("x"))
	if found, err := (&lookout{program: program}).look(t.Context()); found != nil || !errors.Is(err, release.ErrNoFile) {
		t.Errorf("not for this computer: %v, %v", found, err)
	}
	g := offer(t, "1.1.0", []byte("x"))
	stranger, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release.UseForTest(base64.StdEncoding.EncodeToString(stranger), g.address))
	if found, err := (&lookout{program: program}).look(t.Context()); found != nil || err == nil || g.files.Load() != 0 {
		t.Errorf("signed by somebody else: %v, %v", found, err)
	}
	if left := filesIn(filepath.Dir(program)); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

func TestAWindowOnlySaysThatThereIsMore(t *testing.T) {
	is(t, "1.0.0")
	g, out := offer(t, "1.1.0", []byte("x")), logged(t)
	look := &lookout{}
	for range 3 {
		if found, err := look.look(t.Context()); found != nil || err != nil {
			t.Fatal(found, err)
		}
	}
	if g.files.Load() != 0 || strings.Count(out.String(), "newer version of VPS Connect, 1.1.0") != 1 {
		t.Errorf("%d downloads, said %q", g.files.Load(), out)
	}
}

func TestChange(t *testing.T) {
	inTemp(t)
	settings := filepath.Join(t.TempDir(), "copy.json")
	write(t, settings, []byte("{}"), 0o600)
	t.Setenv(copyFile, settings)
	old := tryWithin
	t.Cleanup(func() { tryWithin = old })
	for _, tc := range []struct {
		why     string
		content []byte
		within  time.Duration
		says    string // "" when it takes the place
	}{
		{"works", programOf(t, "1.1.0"), old, ""},
		{"fails", programOf(t, "1.1.0 broken"), old, "this one is broken"},
		{"hangs", programOf(t, "1.1.0 hangs"), time.Second - 5*time.Second, "could not reach"},
		{"is no program", []byte("half a download"), old, "could not reach"},
	} {
		tryWithin = tc.within
		dir := t.TempDir()
		program, fresh, key := programIn(dir), filepath.Join(dir, randomName(".new")), filepath.Join(dir, "mac.conf")
		write(t, program, []byte("old"), 0o700)
		write(t, fresh, tc.content, 0o700)
		write(t, key, []byte("key"), 0o600)
		write(t, filepath.Join(dir, skippedFile), []byte("1.0.9"), 0o600)
		began := time.Now()
		err := change(t.Context(), program, fresh, key)
		want, files := tc.content, []string{"mac.conf", filepath.Base(program)}
		if tc.says != "" {
			want, files = []byte("old"), []string{"mac.conf", skippedFile, filepath.Base(program)}
		}
		if (err == nil) != (tc.says == "") || err != nil && (!errors.Is(err, errNotTaken) || !strings.Contains(err.Error(), tc.says)) {
			t.Errorf("%s: %v", tc.why, err)
		}
		if got, _ := os.ReadFile(program); !bytes.Equal(got, want) {
			t.Errorf("%s: the wrong program is installed", tc.why)
		}
		clean(program, ".old") // which the copy in the background does
		if left := filesIn(dir); !slices.Equal(left, files) {
			t.Errorf("%s: left %v", tc.why, left)
		}
		if raw, _ := os.ReadFile(key); string(raw) != "key" || time.Since(began) > 20*time.Second {
			t.Errorf("%s: the key is %q after %s", tc.why, raw, time.Since(began))
		}
	}
}

// The power can go out at any point of a try. The next start of either program finds this.
func TestPutBack(t *testing.T) {
	const good, tried = "the one from before", "the new one"
	for _, tc := range []struct {
		why, program, before string
		isBack               bool
	}{
		{"no try", good, "", false},
		{"during the try", tried, good, true},
		{"before the new one had its place", "", good, true},
	} {
		dir := t.TempDir()
		program := programIn(dir)
		for path, content := range map[string]string{program: tc.program, beside(program, beforeFile): tc.before} {
			if content != "" {
				write(t, path, []byte(content), 0o700)
			}
		}
		clean(program, ".old", ".new")
		if isBack, err := putBack(program); isBack != tc.isBack || err != nil {
			t.Errorf("%s: %v, %v", tc.why, isBack, err)
		}
		if raw, _ := os.ReadFile(program); string(raw) != good || len(filesIn(dir)) != 1 {
			t.Errorf("%s: %q is installed, with %v", tc.why, raw, filesIn(dir))
		}
	}
}

// Somebody who installs a version by hand does not get the one from before the try with the next start.
func TestInstallAfterATryThatWasCutOff(t *testing.T) {
	dir := inTemp(t)
	program := programIn(dir)
	write(t, program, []byte("tried"), 0o700)
	write(t, beside(program, beforeFile), []byte("before"), 0o700)
	key := filepath.Join(t.TempDir(), "mac.conf")
	write(t, key, []byte(deviceKey(t)), 0o600)
	started := false
	system.start = func(string, string, string) error { started = true; return nil }
	if _, err := install(key, "mac.conf", false); err != nil || !started {
		t.Fatal(started, err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(program); !bytes.Equal(got, want) || isInTry(program) {
		t.Errorf("the wrong program is installed, with %v", filesIn(dir))
	}
}

// A VPS or a network that is gone says nothing about the new version. So that one gets another try.
func TestOnlyAVersionThatIsAtFaultIsSkipped(t *testing.T) {
	inTemp(t)
	is(t, "1.0.0")
	logged(t)
	oldReach := reach
	t.Cleanup(func() { reach = oldReach })
	system.next = func(string, string, string) error { t.Error("it ends for a version that did not work"); return nil }
	for _, online := range []bool{true, false} {
		reach = func(context.Context, string) error {
			if online {
				return nil
			}
			return tunnel.ErrNoAnswer
		}
		program := programIn(t.TempDir())
		fresh := beside(program, randomName(".new"))
		write(t, program, []byte("old"), 0o700)
		write(t, fresh, []byte("no program"), 0o700)
		if (&lookout{program: program}).takeOver(t.Context(), &newVersion{"1.1.0", fresh}, "mac.conf") {
			t.Error("it took over")
		}
		raw, _ := os.ReadFile(beside(program, skippedFile))
		if want := map[bool]string{true: "1.1.0\n"}[online]; string(raw) != want {
			t.Errorf("online: %v, skips %q", online, raw)
		}
	}
}

func TestClean(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "[a] folder")
	program := programIn(dir)
	stays := []string{"device.new", "mac.conf", filepath.Base(program)}
	for _, name := range append([]string{randomName(".new"), randomName(".old")}, stays...) {
		write(t, filepath.Join(dir, name), []byte("x"), 0o600)
	}
	clean(program, ".old")
	if n := len(filesIn(dir)); n != len(stays)+1 {
		t.Errorf("%d files stay", n)
	}
	// An update by hand may just be downloading, when the copy in the background starts again.
	clean(program, ".old", ".new")
	if n := len(filesIn(dir)); n != len(stays)+1 {
		t.Errorf("deleted a download: %d files stay", n)
	}
	longAgo := time.Now().Add(-2 * time.Hour)
	for _, name := range filesIn(dir) {
		if err := os.Chtimes(filepath.Join(dir, name), longAgo, longAgo); err != nil {
			t.Fatal(err)
		}
	}
	clean(program, ".old", ".new")
	if got := filesIn(dir); !slices.Equal(got, stays) {
		t.Errorf("%v stay", got)
	}
}

// asService runs a copy as systemd and launchd do. On Windows, the old copy starts the new one.
func asService(t *testing.T, program, keyFile string) (log func() string) {
	t.Helper()
	out := &safeBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	var ended sync.WaitGroup
	ended.Go(func() {
		for ctx.Err() == nil {
			cmd := exec.CommandContext(ctx, program, "background", keyFile)
			cmd.Stdout, cmd.Stderr, cmd.Dir, cmd.WaitDelay = out, out, filepath.Dir(program), time.Second
			_ = cmd.Run()
			if runtime.GOOS == "windows" {
				return
			}
			pause(ctx, 50*time.Millisecond)
		}
	})
	t.Cleanup(func() {
		cancel()
		ended.Wait()
		if runtime.GOOS == "windows" {
			if err := stopBackground(); err != nil {
				t.Error(err)
			}
		}
	})
	return out.String
}

type safeBuffer struct {
	mu  sync.Mutex
	raw bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.raw.Write(p)
}
func (b *safeBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.raw.String() }

// Real programs that take turns. On Windows without the connection, see newVPS. The next test has that.
func TestOldAndNewRunInTurn(t *testing.T) {
	t.Run("works", func(t *testing.T) { takesTurns(t, "", nil) })
	t.Run("broken", func(t *testing.T) { takesTurns(t, " broken", nil) })
}

func TestTheConnectionOutlivesAnUpdate(t *testing.T) {
	for name, fault := range map[string]string{"works": "", "broken": " broken"} {
		t.Run(name, func(t *testing.T) {
			far, key := newVPS(t)
			// The VPS cannot choose the version. The list has 1.1.0.
			far.version = func() string { return `{"version":"9.9.9"}` }
			far.start(t, "127.0.0.1:1")
			takesTurns(t, fault, []byte(key))
		})
	}
}

// The version whose try was cut off starts as the installed one. Windows has this with real tries, but without the tunnel.
func TestTheVersionFromBeforeGoesOnAndTriesAgain(t *testing.T) {
	far, key := newVPS(t)
	far.version = func() string { return `{"version":"1.1.0"}` }
	far.start(t, "127.0.0.1:1")
	c := newTurns(t, "", []byte(key), true)
	write(t, beside(c.program, beforeFile), c.before, 0o700)
	write(t, c.program, c.after, 0o700)
	output := asService(t, c.program, c.keyFile)
	const want = "background 1.1.0, background 1.0.0, try 1.1.0, background 1.1.0"
	for end := time.Now().Add(30 * time.Second); c.runs() != want; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("it came to %q\n%s", c.runs(), output())
		}
	}
}

// turns is version 1.0.0, installed with this key, and a 1.1.0 that waits at github.
type turns struct {
	*github
	dir, program, keyFile string
	before, after         []byte
	runs                  func() string // which programs were started so far
}

func newTurns(t *testing.T, fault string, key []byte, hasTunnel bool) *turns {
	t.Helper()
	dir := inTemp(t)
	c := &turns{dir: dir, program: programIn(dir), keyFile: filepath.Join(dir, "mac.conf"), before: programOf(t, "1.0.0"), after: programOf(t, "1.1.0"+fault)}
	write(t, c.program, c.before, 0o700)
	write(t, c.keyFile, key, 0o600)
	write(t, filepath.Join(dir, currentKey), []byte("mac.conf\n"), 0o600)
	c.github = offer(t, "1.1.0", c.after)
	settings := filepath.Join(t.TempDir(), "copy.json")
	raw, err := json.Marshal(copySettings{c.keys, c.address, localHost, hasTunnel})
	if err != nil {
		t.Fatal(err)
	}
	write(t, settings, raw, 0o600)
	t.Setenv(copyFile, settings)
	c.runs = func() string {
		raw, _ := os.ReadFile(settings + ".runs")
		return strings.ReplaceAll(strings.TrimSpace(string(raw)), "\n", ", ")
	}
	return c
}

func takesTurns(t *testing.T, fault string, key []byte) {
	hasTunnel := key != nil
	if !hasTunnel {
		key = []byte("key")
	}
	g := newTurns(t, fault, key, hasTunnel)
	dir, program, keyFile, before, after, runs := g.dir, g.program, g.keyFile, g.before, g.after, g.runs
	output := asService(t, program, keyFile)
	want, installed := "background 1.0.0, try 1.1.0, background 1.1.0", after
	if fault != "" {
		want, installed = "background 1.0.0, try 1.1.0", before
	}
	isDone := func() bool {
		if fault == "" {
			return runs() == want
		}
		_, err := os.Stat(filepath.Join(dir, skippedFile))
		return err == nil
	}
	for end := time.Now().Add(30 * time.Second); !isDone(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("it only came to %q\n%s", runs(), output())
		}
	}
	if hasTunnel {
		within(t, 15*time.Second, "the dashboard", func() bool { return get("http://"+localHost+"/x") == localHost+" /x" })
	}
	files := []string{"mac.conf", currentKey}
	if fault != "" {
		files = append(files, skippedFile)
	}
	files = append(files, filepath.Base(program))
	if runtime.GOOS == "windows" && fault == "" {
		files = append(files, installedLog)
	}
	files = append(files, pidFile)
	slices.Sort(files)
	within(t, 10*time.Second, "only the files that belong there", func() bool { return slices.Equal(filesIn(dir), files) })
	lists := g.lists.Load()
	within(t, 10*time.Second, "another look", func() bool { return g.lists.Load() > lists+2 })
	if got := runs(); got != want || g.files.Load() != 1 {
		t.Errorf("%s, with %d downloads\n%s", got, g.files.Load(), output())
	}
	if got, _ := os.ReadFile(program); !bytes.Equal(got, installed) {
		t.Error("the wrong program is installed")
	}
	if got, _ := os.ReadFile(keyFile); !bytes.Equal(got, key) {
		t.Error("the key has changed")
	}
}

func TestWhatTheVPSSaysAboutItsVersion(t *testing.T) {
	far, key := newVPS(t)
	var answer atomic.Value
	far.version = func() string { return answer.Load().(string) }
	far.start(t, "127.0.0.1:1")
	path := filepath.Join(t.TempDir(), "mac.conf")
	write(t, path, []byte(key), 0o600)
	file, err := tunnel.OpenKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := file.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	oldAfter, oldEvery, oldAgain := lookAfter, lookEvery, lookAgain
	t.Cleanup(func() { lookAfter, lookEvery, lookAgain = oldAfter, oldEvery, oldAgain })
	for _, tc := range []struct {
		answer, own string
		every       time.Duration
		again       time.Duration
		least, most int32 // questions to GitHub
	}{
		{`{"version":"1.1.0","later":1}`, "1.0.0", 20 * time.Millisecond, 0, 2, 1000},
		{`{"version":"1.1.0"}`, "1.0.0", 20 * time.Millisecond, time.Hour, 1, 1}, // however often it says so
		{`{"version":"1.0.0"}`, "1.0.0", 20 * time.Millisecond, 0, 0, 0},
		{`{"version":"0.9.0"}`, "1.0.0", 20 * time.Millisecond, 0, 0, 0},
		{`{"version":"9.9.9"}`, "", 20 * time.Millisecond, 0, 0, 0}, // a build for development
		{`{"version":""}`, "1.0.0", 20 * time.Millisecond, 20 * time.Millisecond, 0, 0},
		{`{"version":"new"}`, "1.0.0", 20 * time.Millisecond, 0, 0, 0},
		{`{}`, "1.0.0", 20 * time.Millisecond, 20 * time.Millisecond, 0, 0},
		{`<!doctype html>`, "1.0.0", 20 * time.Millisecond, 20 * time.Millisecond, 0, 0},
	} {
		is(t, tc.own)
		g := offer(t, "1.0.0", []byte("x")) // the VPS says more than the list
		answer.Store(tc.answer)
		lookAfter, lookEvery, lookAgain = 0, tc.every, tc.again
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		if found := (&lookout{program: filepath.Join(t.TempDir(), "vps-connect")}).watch(ctx, conn); found != nil {
			t.Errorf("%s: found %v", tc.answer, found)
		}
		cancel()
		if n := g.lists.Load(); n < tc.least || n > tc.most {
			t.Errorf("%s: asked GitHub %d times", tc.answer, n)
		}
	}
}

func TestTry(t *testing.T) {
	far, key := newVPS(t)
	var isReady atomic.Bool
	far.version = func() string {
		if isReady.Load() {
			return `{"version":""}` // it is trying its own update
		}
		return "The dashboard is starting"
	}
	old := tryWithin
	t.Cleanup(func() { tryWithin = old })
	tryWithin = time.Second
	path := filepath.Join(t.TempDir(), "mac.conf")
	write(t, path, []byte("not a key"), 0o600)
	if err := reachVPS(t.Context(), path); err == nil {
		t.Error("no error for something that is no key")
	}
	write(t, path, []byte(key), 0o600)
	if err := reachVPS(t.Context(), path); !errors.Is(err, tunnel.ErrNoAnswer) {
		t.Errorf("without a VPS: %v", err)
	}
	far.start(t, "127.0.0.1:1")
	tryWithin = 3 * time.Second
	if err := reachVPS(t.Context(), path); err == nil || !strings.Contains(err.Error(), "which version") {
		t.Errorf("without a dashboard: %v", err)
	}
	tryWithin = 20 * time.Second
	time.AfterFunc(time.Second, func() { isReady.Store(true) })
	if err := reachVPS(t.Context(), path); err != nil {
		t.Errorf("a VPS that was starting: %v", err)
	}
}

func TestUpdateByHand(t *testing.T) {
	settings := filepath.Join(t.TempDir(), "copy.json")
	write(t, settings, []byte("{}"), 0o600)
	t.Setenv(copyFile, settings)
	// setUp installs a program with the version before. The steps are what happens to the copy in the background.
	setUp := func(t *testing.T, program []byte) (dir string, steps *[]string) {
		dir, steps = inTemp(t), &[]string{}
		is(t, "1.0.0")
		if program != nil {
			write(t, programIn(dir), program, 0o700)
			write(t, filepath.Join(dir, "mac.conf"), []byte(deviceKey(t)), 0o600)
			write(t, filepath.Join(dir, currentKey), []byte("mac.conf\n"), 0o600)
		}
		dashboardAnswers(t)
		begin := system.start
		system.stop = func() error { *steps = append(*steps, "stop"); return nil }
		system.start = func(program, key, logFile string) error {
			*steps = append(*steps, "start "+filepath.Base(key))
			if program != programIn(dir) || filepath.Dir(key) != dir || logFile != filepath.Join(dir, installedLog) {
				t.Errorf("starts %s with %s and %s", program, key, logFile)
			}
			return begin(program, key, logFile)
		}
		return dir, steps
	}
	check := func(t *testing.T, ctx context.Context, wantCode int, says string, wantSteps string, steps *[]string, dir string, installed []byte) {
		t.Helper()
		code, err := run(ctx, screen(t), []string{"update"})
		if code != wantCode || (err == nil) != (says == "") || err != nil && !strings.Contains(err.Error(), says) {
			t.Errorf("%d, %v", code, err)
		}
		if got := strings.Join(*steps, ", "); got != wantSteps {
			t.Errorf("the copy in the background: %s", got)
		}
		if got, _ := os.ReadFile(programIn(dir)); !bytes.Equal(got, installed) {
			t.Error("the wrong program is installed")
		}
		clean(programIn(dir), ".old")
		if left := filesIn(dir); slices.ContainsFunc(left, func(name string) bool { return strings.HasPrefix(name, leftoverPrefix) }) {
			t.Errorf("left %v", left)
		}
	}
	old := []byte("old")
	t.Run("newer", func(t *testing.T) {
		after := programOf(t, "1.1.0")
		dir, steps := setUp(t, old)
		write(t, filepath.Join(dir, skippedFile), []byte("1.1.0"), 0o600) // which only counts for the copy in the background
		offer(t, "1.1.0", after)
		check(t, t.Context(), exitDone, "", "stop, start mac.conf", steps, dir, after)
	})
	t.Run("broken", func(t *testing.T) {
		after := programOf(t, "1.1.0 broken")
		dir, steps := setUp(t, old)
		offer(t, "1.1.0", after)
		check(t, t.Context(), exitFailed, "this one is broken", "stop, start mac.conf", steps, dir, old)
	})
	t.Run("interrupted", func(t *testing.T) {
		after := programOf(t, "1.1.0 hangs")
		dir, steps := setUp(t, old)
		offer(t, "1.1.0", after)
		ctx, cancel := context.WithCancel(t.Context())
		stop := system.stop
		system.stop = func() error { time.AfterFunc(time.Second, cancel); return stop() }
		check(t, ctx, exitInterrupted, "stays", "stop, start mac.conf", steps, dir, old)
	})
	t.Run("a window has the port", func(t *testing.T) {
		dir, steps := setUp(t, old)
		offer(t, "1.1.0", []byte("x"))
		localHost = echo(t)
		system.start = func(string, string, string) error { *steps = append(*steps, "start"); return nil }
		check(t, t.Context(), exitFailed, "Another program", "stop, start", steps, dir, old)
	})
	t.Run("after a try that was cut off", func(t *testing.T) {
		dir, steps := setUp(t, []byte("tried"))
		write(t, filepath.Join(dir, beforeFile), old, 0o700)
		offer(t, "1.1.0", []byte("no program"))
		check(t, t.Context(), exitFailed, "stays", "stop, start mac.conf", steps, dir, old)
	})
	t.Run("without GitHub", func(t *testing.T) {
		dir, steps := setUp(t, old)
		t.Cleanup(release.UseForTest("", "http://127.0.0.1:1"))
		check(t, t.Context(), exitFailed, "GitHub", "", steps, dir, old)
	})
	t.Run("not for this computer", func(t *testing.T) {
		dir, steps := setUp(t, old)
		offerFile(t, "1.1.0", "vps-connect-plan9-amd64", []byte("x"))
		check(t, t.Context(), exitFailed, "nothing for this computer", "", steps, dir, old)
	})
	t.Run("a downloaded program that is the newest", func(t *testing.T) {
		dir, steps := setUp(t, old)
		offer(t, "1.0.0", []byte("x"))
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		opened := 0
		system.open = func() { opened++ }
		check(t, t.Context(), exitDone, "", "stop, start mac.conf", steps, dir, raw)
		if opened != 1 {
			t.Errorf("opened the browser %d times", opened)
		}
	})
	for name, list := range map[string]string{"its own": "1.0.0", "a list in between": "1.1.0", "the newest": "1.2.0"} {
		t.Run("an old download, and "+name, func(t *testing.T) {
			installed := programOf(t, "1.2.0")
			dir, steps := setUp(t, installed)
			offer(t, list, programOf(t, list))
			check(t, t.Context(), exitDone, "", "", steps, dir, installed)
		})
	}
	t.Run("the installed one is the newest", func(t *testing.T) {
		dir, steps := setUp(t, old)
		offer(t, "1.0.0", []byte("x"))
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(programIn(dir)); err != nil {
			t.Fatal(err)
		}
		if os.Link(self, programIn(dir)) != nil && os.Symlink(self, programIn(dir)) != nil {
			t.Skip("cannot make this program the installed one")
		}
		raw, _ := os.ReadFile(self)
		check(t, t.Context(), exitDone, "", "", steps, dir, raw)
	})
	t.Run("not installed", func(t *testing.T) {
		dir, steps := setUp(t, nil)
		check(t, t.Context(), exitFailed, "not installed", "", steps, dir, nil)
	})
	t.Run("a build for development", func(t *testing.T) {
		dir, steps := setUp(t, old)
		is(t, "")
		check(t, t.Context(), exitFailed, "development", "", steps, dir, old)
	})
}
