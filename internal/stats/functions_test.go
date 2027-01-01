package stats

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/traffic"
)

func TestFunctions(t *testing.T) {
	f := newFixture(t)
	f.projects.readings = []project.Reading{shop(f.now.Add(-time.Hour))}
	f.next(t)
	if f.projects.askedFunctions != 0 {
		t.Error("without functions, Incus is asked about them")
	}
	f.functions = []Function{{"hello", "m-1", true, true}, {"new", "m-1", false, true}, {"nightly", "m-2", true, false}}
	disk := uint64(1 << 30)
	f.projects.functions = []project.Reading{{Name: "m-1", State: "running", Limits: project.Limits{CPU: 1, MemoryGB: 1, DiskGB: 5}, Disk: &disk}}
	asked, mu := []string{}, sync.Mutex{}
	answers := f.answer
	f.answer = func(ctx context.Context, socket string) bool {
		mu.Lock()
		asked = append(asked, socket)
		mu.Unlock()
		return answers(ctx, socket)
	}
	f.next(t)
	if s := f.find(t, "function", "hello"); s.Health.State != Good || !s.IsPublished || s.Now.CPU != nil || s.Now.Disk != nil {
		t.Errorf("%+v", s)
	}
	if s := f.find(t, "function", "new"); s.Health.State != Stopped || s.IsPublished {
		t.Errorf("without a version: %+v", s)
	}
	if s := f.find(t, "function", "nightly"); s.Health.State != Good || s.IsPublished {
		t.Errorf("private: %+v", s)
	}
	for _, socket := range asked {
		if strings.Contains(socket, "hello") {
			t.Errorf("the look at %s starts a function that nobody calls", socket)
		}
	}

	// The proxy takes its door for one of a project.
	target := func(name string, port int) traffic.Target {
		return traffic.Target{Kind: "project", Name: name, Port: port}
	}
	count(t, f.counts[0], minuteOf(time.Now()), traffic.Count{Target: target("hello", 80), Requests: 50, Status: [6]int64{0, 0, 40, 0, 0, 10}},
		traffic.Count{Target: target("hello", 3000), Requests: 7}, traffic.Count{Target: target("shop", 80), Requests: 3}, traffic.Count{Target: target("gone", 80), Requests: 9})
	disk = 48 << 27 // 6 GB
	f.next(t)
	f.next(t)
	r, err := f.Report("function", "hello", "1h")
	if err != nil || *r.Totals["requests"].Value != 50 || *r.Totals["errors"].Value != 10 || len(r.Ports) != 0 || r.Since == 0 {
		t.Errorf("%s %v", asJSON(r), err)
	}
	if s := f.find(t, "function", "hello"); s.Requests != 50 || s.Health.State != Trouble || len(s.Health.Reasons) != 2 {
		t.Errorf("%+v", s)
	}
	if s := f.find(t, "project", "shop"); s.Requests != 3 {
		t.Errorf("shop: %+v", s)
	}
	if r, _ := f.Report("project", "hello", "1h"); r.Since != 0 {
		t.Error("the counts are kept for a project too")
	}

	// A function that takes too much memory is no matter of the VPS.
	f.projects.functions[0].Kills, f.machine.OOMKills = 1, 1
	f.next(t)
	f.next(t)
	f.next(t)
	if message := f.alerts["oom"]; message != "" {
		t.Errorf("the owner hears %q", message)
	}

	if err := f.Forget("function", "hello"); err != nil {
		t.Fatal(err)
	}
	f.functions = f.functions[1:]
	f.next(t)
	if r, _ := f.Report("function", "hello", "1h"); r.Since != 0 {
		t.Error("something is left of a function that was deleted")
	}
	for _, s := range f.Instances() {
		if s.Name == "hello" {
			t.Errorf("%+v", s)
		}
	}
}

// Whoever gets the name of a project that is gone does not get its last visits.
func TestVisitsOfAProjectWithTheSameName(t *testing.T) {
	f := newFixture(t)
	f.functions = []Function{{"shop", "m-1", true, true}}
	if err := f.Forget("project", "shop"); err != nil {
		t.Fatal(err)
	}
	f.next(t)
	count(t, f.counts[0], minuteOf(time.Now()), traffic.Count{Target: traffic.Target{Kind: "project", Name: "shop", Port: 80}, Requests: 9})
	f.next(t)
	if r, err := f.Report("function", "shop", "1h"); err != nil || *r.Totals["requests"].Value != 0 {
		t.Errorf("%s %v", asJSON(r.Totals), err)
	}
}
