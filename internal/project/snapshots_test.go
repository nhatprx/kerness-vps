package project

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// withSnapshots gives the project shop the snapshots auto-1 and auto-2. ZFS answers with lines.
func withSnapshots(t *testing.T, lines ...string) (m *Manager, fake *fakeIncus, first time.Time) {
	m, fake = newManager(t)
	at := time.Now().Add(-time.Hour).UTC()
	fake.instances["shop"]["snapshots"] = []any{
		map[string]any{"name": "auto-1", "created_at": at}, map[string]any{"name": "auto-2", "created_at": at.Add(time.Minute)},
	}
	fake.instances["shop/snapshots/auto-1"] = map[string]any{"name": "auto-1", "created_at": at}
	fake.instances["shop/snapshots/auto-2"] = map[string]any{"name": "auto-2", "created_at": at.Add(time.Minute)}
	m.zfs = func(_ context.Context, args ...string) ([]byte, error) {
		if last := args[len(args)-1]; last != "projects/containers/shop" {
			t.Errorf("asked ZFS about %s", last)
		}
		out := ""
		for _, line := range lines {
			out += "projects/containers/shop@" + line + "\n"
		}
		return []byte(out), nil
	}
	return m, fake, at
}

func TestRestoreKeepsWhatOthersNeed(t *testing.T) {
	m, fake, at := withSnapshots(t, "snapshot-auto-1\t1000\t", "snapshot-auto-2\t1000\t-")
	fake.instances["copy"] = map[string]any{"name": "copy", "status": "Stopped",
		"config": map[string]string{imageKey: "debian/13", originKey: fmt.Sprintf("shop %d", at.Add(time.Minute).UnixMilli())}}
	for _, name := range []string{"", "../x", "gone", "a/b"} {
		if m.RestoreSnapshot(t.Context(), "shop", name) == nil {
			t.Errorf("restored %q", name)
		}
	}
	var input InputError
	if err := m.RestoreSnapshot(t.Context(), "shop", "auto-1"); !errors.As(err, &input) {
		t.Errorf("a copy still needs a newer one: %v", err)
	}
	if err := m.RestoreSnapshot(t.Context(), "someone-elses", "auto-1"); !errors.Is(err, ErrMissing) {
		t.Errorf("not ours: %v", err)
	}
	if len(fake.requests) != 0 {
		t.Fatalf("Did %v", fake.requests)
	}
	delete(fake.instances, "copy")
	if err := m.RestoreSnapshot(t.Context(), "shop", "auto-1"); err != nil {
		t.Fatal(err)
	}
	if want := "DELETE /1.0/instances/shop/snapshots/auto-2"; !slices.Contains(fake.requests, want) {
		t.Errorf("Did %v, without %s", fake.requests, want)
	}
}

func TestRestoreAsksZFSFirst(t *testing.T) {
	const first, second, big = "snapshot-auto-1\t1000\t", "snapshot-auto-2\t1000\t", "snapshot-auto-1\t32212254720\t-"
	for _, tc := range []struct {
		name          string
		lines         []string
		inPlace, copy bool
		says          string
	}{
		{"nothing in the way", []string{first, second}, true, true, ""},
		{"a copy of an older one", []string{"deleted-1\t1000\tprojects/containers/x", first, second}, true, true, ""},
		{"a copy of the same one", []string{first + "projects/containers/x", second}, true, true, ""},
		{"a copy whose project is deleted", []string{first, second + "projects/deleted/containers/x"}, false, true, "still needs it"},
		{"a deleted snapshot with a copy", []string{first, "deleted-1\t1000\tprojects/containers/x"}, false, true, "still needs it"},
		{"more than the disk", []string{big, second}, false, false, "at least 30 GB"},
		{"not there", []string{second}, false, false, "does not exist"},
	} {
		check := func(action string, err error, allowed bool, requests []string) {
			t.Helper()
			var input InputError
			if refused := errors.As(err, &input); refused == allowed || (refused && (len(requests) != 0 || !strings.Contains(err.Error(), tc.says))) {
				t.Errorf("%s: %s = %v, did %q", tc.name, action, err, requests)
			}
		}
		m, fake, _ := withSnapshots(t, tc.lines...)
		check("restore", m.RestoreSnapshot(t.Context(), "shop", "auto-1"), tc.inPlace, fake.requests)
		m, fake, _ = withSnapshots(t, tc.lines...)
		check("copy", m.CopySnapshot(t.Context(), "shop", "auto-1", "new"), tc.copy, fake.requests)
	}
}

func TestFailedRestoreStartsAgain(t *testing.T) {
	const state = "PUT /1.0/instances/shop/state"
	for _, fail := range []string{"", "DELETE /1.0/instances/shop/snapshots/auto-2", "PUT /1.0/instances/shop"} {
		for _, status := range []string{"Running", "Stopped"} {
			m, fake, _ := withSnapshots(t, "snapshot-auto-1\t1000\t", "snapshot-auto-2\t1000\t")
			fake.instances["shop"]["status"], fake.fail = status, fail
			if err := m.RestoreSnapshot(t.Context(), "shop", "auto-1"); (err != nil) != (fail != "") {
				t.Errorf("%q: %v", fail, err)
			}
			started := fake.requests[len(fake.requests)-1] == state && strings.Contains(string(fake.body), `"start"`)
			if started != (status == "Running") {
				t.Errorf("%s, and %q failed: did %q", status, fail, fake.requests)
			}
		}
	}
}

// Only List holds the lock that the readings of the CPU need. Without it, two at once end the whole program.
func TestCopyLeavesReadingsAlone(t *testing.T) {
	m, fake, _ := withSnapshots(t, "snapshot-auto-1\t1000\t")
	_ = m.CopySnapshot(t.Context(), "shop", "auto-1", "new")
	if len(m.samples) != 0 || !slices.Contains(fake.requests, "POST /1.0/instances") {
		t.Errorf("readings %v, did %q", m.samples, fake.requests)
	}
}

func TestWriteRefusesWhatCannotRun(t *testing.T) {
	m, fake := newManager(t)
	fill := func(context.Context, string) error { t.Error("filled"); return nil }
	good := Saved{Image: "debian/13", Limits: Limits{1, 1, 10}, Architecture: runtime.GOARCH}
	other := good
	other.Architecture = "other"
	broken := good
	broken.Limits.DiskGB = 0
	for name, saved := range map[string]Saved{"new": other, "new2": broken, "Bad Name": good, "shop": good} {
		if m.Write(t.Context(), name, saved, false, fill) == nil {
			t.Errorf("wrote %s", name)
		}
	}
	if len(fake.requests) != 0 {
		t.Errorf("Did %v", fake.requests)
	}
}
