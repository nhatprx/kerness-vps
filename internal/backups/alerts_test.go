//go:build !windows

package backups

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/storage"
)

func TestAMissingBackupStaysLateUntilThereIsOne(t *testing.T) {
	f := newFixture(t)
	f.settings.Zone = "UTC"
	first := time.Date(2026, 5, 1, 3, 0, 0, 0, time.UTC)
	f.started = first.AddDate(0, 0, -9)
	shop := subject{tag: "project:shop", what: "The outside copy of shop", createdAt: f.started}
	look := func(s subject, now time.Time) bool {
		f.late(ofCopies, s, f.settings.scheduled(now), now)
		return f.alerts["backup late:copy project:shop"] != ""
	}
	f.results.Copies[shop.tag] = record{OK: first.Add(-24 * time.Hour).UnixMilli()}
	for hour := range 4 * 24 {
		if isLate := look(shop, first.Add(time.Duration(hour)*time.Hour)); isLate != (hour > 12) {
			t.Fatalf("After %d hours: late = %v", hour, isLate)
		}
	}
	now := first.Add(4 * 24 * time.Hour)
	f.results.Copies[shop.tag] = record{OK: now.UnixMilli()}
	if look(shop, now) {
		t.Error("Still late after a backup")
	}
	// Nothing was missed before it was there, or before the place was.
	delete(f.results.Copies, shop.tag)
	young := shop
	if young.createdAt = now.Add(-time.Hour); look(young, now.Add(time.Hour)) {
		t.Error("A new project is late")
	}
	if f.placed = now; look(shop, now.Add(time.Hour)) {
		t.Error("Late right after the place was set up")
	}
}

func TestLeavingAPlaceEndsItsAlerts(t *testing.T) {
	f := connected(t)
	f.projects.list = []project.Snapshots{{Project: "shop"}, {Project: "mail"}}
	f.projects.failure = errors.New("no luck")
	f.snapshotRound(t.Context())
	f.worker.failure = map[string]error{"project:shop": errors.New("no luck")}
	f.copyRound(t.Context())
	delete(f.results.Copies, "project:mail")
	f.late(ofCopies, subject{tag: "project:mail"}, time.Now().AddDate(1, 0, 0), time.Now().AddDate(2, 0, 0))
	if f.alerts["backup:copy project:shop"] == "" || f.alerts["backup late:copy project:mail"] == "" {
		t.Fatalf("The alerts are %v", f.alerts)
	}
	if err := f.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.alerts) != 2 || f.alerts["backup:snapshot project:shop"] == "" || f.alerts["backup:snapshot project:mail"] == "" {
		t.Fatalf("The alerts are %v, and only those about snapshots should be left", f.alerts)
	}
	f.projects.list = f.projects.list[:1]
	f.snapshotRound(t.Context())
	if len(f.alerts) != 1 {
		t.Fatalf("After a project was deleted, the alerts are %v", f.alerts)
	}
}

func TestAFolderAndAProjectMayHaveTheSameName(t *testing.T) {
	f := connected(t)
	f.Folders = append(f.Folders, Folder{Name: "storage", Label: "Storage", Path: storage.Dir, InUse: func() bool { return true },
		Prepare: func(context.Context) (any, error) { return nil, nil }})
	f.projects.list = []project.Snapshots{{Project: "storage"}}
	f.worker.failure = map[string]error{"folder:storage": errors.New("no luck")}
	f.copyRound(t.Context())
	if len(f.worker.jobs) != 3 || len(f.alerts) != 1 || !strings.HasPrefix(f.alerts["backup:copy folder:storage"], "The outside copy of Storage failed") {
		t.Fatalf("After %d jobs the alerts are %v", len(f.worker.jobs), f.alerts)
	}
}

func TestAnEmptiedPlaceCanBeSetUpAgain(t *testing.T) {
	f := connected(t)
	old := f.current().Target.Password
	if err := os.Remove(filepath.Join(f.Dir, somewhere.Folder)); err != nil {
		t.Fatal(err)
	}
	typed := somewhere
	typed.Password = old
	if _, err := f.Connect(t.Context(), typed); err == nil || !strings.Contains(err.Error(), "leave the password empty") {
		t.Fatalf("With a password: %v", err)
	}
	password, err := f.Connect(t.Context(), somewhere)
	if now := f.current().Target; err != nil || len(password) != 29 || password == old || now.Confirmed {
		t.Fatalf("Connect returned %q and %v, and the target is %+v", password, err, now)
	}
	if _, err := f.Connect(t.Context(), typed); err == nil {
		t.Error("Accepted the old password")
	}
}

func TestAFailedSnapshotOfTheSettingsLeavesNothing(t *testing.T) {
	f := newFixture(t)
	f.Export = func(string) error { return errors.New("no luck") }
	if f.takeOwnSnapshot() == nil {
		t.Fatal("No error")
	}
	if left, err := os.ReadDir(f.ownDir()); err != nil || len(left) != 0 {
		t.Fatalf("Left %v, %v", left, err)
	}
}
