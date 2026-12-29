package hostupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"vps-control/internal/release"
	"vps-control/internal/unixtest"
)

const (
	oldVersion = "1.9.0"
	newVersion = "1.10.0"
	content    = "the new vps-setup"
)

var ourFile = release.Program("vps-setup", runtime.GOOS, runtime.GOARCH)

func fileOf(content string) release.File {
	sum := sha256.Sum256([]byte(content))
	return release.File{Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
}

func releaseOf(version, content string) release.Release {
	return release.Release{Version: version, Notes: "Better", Files: map[string]release.File{ourFile: fileOf(content)}}
}

// github has one release, signed with a key that this program trusts. It counts how often somebody asks for the newest.
type github struct {
	release release.Release
	sent    string // instead of the file that was signed
	forged  bool
	isAway  bool
	asked   int
}

func (g *github) start(t *testing.T) {
	t.Helper()
	public, key, err1 := ed25519.GenerateKey(nil)
	_, stranger, err2 := ed25519.GenerateKey(nil)
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.isAway {
			http.Error(w, "", http.StatusServiceUnavailable)
			return
		}
		switch path.Base(r.URL.Path) {
		case release.ManifestFile:
			g.asked++
			signer := key
			if g.forged {
				signer = stranger
			}
			raw, err := release.Seal(g.release, signer)
			if err != nil {
				t.Error(err)
			}
			w.Write(raw)
		case ourFile:
			io.WriteString(w, g.sent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(release.UseForTest(base64.StdEncoding.EncodeToString(public)+"\n", server.URL))
}

// computer has an old version, made of small texts.
type computer struct {
	Host
	t        *testing.T
	top      string
	broken   bool // the new version
	started  bool // the agent
	installs int
	program  string // that Install got
	steps    int
	cutAt    int // the step at which the power goes; 0 for never
}

type powerCut struct{}

func newComputer(t *testing.T) *computer {
	t.Helper()
	c := &computer{t: t, top: t.TempDir(), started: true}
	c.Host = Host{Folder: c.at("programs"), Work: c.at("work"), Installed: oldVersion, Keep: c.files("vps-agent", "script", "added", "vps-setup"), cut: c.count}
	for _, folder := range []string{c.Folder, c.Work} {
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c.write("vps-agent", "old agent")
	c.write("script", "old script")
	c.write("vps-setup", oldVersion)
	c.write("foreign", "not ours")
	// As the new vps-setup does it: the agent first, and itself last. "added" is a file that the old version did not have.
	c.Install = func(_ context.Context, program string) error {
		c.count()
		raw, _ := os.ReadFile(program)
		c.installs, c.program, c.started = c.installs+1, string(raw), false
		c.write("vps-agent", "new a") // an ordinary write that was cut off
		c.count()
		c.write("vps-agent", "new agent")
		c.write("added", "added")
		c.count()
		if err := os.Remove(c.at("programs", "script")); err != nil { // as between the two names of a program that runs on Windows
			return err
		}
		c.count()
		c.write("script", "new script")
		if c.broken {
			return errors.New("it is broken")
		}
		c.started = true
		c.count()
		from := c.at("work", "new", "setup")
		if err := os.WriteFile(from, []byte(newVersion), 0o700); err != nil {
			return err
		}
		return Replace(from, c.at("programs", "vps-setup"))
	}
	c.Restart = func(ctx context.Context) error {
		c.count()
		c.started = true
		return ctx.Err()
	}
	return c
}

func (c *computer) at(names ...string) string {
	return filepath.Join(append([]string{c.top}, names...)...)
}

func (c *computer) files(names ...string) (paths []string) {
	for _, name := range names {
		paths = append(paths, c.at("programs", name))
	}
	return paths
}

func (c *computer) write(name, text string) {
	if err := os.WriteFile(c.at("programs", name), []byte(text), 0o700); err != nil {
		c.t.Fatal(err)
	}
}

func (c *computer) read(name string) string {
	raw, _ := os.ReadFile(c.at("programs", name))
	return string(raw)
}

func (c *computer) count() {
	if c.steps++; c.steps == c.cutAt {
		panic(powerCut{})
	}
}

const (
	allOld = `["old agent" "old script" "" "1.9.0" "not ours"]`
	allNew = `["new agent" "new script" "added" "1.10.0" "not ours"]`
)

func (c *computer) state() string {
	return fmt.Sprintf("%q", []string{c.read("vps-agent"), c.read("script"), c.read("added"), c.read("vps-setup"), c.read("foreign")})
}

func (c *computer) status() Status {
	c.t.Helper()
	s, err := ReadStatus(c.Folder)
	if err != nil || s == nil {
		c.t.Fatalf("status %v, %v", s, err)
	}
	return *s
}

// leftovers are what should not be there after an update.
func (c *computer) leftovers() (names []string) {
	for folder, wanted := range map[string][]string{
		"work": {"lock", "tried", "wentBack"}, "programs": {"vps-agent", "script", "added", "vps-setup", "foreign", StatusFile},
	} {
		entries, err := os.ReadDir(c.at(folder))
		if err != nil {
			c.t.Fatal(err)
		}
		for _, e := range entries {
			if !slices.Contains(wanted, e.Name()) {
				names = append(names, folder+"/"+e.Name())
			}
		}
	}
	return names
}

func (c *computer) waited(since time.Duration) {
	at := time.Now().Add(-since)
	if err := os.Chtimes(c.at("work", "tried"), at, at); err != nil {
		c.t.Fatal(err)
	}
}

func TestUpdateAndGoingBack(t *testing.T) {
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	for _, broken := range []bool{false, true} {
		c := newComputer(t)
		c.broken = broken
		if err := c.Run(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		want, stage, reason := allNew, Done, ""
		if broken {
			want, stage, reason = allOld, Undone, "The installation failed: it is broken"
		}
		s := c.status()
		if got := c.state(); got != want || !c.started || c.program != content {
			t.Errorf("broken %v: %s, started %v, installed %q", broken, got, c.started, c.program)
		}
		if s.Stage != stage || s.Error != reason || s.Version != newVersion || s.From != oldVersion || time.Since(time.UnixMilli(s.At)) > time.Minute {
			t.Errorf("broken %v: %+v", broken, s)
		}
		if left := c.leftovers(); left != nil {
			t.Errorf("broken %v: left behind %v", broken, left)
		}
	}
}

func TestRefusalsChangeNothing(t *testing.T) {
	good := releaseOf(newVersion, content)
	elsewhere := good
	elsewhere.Files = map[string]release.File{"vps-setup-plan9-amd64": fileOf(content)}
	for name, tc := range map[string]struct {
		github github
		change func(c *computer)
		why    string
	}{
		"older":               {github{release: releaseOf("1.8.0", content)}, nil, "not newer"},
		"the same":            {github{release: releaseOf(oldVersion, content)}, nil, "not newer"},
		"forged":              {github{release: good, forged: true}, nil, "not signed"},
		"an exchanged file":   {github{release: good, sent: "the bad vps-setup"}, nil, "damaged or was exchanged"},
		"half a file":         {github{release: good, sent: content[1:]}, nil, "damaged or was exchanged"},
		"not for this one":    {github{release: elsewhere}, nil, "nothing for this computer"},
		"GitHub is away":      {github{release: good, isAway: true}, nil, "busy"},
		"a development one":   {github{release: good}, func(c *computer) { c.Installed = "" }, "development"},
		"a folder in the way": {github{release: good}, func(c *computer) { c.Keep = append(c.Keep, c.at("programs")) }, "not a plain file"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.github.sent == "" {
				tc.github.sent = content
			}
			tc.github.start(t)
			c := newComputer(t)
			if tc.change != nil {
				tc.change(c)
			}
			c.Restart = func(context.Context) error { t.Error("restarted"); return nil }
			if err := c.Run(t.Context(), true); err != nil {
				t.Error(err)
			}
			if c.state() != allOld || c.installs != 0 || c.leftovers() != nil {
				t.Errorf("%s, installed %d times, left %v", c.state(), c.installs, c.leftovers())
			}
			if s := c.status(); s.Stage != Refused || !strings.Contains(s.Error, tc.why) || s.From != c.Installed {
				t.Errorf("%+v", s)
			}
		})
	}
}

// The VPS chooses the moment, and nothing else. So it must not choose too often.
func TestTwoStartsWithinTenMinutes(t *testing.T) {
	g := &github{release: releaseOf(oldVersion, content), sent: content}
	g.start(t)
	c := newComputer(t)
	run := func(when string, asked int, reason string) {
		t.Helper()
		if err := c.Run(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		if s := c.status(); g.asked != asked || s.Stage != Refused || !strings.Contains(s.Error, reason) {
			t.Errorf("%s: asked GitHub %d times, %+v", when, g.asked, s)
		}
	}
	run("first", 1, "not newer")
	g.release = releaseOf(newVersion, content)
	run("at once", 1, "Try again in 10 min")
	c.waited(9*time.Minute + 30*time.Second)
	run("a bit early", 1, "Try again in 1 min")
	if err := c.Run(t.Context(), false); err != nil || g.asked != 1 || c.state() != allOld {
		t.Errorf("the start of the computer: %v, asked %d times", err, g.asked)
	}
	if info, err := os.Stat(c.at("work", "tried")); err != nil || time.Since(info.ModTime()) < 9*time.Minute {
		t.Error("a refused one counts as a try, so a click every minute would block it for good")
	}
	c.waited(betweenTries + time.Second)
	if err := c.Run(t.Context(), true); err != nil || c.state() != allNew || c.status().Stage != Done {
		t.Errorf("%v, %s, %+v", err, c.state(), c.status())
	}
	c.waited(-time.Hour)
	c.Installed = newVersion
	run("after the clock was put back", 3, "not newer")
}

func TestStartOfTheComputerDoesNothing(t *testing.T) {
	g := &github{release: releaseOf(newVersion, content), sent: content}
	g.start(t)
	c := newComputer(t)
	c.Restart = func(context.Context) error { t.Error("restarted"); return nil }
	if err := c.Run(t.Context(), false); err != nil || g.asked != 0 || c.state() != allOld {
		t.Errorf("%v, asked %d times, %s", err, g.asked, c.state())
	}
	if s, err := ReadStatus(c.Folder); s != nil || err != nil {
		t.Errorf("%+v, %v", s, err)
	}
}

// survives runs work until the power goes.
func (c *computer) survives(work func() error) (err error, ok bool) {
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

// boot is the start of the computer: with the program that is there now, and with the list of files of that one.
func (c *computer) boot(now bool) (ok bool) {
	next := c.Host
	if next.Installed = c.read("vps-setup"); next.Installed == newVersion {
		next.Keep = append(c.files("foreign", "newest"), c.Keep...)
	}
	err, ok := c.survives(func() error { return next.Run(c.t.Context(), now) })
	if err != nil {
		c.t.Fatal(err)
	}
	return ok
}

func TestPowerCutAnywhere(t *testing.T) {
	flushAll = func([]string) {}
	t.Cleanup(func() { flushAll = flush })
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	for _, broken := range []bool{false, true} {
		steps, stages := 0, map[Stage]int{}
		for first := 1; ; first++ {
			isLast := false
			for second := 0; ; second++ {
				c := newComputer(t)
				c.broken, c.cutAt = broken, first
				if _, ok := c.survives(func() error { return c.Run(t.Context(), true) }); ok {
					isLast = true
					break
				}
				c.steps, c.cutAt = 0, second
				// The agent can ask for an update before the start of the computer has put anything back.
				ok := c.boot(second%2 == 1 && exists(c.at("work", "previous")))
				if !ok {
					c.cutAt = 0
					c.boot(false)
				}
				where := fmt.Sprintf("cut at %d and %d, broken %v", first, second, broken)
				if s, err := ReadStatus(c.Folder); s == nil && err == nil && c.state() == allOld && c.installs == 0 {
					break // the power went before anything began
				}
				got, s := c.state(), c.status()
				if (got != allOld || s.Stage != Undone && s.Stage != Refused) && (got != allNew || s.Stage != Done || broken) {
					t.Fatalf("%s: %+v says %s", where, s, got)
				}
				if (s.Error == "") != (s.Stage == Done) || s.From != oldVersion || !c.started && c.installs > 0 {
					t.Fatalf("%s: %+v, started %v", where, s, c.started)
				}
				if left := c.leftovers(); left != nil {
					t.Fatalf("%s: left behind %v", where, left)
				}
				stages[s.Stage]++
				if ok && second > 0 {
					break // the recovery has fewer steps than this
				}
				if got == allOld && second == 0 { // and it can still be updated
					c.cutAt, c.broken = 0, false
					c.waited(betweenTries)
					if c.boot(true); c.state() != allNew || c.status().Stage != Done {
						t.Fatalf("%s: the next update: %s, %+v", where, c.state(), c.status())
					}
				}
			}
			if isLast {
				break
			}
			steps = first
		}
		if steps < 15 || stages[Undone] == 0 || stages[Refused] == 0 || (stages[Done] == 0) != broken {
			t.Errorf("broken %v: %d steps, %v", broken, steps, stages)
		}
	}
}

// What an earlier try could not put back is not lost.
func TestGoingBackThatGetsStuck(t *testing.T) {
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	c := newComputer(t)
	install := c.Install
	c.broken = true
	copied, away := c.at("work", "previous", "0"), c.at("away")
	c.Install = func(ctx context.Context, program string) error {
		return errors.Join(install(ctx, program), os.Rename(copied, away)) // stands for a disk that cannot be read
	}
	for _, now := range []bool{true, false, true} {
		if err := c.Run(t.Context(), now); err == nil {
			t.Error("no error")
		}
		s := c.status()
		if c.read("script") != "old script" || !c.started || !exists(c.at("work", "previous")) || c.installs != 1 {
			t.Errorf("%s, started %v, installed %d times", c.state(), c.started, c.installs)
		}
		if s.Stage != Undone || !strings.HasPrefix(s.Error, "The installation failed: it is broken") || strings.Count(s.Error, halfway) != 1 {
			t.Errorf("%+v", s)
		}
	}
	// The VPS can ask again and again, but that does not restart the programs each time.
	c.started = false
	if err := c.Run(t.Context(), true); err == nil || !strings.Contains(err.Error(), "only a moment ago") || c.started {
		t.Errorf("asked again: %v, started %v", err, c.started)
	}
	if err := os.Rename(away, copied); err != nil {
		t.Fatal(err)
	}
	if err := c.Run(t.Context(), false); err != nil || c.state() != allOld || c.leftovers() != nil {
		t.Errorf("%v, %s, left %v", err, c.state(), c.leftovers())
	}
	if s := c.status(); s.Stage != Undone || s.Version != newVersion || strings.Contains(s.Error, halfway) {
		t.Errorf("%+v", s)
	}
}

// used is how much space all the files of the computer take.
func (c *computer) used() (size int64) {
	err := filepath.WalkDir(c.top, func(_ string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		info, err := e.Info()
		if err == nil {
			size += info.Size()
		}
		return err
	})
	if err != nil {
		c.t.Fatal(err)
	}
	return size
}

// fill makes a disk for the computer that has room for so many bytes in all.
func (c *computer) fill(size int64) {
	write = func(to io.Writer, from io.Reader) (int64, error) {
		n, err := io.Copy(to, io.LimitReader(from, max(size-c.used(), 0)))
		if rest, _ := io.Copy(io.Discard, from); err == nil && rest > 0 {
			err = errors.New("the disk is full")
		}
		return n, err
	}
	c.t.Cleanup(func() { write = io.Copy })
}

// The disk gets a bit bigger each time, so it is full at every point once.
func TestDiskFull(t *testing.T) {
	const kB = 1000
	pad := func(text string, size int) string { return text + strings.Repeat(" ", size-len(text)) }
	download := pad(content, 100*kB)
	(&github{release: releaseOf(newVersion, download), sent: download}).start(t)
	flushAll = func([]string) {}
	t.Cleanup(func() { flushAll = flush })

	stages, sizes := map[Stage]int{}, []int64{}
	for size := int64(230 * kB); size < 600*kB; size += 5*kB + 1 {
		sizes = append(sizes, size)
	}
	for size := int64(400 * kB); size < 402*kB; size += 60 { // the old programs just fit, but maybe not the small files
		sizes = append(sizes, size)
	}
	for _, size := range sizes {
		c := newComputer(t)
		c.write("vps-agent", pad("old agent", 60*kB))
		c.write("vps-setup", pad(oldVersion, 90*kB))
		before := c.state()
		var installFailed bool
		c.Install = func(_ context.Context, program string) error {
			c.installs++
			for _, path := range c.Keep {
				to, err := os.Create(path)
				if err != nil {
					return err
				}
				_, err = write(to, strings.NewReader(pad("new", 80*kB)))
				if err = errors.Join(err, to.Close()); err != nil {
					installFailed = true
					return err
				}
			}
			return nil
		}
		c.fill(size)
		if err := c.Run(t.Context(), true); err != nil {
			t.Fatalf("%d bytes: %v", size, err)
		}
		s := c.status()
		stages[s.Stage]++
		if left := c.leftovers(); left != nil {
			t.Errorf("%d bytes: left behind %v", size, left)
		}
		if (s.Stage == Done) != (c.state() != before) {
			t.Errorf("%d bytes: %+v, but the programs do not fit to that", size, s)
		}
		if s.Stage != Done && !strings.Contains(s.Error, "the disk is full") || strings.Contains(s.Error, halfway) {
			t.Errorf("%d bytes: %+v", size, s)
		}
		if installFailed && s.Stage != Undone || c.installs > 0 && s.Stage == Refused {
			t.Errorf("%d bytes: %+v, installed %d times", size, s, c.installs)
		}
	}
	if stages[Refused] == 0 || stages[Undone] == 0 || stages[Done] == 0 {
		t.Errorf("not everything was tried: %v", stages)
	}
}

// The power went while the copies of the old programs filled the disk.
func TestStartWithLeftoversThatFillTheDisk(t *testing.T) {
	c := newComputer(t)
	if err := writeStatus(c.Folder, Status{Stage: Downloading, Version: newVersion, From: oldVersion}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(c.at("work", "previous.new"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.at("work", "previous.new", "0"), make([]byte, 5000), 0o600); err != nil {
		t.Fatal(err)
	}
	c.fill(5000)
	if err := c.Run(t.Context(), false); err != nil || c.leftovers() != nil {
		t.Errorf("%v, left %v", err, c.leftovers())
	}
	if s := c.status(); s.Stage != Refused || s.Error != "The update was interrupted" {
		t.Errorf("%+v", s)
	}
}

// The VPS is on the same disk, and can take the last space at any moment.
func TestSomebodyElseFillsTheDisk(t *testing.T) {
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	for _, broken := range []bool{false, true} {
		c := newComputer(t)
		c.broken = broken
		const size = 10000
		c.fill(size)
		takeTheRest := func() error { return os.WriteFile(c.at("vps"), make([]byte, size-c.used()), 0o600) }
		install, stage := c.Install, Done
		if broken {
			c.Restart, stage = func(context.Context) error { return takeTheRest() }, Undone
		} else {
			c.Install = func(ctx context.Context, program string) error {
				return errors.Join(install(ctx, program), takeTheRest())
			}
		}
		if err := c.Run(t.Context(), true); err != nil || c.leftovers() != nil {
			t.Errorf("broken %v: %v, left %v", broken, err, c.leftovers())
		}
		if s := c.status(); s.Stage != stage {
			t.Errorf("broken %v: %+v", broken, s)
		}
	}
}

func TestHalfFilesDoNotStay(t *testing.T) {
	c := newComputer(t)
	c.write("foreign", strings.Repeat("a long text", 100))
	c.fill(c.used() + 20)
	if err := Replace(c.at("programs", "foreign"), c.at("programs", "script")); err == nil || c.leftovers() != nil {
		t.Errorf("a program: %v, left %v", err, c.leftovers())
	}
	if err := writeStatus(c.Folder, Status{Stage: Done}); err == nil || c.leftovers() != nil {
		t.Errorf("the status: %v, left %v", err, c.leftovers())
	}
	if got := c.read("script"); got != "old script" {
		t.Errorf("the script is %q", got)
	}
}

func TestOldProgramsThatDoNotStartBlockNothing(t *testing.T) {
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	c := newComputer(t)
	c.broken = true
	c.Restart = func(context.Context) error { return errors.New("no such service") }
	if err := c.Run(t.Context(), true); err == nil || c.state() != allOld || c.leftovers() != nil {
		t.Errorf("%v, %s, left %v", err, c.state(), c.leftovers())
	}
	if s := c.status(); s.Stage != Undone || !strings.HasSuffix(s.Error, "it is broken. The old programs could not be started: no such service") {
		t.Errorf("%+v", s)
	}
}

// The power goes after the reason was written, and the second time all works.
func TestTheReasonOnlySaysWhatIsStillTrue(t *testing.T) {
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	c := newComputer(t)
	c.broken = true
	restart := c.Restart
	c.Restart = func(context.Context) error { return errors.New("no such service") }
	c.cut = func() {
		if s, _ := ReadStatus(c.Folder); s != nil && s.Stage == Undone {
			panic(powerCut{})
		}
	}
	if _, ok := c.survives(func() error { return c.Run(t.Context(), true) }); ok {
		t.Fatal("the power did not go")
	}
	if s := c.status(); !strings.HasSuffix(s.Error, "no such service") {
		t.Errorf("%+v", s)
	}
	c.cut, c.Restart = nil, restart
	if err := c.Run(t.Context(), false); err != nil {
		t.Error(err)
	}
	if s := c.status(); s.Stage != Undone || !strings.HasSuffix(s.Error, "it is broken") {
		t.Errorf("%+v", s)
	}
}

func TestStoppedDuringTheDownload(t *testing.T) {
	g := &github{release: releaseOf(newVersion, content), sent: content}
	g.start(t)
	c := newComputer(t)
	ctx, stop := context.WithCancel(t.Context())
	c.Latest = func(ctx context.Context) (release.Release, error) { stop(); return release.Latest(ctx) }
	if err := c.Run(ctx, true); err != nil || c.state() != allOld {
		t.Errorf("%v, %s", err, c.state())
	}
	if s := c.status(); s.Stage != Refused || s.Error != "The update was stopped" {
		t.Errorf("%+v", s)
	}
}

// A build for development has no version, like an update that was cut off before it knew one.
func TestABuildForDevelopmentWasNotUpdated(t *testing.T) {
	c := newComputer(t)
	c.Installed = ""
	if err := writeStatus(c.Folder, Status{Stage: Downloading}); err != nil {
		t.Fatal(err)
	}
	if err := c.Run(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if s := c.status(); s.Stage != Refused {
		t.Errorf("%+v", s)
	}
}

func TestOnlyOurLeftoversAreDeleted(t *testing.T) {
	c := newComputer(t)
	for _, name := range []string{"vps-setup-my-backup.old", "vps-setup-2026.old", "vps-setup-0123abcd.old", "vps-setup.new"} {
		c.write(name, "")
	}
	if err := c.Run(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if left := c.leftovers(); len(left) != 2 {
		t.Errorf("left %v", left)
	}
}

// The status is written with all rights. A link in its place must not lead to another file.
func TestTheStatusFollowsNoLink(t *testing.T) {
	unixtest.Needs(t, "links")
	c := newComputer(t)
	if err := os.Symlink(c.at("programs", "foreign"), c.at("programs", StatusFile+".new")); err != nil {
		t.Fatal(err)
	}
	if err := writeStatus(c.Folder, Status{Stage: Done}); err != nil || c.read("foreign") != "not ours" || c.status().Stage != Done {
		t.Errorf("%v, %q", err, c.read("foreign"))
	}
}

func TestStoppedInTheMiddle(t *testing.T) {
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	c := newComputer(t)
	c.broken = true
	ctx, stop := context.WithCancel(t.Context())
	install := c.Install
	c.Install = func(ctx context.Context, program string) error {
		stop()
		<-ctx.Done()
		return install(ctx, program)
	}
	if err := c.Run(ctx, true); err != nil || c.state() != allOld || !c.started {
		t.Errorf("%v, %s, started %v", err, c.state(), c.started)
	}
	if s := c.status(); s.Stage != Undone || s.Error != "The update was stopped" {
		t.Errorf("%+v", s)
	}
}

func TestOnlyOneAtATime(t *testing.T) {
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	c := newComputer(t)
	install := c.Install
	c.Install = func(ctx context.Context, program string) error {
		if err := c.Run(ctx, false); !errors.Is(err, ErrBusy) {
			t.Errorf("a second one: %v", err)
		}
		if _, err := TakeOver(c.Work); !errors.Is(err, ErrBusy) {
			t.Errorf("an installer: %v", err)
		}
		return install(ctx, program)
	}
	if err := c.Run(t.Context(), true); err != nil || c.state() != allNew {
		t.Errorf("%v, %s", err, c.state())
	}
}

// Somebody opens a newer installer after a power cut, before the old files were put back. They must stay away then.
func TestInstallerByHandTakesOver(t *testing.T) {
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	c := newComputer(t)
	c.cutAt = 1 << 30
	install := c.Install
	c.Install = func(ctx context.Context, program string) error {
		_ = install(ctx, program)
		panic(powerCut{})
	}
	if _, ok := c.survives(func() error { return c.Run(t.Context(), true) }); ok || !exists(c.at("work", "previous")) {
		t.Fatal("not cut off")
	}
	done, err := TakeOver(c.Work)
	if err != nil {
		t.Fatal(err)
	}
	c.write("vps-agent", "agent by hand")
	if err := c.Run(t.Context(), false); !errors.Is(err, ErrBusy) {
		t.Errorf("an update while the installer is open: %v", err)
	}
	done()
	if err := c.Run(t.Context(), false); err != nil || c.read("vps-agent") != "agent by hand" || c.leftovers() != nil {
		t.Errorf("%v, %s, left %v", err, c.state(), c.leftovers())
	}
}

func TestWhoMayReadWhat(t *testing.T) {
	unixtest.Needs(t, "modes of files")
	(&github{release: releaseOf(newVersion, content), sent: content}).start(t)
	c := newComputer(t)
	c.broken = true
	if err := os.Chmod(c.at("programs", "script"), 0o640); err != nil {
		t.Fatal(err)
	}
	mode := func(names ...string) os.FileMode {
		info, err := os.Stat(c.at(names...))
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	install := c.Install
	c.Install = func(ctx context.Context, program string) error {
		if got := mode("work", "new", ourFile); got != 0o700 {
			t.Errorf("the new program has the mode %o", got)
		}
		if got := mode("work", "previous"); got != 0o700 {
			t.Errorf("previous has the mode %o", got)
		}
		return errors.Join(install(ctx, program), os.Chmod(c.at("programs", "script"), 0o600))
	}
	if err := c.Run(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if got := mode("programs", StatusFile); got != 0o644 {
		t.Errorf("the status has the mode %o", got)
	}
	if got := mode("programs", "script"); got != 0o640 {
		t.Errorf("the script has the mode %o", got)
	}
}
