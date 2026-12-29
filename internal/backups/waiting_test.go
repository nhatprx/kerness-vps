//go:build !windows

package backups

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vps-control/internal/project"
)

// newVPS is connected to a place with the backups of a VPS that is gone. calls returns what restic was asked to restore or delete.
func newVPS(t *testing.T, list string) (f *fixture, calls func() string) {
	t.Helper()
	f = newFixture(t)
	log := filepath.Join(f.Dir, "calls")
	script := "#!/bin/sh\ncase \"$*\" in\n*config*) echo '{}' ;;\n*snapshots*) echo '" + list + "' ;;\n*forget*|*restore*) echo \"$*\" >>" + log + " ;;\n*stats*) echo '{}' ;;\nesac\n"
	if err := os.WriteFile(f.program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	place := NewPlace{Endpoint: "https://s3.example.com", Bucket: "backups", Folder: "vps", AccessKey: "access", SecretKey: "secret", Password: "of the old VPS"}
	if _, err := f.Connect(t.Context(), place); err != nil {
		t.Fatal(err)
	}
	return f, func() string { raw, _ := os.ReadFile(log); return string(raw) }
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
	f.settings.Time = time.Now().Add(-13 * time.Hour).Format("15:04")
	f.copyRound(t.Context())
	if f.alerts["backup late:The outside copy of shop"] == "" {
		t.Fatalf("The alerts are %v", f.alerts)
	}
}
