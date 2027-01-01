//go:build !windows

package backups

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"vps-control/internal/project"
)

// connected has a place outside, with nothing in it.
func connected(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	password, err := f.Connect(t.Context(), somewhere)
	if err := errors.Join(err, f.Confirm(t.Context(), password)); err != nil {
		t.Fatal(err)
	}
	return f
}

var somewhere = NewPlace{Endpoint: "https://s3.example.com", Bucket: "backups", Folder: "vps", AccessKey: "access", SecretKey: "secret"}

// The sizes of files count holes in them, and hard links more than once.
func TestAProjectThatFitsComesBack(t *testing.T) {
	f := connected(t)
	f.used = func(context.Context, string) (uint64, error) { return 3 << 30, nil }
	f.projects.list = []project.Snapshots{{Project: "shop"}}
	f.copyRound(t.Context())
	about := string(f.worker.jobs[1].Description)
	if saved := new(description); json.Unmarshal([]byte(about), saved) != nil || saved.Used != 3<<30 {
		t.Fatalf("The copy says %s", about)
	}
	for _, c := range []struct {
		about string
		free  uint64
		fits  bool
	}{{about, 4 << 30, true}, {about, 2 << 30, false}, {`{"image":"debian/13"}`, 4 << 30, true}} {
		script := "#!/bin/sh\necho '" + c.about + "'\n"
		if err := os.WriteFile(f.program, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		f.copies = []Copy{{ID: "a", Size: 21 << 30, subject: "project:shop", path: "/x"}}
		f.projects.free, f.projects.done = c.free, nil
		warnings := 0
		f.Event = func(string, bool) { warnings++ }
		err := f.RestoreCopy(t.Context(), "shop", "a", "shop2")
		if (err == nil) != c.fits || (len(f.projects.done) == 1) != c.fits || (warnings == 1) != (c.about != about) {
			t.Errorf("%s with %d GB free: %v, did %v, %d warnings", c.about, c.free>>30, err, f.projects.done, warnings)
		}
	}
}

// Nothing is kept with a copy of Agent Pool, so nothing may be missed in it.
func TestThePoolComesBackWithEverything(t *testing.T) {
	f := connected(t)
	p := newFakePool(t)
	folder := p.Folder()
	folder.InUse = func() bool { return p.isInUse(p.folder) }
	folder.Restore = func(ctx context.Context, _ uint64, _ json.RawMessage, fill func(context.Context) error) error {
		return p.restore(ctx, p.folder, func(ctx context.Context) error { return errors.Join(p.fill(t)(ctx), fill(ctx)) })
	}
	f.Folders = append(f.Folders, folder)
	f.copyRound(t.Context())
	if len(f.worker.jobs) != 1 {
		t.Fatalf("Copied %v before Agent Pool was used", f.worker.jobs)
	}
	id := strings.Repeat("a", 64)
	script := `#!/bin/sh
case "$*" in
*snapshots*) echo '[{"id":"` + id + `","time":"2026-12-01T00:00:00Z","tags":["folder:pool"],"paths":["` + PoolDir + `"]}]' ;;
*dump*) echo "there is no description" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(f.program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	f.worker.jobs = nil
	for range 2 { // the second time it is here
		if err := f.RestoreEverything(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.worker.jobs) != 1 {
		t.Fatalf("Jobs %+v", f.worker.jobs)
	}
	if j := f.worker.jobs[0]; j.Path != PoolDir || j.Restore != id || j.From != PoolDir || j.check() != nil {
		t.Errorf("The job %+v", j)
	}
	state, err := f.State(t.Context())
	if at := slices.IndexFunc(state.Items, func(i Item) bool { return i.Name == "pool" }); err != nil || at < 0 || !state.Items[at].Exists || state.Items[at].Copies != 1 {
		t.Errorf("%+v, %v", state.Items, err)
	}
}

func TestAProjectSaysThatItUsedThePool(t *testing.T) {
	for about, want := range map[string]int{`{"image":"debian/13","pool":true}`: 1, `{"image":"debian/13"}`: 0} {
		f := connected(t)
		if err := os.WriteFile(f.program, []byte("#!/bin/sh\necho '"+about+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		f.copies = []Copy{{ID: "a", subject: "project:shop", path: "/x"}}
		told := 0
		f.Event = func(message string, ok bool) {
			if !ok && strings.Contains(message, "Agent Pool") {
				told++
			}
		}
		if err := f.RestoreCopy(t.Context(), "shop", "a", "shop"); err != nil || told != want {
			t.Errorf("%s: %v, told %d times", about, err, told)
		}
	}
}

// Both would have the same address.
func TestAnInstanceDoesNotComeBackOverAFunction(t *testing.T) {
	f := connected(t)
	f.copies = []Copy{{ID: "a", subject: "project:hello", path: "/x"}}
	if err := f.RestoreCopy(t.Context(), "hello", "a", "hello"); err == nil || !strings.Contains(err.Error(), "A function has the name hello") {
		t.Errorf("%v", err)
	}
	if len(f.worker.jobs) != 0 {
		t.Errorf("Jobs %+v", f.worker.jobs)
	}
}
