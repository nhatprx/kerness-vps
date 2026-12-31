package reclaim

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	start := time.Now()
	const passed = 10 * time.Minute
	old := seen{At: start.Add(-passed), CPU: time.Minute, Refaults: 100}
	idle := usage{cpu: time.Minute + time.Second, refaults: 100, files: keep + 200*mib}
	change := func(f func(*usage, *seen)) (usage, seen) {
		u, o := idle, old
		f(&u, &o)
		return u, o
	}
	for name, tc := range map[string]struct {
		change func(*usage, *seen)
		want   uint64
		rest   time.Duration
	}{
		"idle":              {func(*usage, *seen) {}, 50 * mib, 0},
		"much":              {func(u *usage, _ *seen) { u.files = 4 << 30 }, most, 0},
		"little":            {func(u *usage, _ *seen) { u.files = keep + step - 1 }, 0, 0},
		"nothing":           {func(u *usage, _ *seen) { u.files = 0 }, 0, 0},
		"works":             {func(u *usage, _ *seen) { u.cpu += passed / 40 }, 0, 0},
		"waits for memory":  {func(u *usage, _ *seen) { u.recent = 0.5 }, 0, 0},
		"started again":     {func(u *usage, _ *seen) { u.cpu = time.Second }, 0, 0},
		"long ago":          {func(_ *usage, o *seen) { o.At = start.Add(-3 * time.Hour) }, 0, 0},
		"the clock jumped":  {func(_ *usage, o *seen) { o.At = start.Add(time.Hour) }, 0, 0},
		"rests":             {func(_ *usage, o *seen) { o.Until, o.Rest = start.Add(time.Minute), time.Hour }, 0, time.Hour},
		"has rested":        {func(_ *usage, o *seen) { o.Until, o.Rest = start.Add(-time.Minute), time.Hour }, 50 * mib, time.Hour},
		"read again":        {func(u *usage, o *seen) { u.refaults, o.Took = 1000, true }, 0, firstRest},
		"read again, twice": {func(u *usage, o *seen) { u.refaults, o.Took, o.Rest = 1000, true, 20*time.Hour }, 0, longRest},
		"missed nothing":    {func(_ *usage, o *seen) { o.Took, o.Rest = true, time.Hour }, 50 * mib, 0},
		// Its own limit made it read them again, and not this program.
		"read again by itself": {func(u *usage, _ *seen) { u.refaults = 1000 }, 50 * mib, 0},
	} {
		u, o := change(tc.change)
		now, got := decide(u, o, true, start)
		if got != tc.want || now.Rest != tc.rest {
			t.Errorf("%s: %d MiB and a rest of %v, want %d MiB and %v", name, got/mib, now.Rest, tc.want/mib, tc.rest)
		}
	}
	if _, got := decide(idle, seen{}, false, start); got != 0 {
		t.Error("took something from a project that it saw for the first time")
	}
}

func TestRun(t *testing.T) {
	at := time.Now()
	r := Reclaimer{t.TempDir(), filepath.Join(t.TempDir(), "state.json"), func() time.Time { return at }}
	dir := filepath.Join(r.Groups, prefix+"shop")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write("memory.stat", fmt.Sprintf("anon 5\nactive_file %d\ninactive_file 0\nslab_reclaimable 0\nworkingset_refault_file 7\n", keep+48*mib))
	write("cpu.stat", "usage_usec 1000000\n")
	write("memory.pressure", "some avg10=0.00 avg60=0.00 avg300=0.00 total=167\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=167\n")
	write("memory.reclaim", "")
	run := func() uint64 {
		t.Helper()
		took, err := r.Run(t.Context(), []string{"gone", "shop"})
		if err != nil {
			t.Fatal(err)
		}
		at = at.Add(10 * time.Minute)
		return took["shop"]
	}
	if took := run(); took != 0 {
		t.Errorf("the first time it took %d", took)
	}
	if took := run(); took != 12*mib {
		t.Errorf("it took %d", took)
	}
	asked, _ := os.ReadFile(filepath.Join(dir, "memory.reclaim"))
	if string(asked) != fmt.Sprint(4*mib, " swappiness=0") { // the last step
		t.Errorf("it asked for %q", asked)
	}
	write("memory.stat", fmt.Sprintf("active_file %d\nworkingset_refault_file 5000\n", keep+48*mib))
	if took := run(); took != 0 {
		t.Errorf("it took %d from a project that had just read its files again", took)
	}
	if took := run(); took != 0 {
		t.Errorf("it took %d from a project that rests", took)
	}
	if err := os.WriteFile(r.State, []byte("{damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if took := run(); took != 0 {
		t.Errorf("it took %d without knowing anything", took)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if took, err := r.Run(ended, []string{"shop"}); err != nil || len(took) != 0 {
		t.Errorf("%v, %v", took, err)
	}
}

// TestReal needs a group of its own in cgroup v2, RECLAIM_GROUP, whose programs do nothing, with files in its cache.
func TestReal(t *testing.T) {
	name, ok := strings.CutPrefix(os.Getenv("RECLAIM_GROUP"), prefix)
	if !ok {
		t.Skip("needs RECLAIM_GROUP, for example lxc.payload.shop")
	}
	at := time.Now()
	r := Reclaimer{groups, filepath.Join(t.TempDir(), "state.json"), func() time.Time { return at }}
	dir := filepath.Join(groups, prefix+name)
	first, err := numbers(filepath.Join(dir, "memory.stat"))
	if err != nil {
		t.Fatal(err)
	}
	total := uint64(0)
	for range 40 {
		took, err := r.Run(t.Context(), []string{name})
		if err != nil {
			t.Fatal(err)
		}
		total += took[name]
		at = at.Add(10 * time.Minute)
	}
	last, _ := numbers(filepath.Join(dir, "memory.stat"))
	for _, key := range []string{"anon", "active_file", "inactive_file", "slab_reclaimable", "workingset_refault_file", "pswpout"} {
		t.Logf("%s: %d before, %d after", key, first[key], last[key])
	}
	if last["pswpout"] != first["pswpout"] {
		t.Error("memory of programs went into the swap")
	}
	if files := last["active_file"] + last["inactive_file"] + last["slab_reclaimable"]; total == 0 || files > keep+2*step {
		t.Errorf("asked for %d MiB, and %d MiB of files are left", total/mib, files/mib)
	}
}
