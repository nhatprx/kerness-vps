package project

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestRestoreKeepsWhatOthersNeed(t *testing.T) {
	m, fake := newManager(t)
	at := time.Now().Add(-time.Hour).UTC()
	shop := fake.instances["shop"]
	shop["snapshots"] = []any{
		map[string]any{"name": "auto-1", "created_at": at}, map[string]any{"name": "auto-2", "created_at": at.Add(time.Minute)},
	}
	fake.instances["shop/snapshots/auto-1"] = map[string]any{"name": "auto-1", "created_at": at}
	fake.instances["shop/snapshots/auto-2"] = map[string]any{"name": "auto-2", "created_at": at.Add(time.Minute)}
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
