//go:build !windows

package backups

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/store"
)

// newVPS is connected to a place with the backups of a VPS that is gone. calls returns what restic was asked to restore or delete.
func newVPS(t *testing.T, list string) (f *fixture, calls func() string) {
	t.Helper()
	f = newFixture(t)
	log := filepath.Join(f.Dir, "calls")
	saveOld(t, f, settings{Settings: yearly, Target: &target{Confirmed: true}})
	script := "#!/bin/sh\ncase \"$*\" in\n*config*) echo '{}' ;;\n*snapshots*) echo '" + list + "' ;;\n*restore*) echo \"$*\" >>" + log + "; for last; do :; done; cp " + f.Dir + "/old/* \"$last\" ;;\n*forget*|*prune*) echo \"$*\" >>" + log + " ;;\n*stats*) echo '{}' ;;\nesac\n"
	if err := os.WriteFile(f.program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	place := NewPlace{Endpoint: "https://s3.example.com", Bucket: "backups", Folder: "vps", AccessKey: "access", SecretKey: "secret", Password: "of the old VPS"}
	if _, err := f.Connect(t.Context(), place); err != nil {
		t.Fatal(err)
	}
	return f, func() string { raw, _ := os.ReadFile(log); return string(raw) }
}

// yearly is what the owner of the lost VPS chose.
var yearly = Settings{Time: "04:30", Zone: "Asia/Tokyo", SnapshotDays: 3, CopyDays: 365, UploadMbit: 20}

// saveOld sets which dashboard settings are in the copy.
func saveOld(t *testing.T, f *fixture, value any) {
	t.Helper()
	dir := filepath.Join(f.Dir, "old")
	if err := errors.Join(os.RemoveAll(dir), os.Mkdir(dir, 0o700)); err != nil {
		t.Fatal(err)
	}
	old, err := store.Open(filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := errors.Join(old.SetBackups(value), old.SaveCopy(filepath.Join(dir, databaseFile))); err != nil {
		t.Fatal(err)
	}
}

const oldCopy = `[{"id":"OLD","time":"2026-12-29T03:00:00Z","tags":["folder:dashboard"],"paths":["/old"]}]`

// The empty settings of a new VPS would be the newest copy, and "Restore everything" would bring those back.
func TestANewVPSCopiesNothingBeforeItsOwnerHasRestored(t *testing.T) {
	f, calls := newVPS(t, oldCopy)
	f.RunNow()
	f.results.Upkeep.OK = 0 // is due
	f.copyRound(t.Context())
	if len(f.worker.jobs) != 0 || calls() != "" {
		t.Fatalf("Copied %v and ran %q", f.worker.jobs, calls())
	}
	if p := must(f.State(t.Context())).Place; !p.Waiting || !p.Listed {
		t.Fatalf("The place is %+v", p)
	}

	// It stays like that after a restart, and with new keys.
	again, err := New(f.Parts)
	if err != nil || !again.current().Target.Waiting {
		t.Fatalf("After a restart: %+v, %v", again.current().Target, err)
	}
	if _, err := f.Connect(t.Context(), NewPlace{Endpoint: "https://s3.example.com", Bucket: "backups", Folder: "vps", AccessKey: "other", SecretKey: "secret"}); err != nil || !f.current().Target.Waiting {
		t.Fatalf("With new keys: %+v, %v", f.current().Target, err)
	}

	if err := f.RestoreEverything(t.Context()); err != nil || !strings.Contains(calls(), "restore OLD:/old") {
		t.Fatalf("Restored %q, %v", calls(), err)
	}
	firstRoundKeepsOldCopies(t, f, calls)
	if got := f.current(); got.Settings != yearly || got.Target.Password != "of the old VPS" || !strings.Contains(calls(), "--keep-within 365d") {
		t.Fatalf("The schedule is %+v, and it ran %q", got.Settings, calls())
	}
}

// The default would delete what the owner of the lost VPS wanted to keep.
func TestNothingIsDeletedWhileItsAgeIsNotKnown(t *testing.T) {
	const noSettings = `[{"id":"OLD","time":"2026-12-29T03:00:00Z","tags":["project:shop"],"paths":["/old"]}]`
	for name, c := range map[string]struct {
		list string
		old  any
	}{
		"damaged":           {oldCopy, "damaged"},
		"not valid":         {oldCopy, settings{Settings: Settings{Time: "3", CopyDays: 1}}},
		"not known already": {oldCopy, settings{Settings: Settings{Time: "03:00", SnapshotDays: 7, CopyDays: 30}, Target: &target{KeepAll: true}}},
		"nothing saved":     {oldCopy, settings{}},
		"no settings":       {noSettings, settings{}},
	} {
		t.Run(name, func(t *testing.T) {
			f, calls := newVPS(t, c.list)
			var events []string
			f.Event = func(message string, _ bool) { events = append(events, message) }
			saveOld(t, f, c.old)
			f.projects.list = []project.Snapshots{{Project: "shop"}}
			if err := f.RestoreEverything(t.Context()); err != nil || f.current().Target.Waiting {
				t.Fatalf("Restore returned %v, and the target is %+v", err, f.current().Target)
			}
			if len(events) == 0 || !strings.Contains(events[len(events)-1], "none of them are deleted") {
				t.Errorf("The owner was told %q", events)
			}
			later := func() {
				t.Helper()
				f.results.Upkeep = record{OK: time.Now().AddDate(0, 0, -8).UnixMilli()}
				f.copyRound(t.Context())
			}
			now := f.current().Settings
			now.Zone = "Asia/Tokyo"
			if err := errors.Join(f.StartHere(), f.SaveSettings(now)); err != nil { // the page tells the zone by itself
				t.Fatal(err)
			}
			if later(); strings.Contains(calls(), "forget") || !strings.Contains(calls(), "prune") {
				t.Fatalf("It ran %q", calls())
			}
			if err := f.SaveSettings(now); err != nil { // now it is a choice
				t.Fatal(err)
			}
			if later(); !strings.Contains(calls(), "forget") {
				t.Fatalf("After the choice it ran %q", calls())
			}
		})
	}
}

func TestGoingBackNeverShortensHowLongBackupsStay(t *testing.T) {
	f := newFixture(t)
	early := Settings{Time: "05:00", Zone: "Asia/Tokyo", SnapshotDays: 7, CopyDays: 30, UploadMbit: 9}
	if err := errors.Join(f.SaveSettings(early), f.takeOwnSnapshot(), f.SaveSettings(Settings{Time: "03:00", Zone: "Asia/Seoul", SnapshotDays: 60, CopyDays: 365})); err != nil {
		t.Fatal(err)
	}
	if err := f.RestoreFolder(t.Context(), dashboardFolder, f.ownSnapshots()[0].Name, ""); err != nil {
		t.Fatal(err)
	}
	early.SnapshotDays, early.CopyDays = 60, 365
	if got := f.current().Settings; got != early {
		t.Fatalf("The settings are %+v, want %+v", got, early)
	}
}

// The owner of the lost VPS may have changed the number since.
func TestAnOlderCopyDoesNotTellHowLongCopiesStay(t *testing.T) {
	f, calls := newVPS(t, `[{"id":"OLDER","time":"2026-01-29T03:00:00Z","tags":["folder:dashboard"],"paths":["/old"]},`+oldCopy[1:])
	saveOld(t, f, settings{Settings: Settings{Time: "03:00", SnapshotDays: 7, CopyDays: 30}, Target: &target{Confirmed: true}})
	if err := f.RestoreFolder(t.Context(), dashboardFolder, "", "OLDER"); err != nil || !strings.Contains(calls(), "OLDER") {
		t.Fatalf("Restored %q, %v", calls(), err)
	}
	if !f.current().Target.KeepAll {
		t.Fatal("It would delete what is older than 30 days")
	}
	saveOld(t, f, settings{Settings: yearly, Target: &target{Confirmed: true}})
	if err := f.RestoreEverything(t.Context()); err != nil || f.current().Target.KeepAll || f.current().Settings != yearly {
		t.Fatalf("Restore returned %v, and the settings are %+v", err, f.current())
	}
}

func TestARestoreDoesNotShortenWhatWasChosenBefore(t *testing.T) {
	f, _ := newVPS(t, oldCopy)
	f.settings.SnapshotDays, f.settings.CopyDays = 60, 500 // before the place was connected
	if err := f.RestoreEverything(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.current(); got.SnapshotDays != 60 || got.CopyDays != 500 || got.Target.KeepAll {
		t.Fatalf("The settings are %+v", got)
	}
}

// The number of days is about the new place, and says nothing about the one before.
func TestUpkeepLeavesAPlaceAloneThatWasLeft(t *testing.T) {
	f, calls := newVPS(t, oldCopy)
	before := *f.current().Target
	before.Waiting = false
	f.settings.Target = &target{repository: repository{Endpoint: "https://s3.example.com", Bucket: "new"}, Confirmed: true}
	if f.upkeep(t.Context(), before); calls() != "" {
		t.Fatalf("It ran %q", calls())
	}
}

// firstRoundKeepsOldCopies is for the moment after the wait. Next to a new copy, forget can delete all those of the lost VPS.
func firstRoundKeepsOldCopies(t *testing.T, f *fixture, calls func() string) {
	t.Helper()
	f.copyRound(t.Context())
	if len(f.worker.jobs) != 1 || strings.Contains(calls(), "forget") {
		t.Fatalf("The first round copied %v and ran %q", f.worker.jobs, calls())
	}
	again, err := New(f.Parts)
	if err != nil || time.Since(time.UnixMilli(again.results.Upkeep.OK)) > time.Hour {
		t.Fatalf("After a restart the upkeep is %+v, %v", again.results.Upkeep, err)
	}
	// A week later it runs, also when somebody asks for the start again.
	f.results.Upkeep.OK = time.Now().AddDate(0, 0, -8).UnixMilli()
	if err := f.StartHere(); err != nil {
		t.Fatal(err)
	}
	f.copyRound(t.Context())
	if !strings.Contains(calls(), "forget") {
		t.Fatalf("A week later it ran %q", calls())
	}
}

func TestCopiesStillWaitAfterAFailedRestore(t *testing.T) {
	f, _ := newVPS(t, oldCopy)
	f.Import = func(string) error { return os.ErrInvalid }
	if err := f.RestoreEverything(t.Context()); err == nil || !f.current().Target.Waiting {
		t.Fatalf("Restore returned %v, and the target is %+v", err, f.current().Target)
	}
}

func TestTheOwnerCanStartNewBackupsNextToOldOnes(t *testing.T) {
	f, calls := newVPS(t, oldCopy)
	f.results.Upkeep.OK = time.Now().AddDate(0, 0, -8).UnixMilli() // connected 8 days ago
	if err := f.StartHere(); err != nil {
		t.Fatal(err)
	}
	firstRoundKeepsOldCopies(t, f, calls)
}

// The week after StartHere is also for the other copies, when the owner deletes those of one project.
func TestDeletingCopiesFreesSpaceButNoOtherCopies(t *testing.T) {
	const two = `[{"id":"GONE","time":"2026-10-29T03:00:00Z","tags":["project:gone"],"paths":["/old"]},` + `{"id":"OLD","time":"2026-10-29T03:00:00Z","tags":["folder:dashboard"],"paths":["/old"]}]`
	f, calls := newVPS(t, two)
	if err := f.StartHere(); err != nil {
		t.Fatal(err)
	}
	week := f.results.Upkeep
	f.copyRound(t.Context())
	if err := f.DeleteCopies(t.Context(), "gone"); err != nil || !strings.Contains(calls(), "--tag project:gone") {
		t.Fatalf("It ran %q, %v", calls(), err)
	}
	again, err := New(f.Parts)
	if err != nil || !again.results.Unfreed {
		t.Fatalf("A restart forgets to free the space: %v", err)
	}

	// The first try fails.
	works := must(os.ReadFile(f.program))
	broken := strings.Replace(string(works), "case \"$*\" in\n", "case \"$*\" in\n*prune*) echo no luck >&2; exit 1 ;;\n", 1)
	if err := os.WriteFile(f.program, []byte(broken), 0o700); err != nil {
		t.Fatal(err)
	}
	f.copyRound(t.Context())
	if !strings.Contains(f.alerts["backup:free"], "no luck") {
		t.Fatalf("The alerts are %v", f.alerts)
	}
	if err := os.WriteFile(f.program, works, 0o700); err != nil {
		t.Fatal(err)
	}
	if f.copyRound(t.Context()); strings.Contains(calls(), "prune") {
		t.Fatalf("It tried again at once: %q", calls())
	}
	f.freeAt = time.Now()
	f.copyRound(t.Context())
	f.copyRound(t.Context())
	if got := calls(); strings.Count(got, "prune") != 1 || strings.Contains(got, "--keep-within") || f.alerts["backup:free"] != "" {
		t.Fatalf("It ran %q, and the alerts are %v", got, f.alerts)
	}
	if f.results.Upkeep != week {
		t.Fatalf("The weekly check moved from %+v to %+v", week, f.results.Upkeep)
	}
}

// They have the sign-ins of Agent Pool, and the weekly check always leaves one.
func TestTheCopiesOfAFolderGoOnlyWhenItIsNotInUse(t *testing.T) {
	const two = `[{"id":"POOL","time":"2026-10-29T03:00:00Z","tags":["folder:pool"],"paths":["/old"]},` + `{"id":"OLD","time":"2026-10-29T03:00:00Z","tags":["folder:dashboard"],"paths":["/old"]}]`
	f, calls := newVPS(t, two)
	inUse := true
	f.Folders = append(f.Folders, Folder{Name: "pool", Label: "Agent Pool", Path: PoolDir, InUse: func() bool { return inUse }})
	var input project.InputError
	for _, name := range []string{"pool", dashboardFolder, "other"} {
		if err := f.DeleteFolderCopies(t.Context(), name); !errors.As(err, &input) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if strings.Contains(calls(), "forget") {
		t.Fatalf("It ran %q", calls())
	}
	inUse = false
	if err := f.DeleteFolderCopies(t.Context(), "pool"); err != nil {
		t.Fatal(err)
	}
	if got := calls(); !strings.Contains(got, "forget --host vps-control --tag folder:pool --unsafe-allow-remove-all") || strings.Contains(got, "folder:dashboard") {
		t.Errorf("It ran %q", got)
	}
	if !f.results.Unfreed {
		t.Error("What only those copies needed stays at the place")
	}
}

func TestAPlaceWithoutCopiesNeedsNoChoice(t *testing.T) {
	f, _ := newVPS(t, `[]`)
	if f.current().Target.Waiting {
		t.Fatal("It waits for a choice about nothing")
	}
}

func TestWaitingTooLongIsAProblem(t *testing.T) {
	f, _ := newVPS(t, oldCopy)
	f.projects.list = []project.Snapshots{{Project: "shop", CreatedAt: time.Now().AddDate(0, 0, -9)}}
	f.started = time.Now().AddDate(0, 0, -9)
	f.placed = f.started
	f.settings.Time = time.Now().Add(-13 * time.Hour).Format("15:04")
	f.copyRound(t.Context())
	if f.alerts["backup late:copy project:shop"] == "" {
		t.Fatalf("The alerts are %v", f.alerts)
	}
}
