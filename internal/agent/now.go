package agent

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"syscall"
	"time"

	"vps-control/internal/host"
)

// The agent writes what everybody on this computer may see of the VPS into host.NowFile. The home screen of the command vps
// shows that, so nobody is asked for administrator rights only to look.

const (
	mostFigures = 14 // of the CPU, as many as the home screen has room for
	// guestLife is how long the figures of the VPS count. It sends them every 4 seconds.
	guestLife = 15 * time.Second
)

// Tests can change these. While the VPS does not answer, somebody has to ask Hyper-V whether it is off. That starts PowerShell, so
// it happens often only at first.
var (
	askOften    = 10 * time.Second
	askSeldom   = time.Minute
	oftenAsked  = 12
	runsPastDue = statusWithin
)

// seen is what the agent knows of the VPS for that file. a.mu guards it.
type seen struct {
	answers bool
	guest   host.Guest
	at      time.Time // of guest
	cpu     []float64
	maxGB   float64
}

// see takes the figures of the VPS. They can say anything, and nothing here relies on them.
func (a *Agent) see(g host.Guest) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seen.guest, a.seen.at = g, time.Now()
	list := append(a.seen.cpu, max(0, min(100, g.CPU)))
	a.seen.cpu = append([]float64(nil), list[max(0, len(list)-mostFigures):]...)
}

func (a *Agent) setAnswers(answers bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seen.answers = answers
	if !answers {
		a.seen.cpu, a.seen.at = nil, time.Time{}
	}
}

// showNow keeps the file up to date until ctx ends.
func (a *Agent) showNow(ctx context.Context) {
	tick := time.NewTicker(readEvery)
	defer tick.Stop()
	before := host.ReadNow(a.NowFile)
	asked, next, lastProblem := 0, time.Time{}, ""
	for {
		n, isFromVPS := a.now(before)
		switch {
		case isFromVPS:
			asked, next = 0, time.Time{}
		case time.Now().Before(next):
			n.Name = "" // the file says it already
		default:
			wait := askSeldom
			if asked++; asked <= oftenAsked {
				wait = askOften
			}
			n.State = a.power(ctx, &n)
			next = time.Now().Add(wait)
			n.Until = next.Add(runsPastDue).UnixMilli()
		}
		if n.Name != "" && ctx.Err() == nil {
			before = n
			problem := ""
			if err := host.SaveNow(a.NowFile, n); err != nil {
				problem = err.Error()
			}
			if problem != "" && problem != lastProblem {
				log.Printf("Could not save how the VPS is: %s", problem)
			}
			lastProblem = problem
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// power asks the computer, because the VPS does not say it.
func (a *Agent) power(ctx context.Context, n *host.Now) string {
	s, isRunning, err := a.vm.Status(ctx)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED): // on Linux, nothing runs that could answer
		return host.IsOff
	case err != nil:
		return ""
	case isRunning:
		return host.IsRunning
	}
	if s.MaxGB > 0 {
		n.MemTotal = uint64(s.MaxGB * (1 << 30))
	}
	return host.IsOff
}

// now is what the agent knows without asking anybody. The disk stays as it was, also while the VPS is off.
func (a *Agent) now(before host.Now) (n host.Now, isFromVPS bool) {
	owner := a.Files.Owner()
	a.mu.Lock()
	defer a.mu.Unlock()
	n = host.Now{Name: a.settings.VMName, MemTotal: before.MemTotal, DiskUsed: before.DiskUsed, DiskTotal: before.DiskTotal,
		Version: owner.Version, NeedsSpareKey: needsSpare(owner.HostKey, a.Files.SpareKey())}
	if !a.seen.answers {
		return n, false
	}
	now := time.Now()
	n.State, n.Answers, n.Until = host.IsRunning, true, now.Add(3*readEvery+3*time.Second).UnixMilli()
	if a.seen.maxGB > 0 {
		n.MemTotal = uint64(a.seen.maxGB * (1 << 30))
	}
	if g := a.seen.guest; now.Sub(a.seen.at) < guestLife {
		n.CPU, n.MemUsed, n.DiskUsed, n.DiskTotal = a.seen.cpu, g.MemUsed, g.DiskUsed, g.DiskTotal
		if a.seen.maxGB == 0 {
			n.MemTotal = g.MemTotal
		}
		if g.UptimeSec > 0 && g.UptimeSec < 1<<32 {
			n.Since = now.Add(-time.Duration(g.UptimeSec) * time.Second).UnixMilli()
		}
	}
	return n, true
}

// needsSpare compares the keys, and not the lines, which can end with a comment.
func needsSpare(obeyed, saved string) bool {
	key, err := host.ParseKey(obeyed)
	if err != nil {
		return false
	}
	spare, err := host.ParseKey(saved)
	return err != nil || !key.Equal(spare)
}
