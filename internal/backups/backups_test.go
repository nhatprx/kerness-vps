package backups

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/store"
	"vps-control/internal/unixtest"
)

type fakeProjects struct {
	Projects
	list       []project.Snapshots
	free       uint64
	done       []string
	failure    error
	unfinished []string
	saved      project.Saved
}

func (f *fakeProjects) Read(ctx context.Context, name string, copy func(context.Context, project.Saved, string) error) error {
	return copy(ctx, f.saved, name)
}
func (f *fakeProjects) Write(_ context.Context, name string, _ project.Saved, _ bool, _ func(context.Context, string) error) error {
	f.done = append(f.done, "write "+name)
	return nil
}

func (f *fakeProjects) Snapshots(context.Context) ([]project.Snapshots, error) { return f.list, nil }
func (f *fakeProjects) Space(context.Context) (uint64, uint64, error)          { return f.free, 100 << 30, nil }
func (f *fakeProjects) TakeSnapshot(_ context.Context, name string, _ bool) error {
	f.done = append(f.done, "take "+name)
	return f.failure
}
func (f *fakeProjects) DeleteSnapshot(_ context.Context, name, snapshot string) error {
	f.done = append(f.done, "delete "+name+" "+snapshot)
	return nil
}

type fakeWorker struct {
	jobs    []job
	failure map[string]error // by subject
}

func (w *fakeWorker) stop() {}
func (w *fakeWorker) run(_ context.Context, j job, _ func(done, total uint64)) error {
	w.jobs = append(w.jobs, j)
	return w.failure[j.Subject]
}

type fixture struct {
	*Manager
	projects *fakeProjects
	worker   *fakeWorker
	mu       sync.Mutex
	alerts   map[string]string
	isPaused bool
}

// fakeRestic answers like the real one: 10 is no repository, 12 is a wrong password.
const fakeRestic = `#!/bin/sh
state=${RESTIC_REPOSITORY##*/}
state=$STATE_DIR/$state
case "$*" in
*"cat config"*) [ -f "$state" ] || exit 10; [ "$(cat "$state")" = "$RESTIC_PASSWORD" ] || exit 12; echo '{}' ;;
*init*) printf %s "$RESTIC_PASSWORD" >"$state" ;;
*snapshots*) echo '[]' ;;
esac
`

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "dashboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{projects: &fakeProjects{free: 50 << 30}, worker: &fakeWorker{}, alerts: map[string]string{}}
	for _, name := range []string{"config.json", "tunnel.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.Manager, err = New(Parts{
		Store: st, Projects: f.projects, Dir: dir, Cache: filepath.Join(dir, "cache"),
		Alert: func(key string, isBad bool, message string) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if delete(f.alerts, key); isBad {
				f.alerts[key] = message
			}
		},
		IsFunction: func(name string) bool { return name == "hello" }, Event: func(string, bool) {}, Export: func(string) error { return nil }, Import: func(string) error { return nil },
		IsPaused: func() bool { return f.isPaused }, Reconnect: func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.Manager.worker = f.worker
	f.program = filepath.Join(dir, "restic")
	script := strings.ReplaceAll(fakeRestic, "$STATE_DIR", dir)
	if err := os.WriteFile(f.program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestARequestDuringACopyIsNotForgotten(t *testing.T) {
	f := newFixture(t)
	start := time.Now()
	f.asked = start.Add(time.Minute)
	f.note(ofCopies, "project:shop", "The copy", start, nil)
	if !f.record(ofCopies, "project:shop").isDue(f.asked, start.Add(2*time.Minute)) {
		t.Fatal("The copy from before counts")
	}
}

func snapshot(name string, at time.Time, isAutomatic bool) project.Snapshot {
	return project.Snapshot{Name: name, CreatedAt: at.UnixMilli(), Automatic: isAutomatic}
}

func TestScheduledFollowsTheZoneOfTheOwner(t *testing.T) {
	s := settings{Settings: Settings{Time: "03:00", Zone: "Asia/Ho_Chi_Minh"}}
	for now, want := range map[string]string{
		"2026-05-02T19:59:00Z": "2026-05-01T20:00:00Z",
		"2026-05-02T20:00:00Z": "2026-05-02T20:00:00Z",
	} {
		at, _ := time.Parse(time.RFC3339, now)
		if got := s.scheduled(at).UTC().Format(time.RFC3339); got != want {
			t.Errorf("At %s the last backup was due at %s, want %s", now, got, want)
		}
	}
}

func TestSnapshotsAreTakenOnceAndRetriedLater(t *testing.T) {
	f := newFixture(t)
	f.projects.list = []project.Snapshots{{Project: "shop", CreatedAt: time.Now().AddDate(0, 0, -9)}, {Project: "new", CreatedAt: time.Now()}}
	f.projects.failure = errors.New("no luck")
	f.snapshotRound(t.Context())
	f.snapshotRound(t.Context())
	if want := []string{"take shop"}; !slices.Equal(f.projects.done, want) {
		t.Fatalf("Did %v, want %v", f.projects.done, want)
	}
	if message := f.alerts["backup:snapshot project:shop"]; !strings.Contains(message, "no luck") {
		t.Fatalf("The alert is %q", message)
	}
	f.projects.failure = nil
	r := f.results.Snapshots["project:shop"]
	r.Tried -= 2 * retryAfter.Milliseconds()
	f.results.Snapshots["project:shop"] = r
	f.snapshotRound(t.Context())
	f.snapshotRound(t.Context())
	if len(f.projects.done) != 2 || len(f.alerts) != 0 {
		t.Fatalf("Did %v, with the alerts %v", f.projects.done, f.alerts)
	}
}

func TestNothingStartsDuringAnUpdate(t *testing.T) {
	f := newFixture(t)
	f.isPaused = true
	f.settings.Target = &target{Confirmed: true}
	f.projects.list = []project.Snapshots{{Project: "shop"}}
	f.snapshotRound(t.Context())
	f.copyRound(t.Context())
	if len(f.projects.done)+len(f.worker.jobs)+len(f.ownSnapshots()) != 0 {
		t.Fatal("Something started")
	}
}

func TestOldSnapshotsGoButNeverTheLastOne(t *testing.T) {
	now := time.Now()
	old := expired([]project.Snapshot{
		snapshot("a", now.AddDate(0, 0, -20), true), snapshot("mine", now.AddDate(0, 0, -19), false),
		snapshot("b", now.AddDate(0, 0, -10), true), snapshot("c", now.AddDate(0, 0, -9), true),
	}, now.AddDate(0, 0, -7))
	if len(old) != 2 || old[0].Name != "a" || old[1].Name != "b" {
		t.Fatalf("Expired are %v", old)
	}
}

func TestAFullDiskGetsNoMoreSnapshots(t *testing.T) {
	f := newFixture(t)
	f.projects.free = 5 << 30
	now := time.Now()
	f.projects.list = []project.Snapshots{{Project: "shop", List: []project.Snapshot{
		snapshot("a", now.AddDate(0, 0, -3), true), snapshot("b", now.AddDate(0, 0, -2), true),
	}}}
	f.snapshotRound(t.Context())
	if want := []string{"delete shop a"}; !slices.Equal(f.projects.done, want) {
		t.Fatalf("Did %v, want %v", f.projects.done, want)
	}
	if f.alerts["backup:space"] == "" {
		t.Fatal("There is no alert")
	}
	if err := f.TakeSnapshot(t.Context(), "shop"); err == nil {
		t.Fatal("Took a snapshot")
	}
}

func TestNothingIsCopiedBeforeThePasswordIsSaved(t *testing.T) {
	unixtest.Needs(t, "a shell script in place of restic")
	f := newFixture(t)
	place := NewPlace{Endpoint: "https://s3.example.com", Bucket: "backups", Folder: "vps", AccessKey: "access", SecretKey: "secret"}
	password, err := f.Connect(t.Context(), place)
	if err != nil || len(password) != 29 {
		t.Fatalf("Connect returned %q and %v", password, err)
	}
	f.copyRound(t.Context())
	if err := f.Confirm(t.Context(), "wrong"); err == nil {
		t.Fatal("Accepted a wrong password")
	}
	if len(f.worker.jobs) != 0 {
		t.Fatal("Copied too early")
	}
	if err := f.Confirm(t.Context(), strings.ToLower(strings.ReplaceAll(password, "-", " "))); err != nil {
		t.Fatal(err)
	}
	f.RunNow()
	f.copyRound(t.Context())
	if len(f.worker.jobs) != 1 || f.worker.jobs[0].Subject != "folder:dashboard" {
		t.Fatalf("The jobs are %v", f.worker.jobs)
	}
	raw, err := json.Marshal(must(f.State(t.Context())))
	if err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), password) {
		t.Fatalf("The state shows a secret: %s, %v", raw, err)
	}

	// A new VPS finds these backups, and needs their password.
	other := newFixture(t)
	other.program = f.program
	if _, err := other.Connect(t.Context(), place); err == nil || !strings.Contains(err.Error(), "Enter their encryption password") {
		t.Fatalf("Without a password: %v", err)
	}
	place.Password = "AAAAA-AAAAA-AAAAA-AAAAA-AAAAA"
	if _, err := other.Connect(t.Context(), place); err == nil || !strings.Contains(err.Error(), "wrong") {
		t.Fatalf("With a wrong password: %v", err)
	}
	place.Password = password
	if shown, err := other.Connect(t.Context(), place); err != nil || shown != "" || !other.current().Target.Confirmed {
		t.Fatalf("With the password: %q, %v", shown, err)
	}
}

func TestDomainsOfSitesComeBackWithTheSettings(t *testing.T) {
	f := newFixture(t)
	f.projects.list = []project.Snapshots{{Project: "shop"}}
	var asked []string
	f.Reconnect = func(_ context.Context, name string) error { asked = append(asked, name); return nil }
	if err := f.takeOwnSnapshot(); err != nil {
		t.Fatal(err)
	}
	if err := f.RestoreFolder(t.Context(), dashboardFolder, f.ownSnapshots()[0].Name, ""); err != nil {
		t.Fatal(err)
	}
	if want := []string{"", "shop"}; !slices.Equal(asked, want) { // "" is for sites and Storage
		t.Errorf("Asked for the domains of %q, want %q", asked, want)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestBadPlacesAreRefused(t *testing.T) {
	good := NewPlace{Endpoint: "https://s3.example.com", Bucket: "backups", Folder: "vps", AccessKey: "access", SecretKey: "secret"}
	if _, err := good.check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*NewPlace){
		"plain http":        func(p *NewPlace) { p.Endpoint = "http://s3.example.com" },
		"public address":    func(p *NewPlace) { p.Endpoint = "http://8.8.8.8" },
		"path":              func(p *NewPlace) { p.Endpoint = "https://s3.example.com/bucket" },
		"user":              func(p *NewPlace) { p.Endpoint = "https://a:b@s3.example.com" },
		"file":              func(p *NewPlace) { p.Endpoint = "file:///etc" },
		"bucket with slash": func(p *NewPlace) { p.Bucket = "a/../b" },
		"folder with slash": func(p *NewPlace) { p.Folder = "a/b" },
		"empty folder":      func(p *NewPlace) { p.Folder = "" },
		"line in key":       func(p *NewPlace) { p.SecretKey = "secret\nX=1" },
		"line in password":  func(p *NewPlace) { p.Password = "a\nb" },
	} {
		p := good
		if change(&p); must2(p.check()) == nil {
			t.Errorf("Accepted: %s", name)
		}
	}
	good.Endpoint = "http://192.168.1.20:9000"
	if _, err := good.check(); err != nil {
		t.Errorf("A NAS at home: %v", err)
	}
}

func must2(_ repository, err error) error { return err }

func TestRootRefusesOtherJobs(t *testing.T) {
	unixtest.Needs(t, "the paths of the VPS")
	id := strings.Repeat("a", 64)
	good := []job{
		{Subject: "project:shop", Dataset: "projects/containers/shop@snapshot-copy-1"},
		{Subject: "project:shop", Dataset: "projects/containers/shop", Restore: id, From: "/run/vps-control-copy/data/shop/disk"},
		{Subject: "folder:dashboard", Path: "/var/lib/vps-control/backup"},
		{Subject: "folder:storage", Path: "/var/lib/vps-control-storage", Restore: id, From: "/var/lib/vps-control-storage"},
	}
	bad := []job{
		{},
		{Subject: "project:shop", Dataset: "projects/containers/shop"},                                                 // not a snapshot
		{Subject: "project:shop", Dataset: "projects/containers/shop@snapshot-a", Restore: id, From: "/run/a"},         // not writable
		{Subject: "project:shop", Dataset: "projects/../rpool/containers/shop", Restore: id, From: "/run/a"},           // elsewhere
		{Subject: "project:shop", Dataset: "-o/containers/shop@snapshot-a"},                                            // an option
		{Subject: "folder:etc", Path: "/etc"},                                                                          // not data
		{Subject: "folder:etc", Path: "/var/lib/../../etc"},                                                            // not data
		{Subject: "folder:x", Path: "/var/lib/vps-control", Restore: id, From: "/var/lib/vps-control"},                 // not restorable
		{Subject: "folder:x", Path: "/var/lib/incus", Restore: id, From: "/var/lib/incus"},                             // not restorable
		{Subject: "project:shop", Dataset: "projects/containers/shop", Restore: "--help", From: "/run/a"},              // an option
		{Subject: "--tag x", Path: "/var/lib/vps-control/backup"},                                                      // an option
		{Subject: "project:shop", Dataset: "projects/containers/shop@snapshot-a", Path: "/var/lib/vps-control/backup"}, // both
		{Subject: "project:shop", Dataset: "projects/containers/shop", Restore: id, From: "/run/a:/etc"},               // two paths
	}
	for _, j := range good {
		j.Repository.Endpoint = "https://s3.example.com"
		if err := j.check(); err != nil {
			t.Errorf("Refused %+v", j)
		}
	}
	for _, j := range bad {
		j.Repository.Endpoint = "https://s3.example.com"
		if j.check() == nil {
			t.Errorf("Accepted %+v", j)
		}
	}
}

func TestTheOwnerDoesNotWaitForTheBackground(t *testing.T) {
	turn := newTurn()
	started, ended := make(chan struct{}), make(chan error)
	go func() {
		ended <- turn.background(t.Context(), func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return context.Cause(ctx)
		})
	}()
	<-started
	err := turn.urgent(t.Context(), func() error {
		return turn.background(t.Context(), func(context.Context) error { t.Error("Ran at the same time"); return nil })
	})
	if !errors.Is(err, errInterrupted) {
		t.Errorf("A second background job got %v", err)
	}
	if err := <-ended; !errors.Is(err, errInterrupted) {
		t.Errorf("The background job ended with %v", err)
	}
}

func TestResticSaysWhyThePlaceDoesNotWork(t *testing.T) {
	unixtest.Needs(t, "a shell script in place of restic")
	f := newFixture(t)
	line := `Stat(<config/>) returned error, retrying after 1.03s: Stat: The specified bucket does not exist`
	script := "#!/bin/sh\nfor i in 1 2 3 4; do echo '" + line + "' >&2; done\nexec sleep 30\n"
	if err := os.WriteFile(f.program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := f.look(t.Context(), repository{Endpoint: "https://s3.example.com", Bucket: "b", Folder: "f"})
	if err == nil || !strings.HasSuffix(err.Error(), ": The specified bucket does not exist") || time.Since(start) > 10*time.Second {
		t.Fatalf("After %s: %v", time.Since(start), err)
	}
}

func TestAProtectedPlaceIsNoFailure(t *testing.T) {
	for reason, want := range map[string]bool{
		"The object is locked by the bucket policy.": true, "Access Denied because object protected by object lock.": true, "Access Denied.": false,
	} {
		if isProtected(requestError(reason)) != want {
			t.Errorf("Wrong for %q", reason)
		}
	}
	if isProtected(errors.New("Backup program: repository is already locked")) {
		t.Error("The lock of restic itself is something else")
	}
}
