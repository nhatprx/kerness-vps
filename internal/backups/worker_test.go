//go:build !windows

package backups

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeSystemd puts a sudo in the way. Its unit only becomes active after somebody has already tried to stop it.
func fakeSystemd(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	script := `#!/bin/sh
cd ` + dir + `
echo "$3" >>calls
case "$3" in
start) while [ ! -f early ]; do sleep 0.05; done; touch active
  for i in $(seq 100); do [ -f ended ] && exit 1; sleep 0.1; done; touch done ;;
stop) if [ -f active ]; then touch ended; else touch early; fi ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return dir
}

func TestACancelledJobEnds(t *testing.T) {
	dir := fakeSystemd(t)
	w := &unitWorker{dir: t.TempDir()}
	ctx, cancel := context.WithCancelCause(t.Context())
	time.AfterFunc(200*time.Millisecond, func() { cancel(errInterrupted) })
	if err := w.run(ctx, job{ID: "a"}, func(uint64, uint64) {}); !errors.Is(err, errInterrupted) {
		t.Errorf("run returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "done")); err == nil {
		t.Error("The job ran to its end")
	}
	// One that is cancelled already does not begin.
	if err := os.Remove(filepath.Join(dir, "calls")); err != nil {
		t.Fatal(err)
	}
	if err := w.run(ctx, job{ID: "b"}, func(uint64, uint64) {}); !errors.Is(err, errInterrupted) {
		t.Errorf("run returned %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "calls")); err == nil {
		t.Errorf("It called %q", raw)
	}
}
