//go:build !windows

package backups

import (
	"context"
	"encoding/json"
	"errors"
	"os"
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
