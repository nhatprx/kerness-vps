// Package reclaim takes memory back that a project only holds because nobody else has asked for it: the files that Linux
// remembers. Without this they stay until the project reaches its limit or the VPS runs out of memory, also when the
// project has done nothing for days.
//
// It works in small steps, and only while a project is idle. Linux gives up what was not used for the longest time, and
// is told to leave the memory of the programs alone, so nothing gets into the swap. A project that reads the same files
// again soon wanted them, and is then left alone for a while.
package reclaim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	mib = 1 << 20

	// Incus gives each project a group with this name.
	groups = "/sys/fs/cgroup"
	prefix = "lxc.payload."

	keep = 32 * mib  // of files that a project always keeps
	step = 8 * mib   // at once
	most = 128 * mib // in one run

	idleCPU   = 0.02 // of one core, between two runs
	pressure  = 0.1  // percent of the last minutes in which something waited for memory
	waited    = 5 * time.Millisecond
	pageSize  = 4096
	readAgain = 2 * mib // between two runs. More means that the project wants its files

	firstRest = time.Hour
	longRest  = 24 * time.Hour
	oldest    = 2 * time.Hour // of a memory that is still worth a comparison
)

// seen is what the last run knew of a project.
type seen struct {
	At       time.Time     `json:"at"`
	CPU      time.Duration `json:"cpu"`
	Refaults uint64        `json:"refaults"` // pages that were read again after Linux had given them up
	Took     bool          `json:"took"`     // whether the last run took something
	Rest     time.Duration `json:"rest"`     // how long the project was left alone the last time
	Until    time.Time     `json:"until"`
}

type usage struct {
	cpu      time.Duration
	refaults uint64
	files    uint64        // bytes that Linux could read from the disk again
	recent   float64       // percent of time that something waited for memory
	waiting  time.Duration // the same since the start
}

// Reclaimer has fields for tests.
type Reclaimer struct {
	Groups string // the folder of cgroup v2
	State  string // the file with what the last run knew. It may go with a restart of the VPS
	Now    func() time.Time
}

func New(state string) Reclaimer { return Reclaimer{groups, state, time.Now} }

// Run looks at these projects once, and says how much each of them gave back. One that has ended meanwhile is no error.
func (r Reclaimer) Run(ctx context.Context, names []string) (map[string]uint64, error) {
	before := map[string]seen{}
	if raw, err := os.ReadFile(r.State); err == nil {
		_ = json.Unmarshal(raw, &before) // a damaged one is the same as none
	}
	after, took := map[string]seen{}, map[string]uint64{}
	var failed error
	for _, name := range names {
		if ctx.Err() != nil {
			break
		}
		old, isKnown := before[name]
		now, amount, err := r.one(ctx, name, old, isKnown)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENODEV) {
			continue
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", name, err))
			continue
		}
		if after[name] = now; amount > 0 {
			took[name] = amount
		}
	}
	raw, err := json.Marshal(after)
	if err == nil {
		err = os.WriteFile(r.State, raw, 0o600)
	}
	return took, errors.Join(failed, err)
}

func (r Reclaimer) one(ctx context.Context, name string, old seen, isKnown bool) (seen, uint64, error) {
	dir := filepath.Join(r.Groups, prefix+name)
	use, err := read(dir)
	if err != nil {
		return seen{}, 0, err
	}
	now, amount := decide(use, old, isKnown, r.Now())
	var took uint64
	for took < amount && ctx.Err() == nil {
		size := min(step, amount-took)
		// Without the last word, Linux could also move the memory of programs into the swap. A kernel that does not know the word
		// refuses, and then nothing happens.
		err := os.WriteFile(filepath.Join(dir, "memory.reclaim"), fmt.Appendf(nil, "%d swappiness=0", size), 0)
		if errors.Is(err, syscall.EAGAIN) {
			break // there is no more that is easy to get
		}
		if err != nil {
			return seen{}, took, err
		}
		took += size
		new, err := read(dir)
		if err != nil {
			return seen{}, took, err
		}
		if new.waiting-use.waiting > waited || new.refaults > use.refaults {
			use = new
			break // somebody has noticed
		}
	}
	now.Refaults, now.Took = use.refaults, took > 0
	return now, took, nil
}

// decide says how much a project can give back, and what the next run has to know.
func decide(use usage, old seen, isKnown bool, at time.Time) (seen, uint64) {
	now := seen{At: at, CPU: use.cpu, Refaults: use.refaults, Rest: old.Rest, Until: old.Until}
	passed := at.Sub(old.At)
	if !isKnown || passed <= 0 || passed > oldest || use.cpu < old.CPU || use.refaults < old.Refaults {
		return now, 0 // it is new, or has started again
	}
	if old.Took && (use.refaults-old.Refaults)*pageSize > readAgain {
		now.Rest = min(longRest, max(firstRest, 2*old.Rest))
		now.Until = at.Add(now.Rest)
		return now, 0
	}
	if old.Took {
		now.Rest = 0 // it did not miss anything
	}
	isIdle := float64(use.cpu-old.CPU) < idleCPU*float64(passed)
	if at.Before(old.Until) || !isIdle || use.recent > pressure || use.files < keep+step {
		return now, 0
	}
	// A part of it each time, so that a mistake is small and shows before the next run.
	return now, min(most, max(step, (use.files-keep)/4))
}

func read(dir string) (usage, error) {
	stat, err1 := numbers(filepath.Join(dir, "memory.stat"))
	cpu, err2 := numbers(filepath.Join(dir, "cpu.stat"))
	waits, err3 := os.ReadFile(filepath.Join(dir, "memory.pressure"))
	if err := errors.Join(err1, err2, err3); err != nil {
		return usage{}, err
	}
	u := usage{
		cpu:      time.Duration(cpu["usage_usec"]) * time.Microsecond,
		refaults: stat["workingset_refault_file"] + stat["workingset_refault_anon"],
		files:    stat["active_file"] + stat["inactive_file"] + stat["slab_reclaimable"],
	}
	line, _, _ := strings.Cut(string(waits), "\n") // some avg10=0.00 avg60=0.00 avg300=0.00 total=0
	for _, field := range strings.Fields(line) {
		key, value, _ := strings.Cut(field, "=")
		switch number, _ := strconv.ParseFloat(value, 64); key {
		case "avg10", "avg60":
			u.recent = max(u.recent, number)
		case "total":
			u.waiting = time.Duration(number) * time.Microsecond
		}
	}
	return u, nil
}

func numbers(path string) (map[string]uint64, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	all := map[string]uint64{}
	for line := range strings.Lines(string(raw)) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			all[key], _ = strconv.ParseUint(value, 10, 64)
		}
	}
	return all, nil
}
