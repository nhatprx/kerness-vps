package stats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/store"
	"vps-control/internal/system"
	"vps-control/internal/traffic"
)

type fakeProjects struct {
	readings []project.Reading
	err      error
	asked    int

	functions      []project.Reading
	askedFunctions int
}

func (f *fakeProjects) Readings(context.Context) ([]project.Reading, error) { return f.readings, f.err }
func (f *fakeProjects) FunctionReadings(context.Context) ([]project.Reading, error) {
	f.askedFunctions++
	return f.functions, f.err
}
func (f *fakeProjects) Pool(context.Context) (used, total uint64, err error) {
	return 95 << 30, 100 << 30, nil
}
func (f *fakeProjects) Containers(_ context.Context, name string) ([]project.Inner, error) {
	f.asked++
	return []project.Inner{{Name: name}}, nil
}

type fixture struct {
	*Collector
	projects  *fakeProjects
	machine   *system.Metrics
	alerts    map[string]string
	silent    map[string]bool
	functions []Function
	now       time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{projects: &fakeProjects{}, alerts: map[string]string{}, silent: map[string]bool{}, now: time.Now().Truncate(time.Minute).Add(10 * time.Second)}
	f.machine = &system.Metrics{CPU: 20, MemUsed: 2 << 30, MemTotal: 4 << 30, MemCeiling: 8 << 30, SwapTotal: 2 << 30, DiskUsed: 50 << 30, DiskTotal: 200 << 30}
	c, err := New(filepath.Join(t.TempDir(), File), Parts{
		Projects: f.projects, Machine: func() *system.Metrics { return f.machine }, Sites: func() []Site { return []Site{{"blog", 1}, {"empty", 0}} }, Functions: func() []Function { return f.functions }, DiskPercent: func() int { return 90 },
		Alert: func(key string, isBad bool, message string) {
			if delete(f.alerts, key); isBad {
				f.alerts[key] = message
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.counts, c.folder = []string{t.TempDir()}, t.TempDir()
	c.answer = func(_ context.Context, socket string) bool { return !f.silent[socket] }
	f.Collector = c
	return f
}

// next lets a minute pass.
func (f *fixture) next(t *testing.T) {
	t.Helper()
	f.now = f.now.Add(time.Minute)
	f.samples = []system.Metrics{*f.machine}
	f.round(t.Context(), f.now)
}

func (f *fixture) find(t *testing.T, kind, name string) Summary {
	t.Helper()
	for _, s := range f.Instances() {
		if s.Key == (Key{kind, name}) {
			return s
		}
	}
	t.Fatalf("%s is missing in %+v", name, f.Instances())
	return Summary{}
}

func count(t *testing.T, folder string, minute int64, counts ...traffic.Count) {
	t.Helper()
	raw, _ := json.Marshal(traffic.Minute{Minute: minute, Counts: counts})
	if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("%d-%s.json", minute, "ABCDEFGHIJK")), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func shop(created time.Time) project.Reading {
	disk := uint64(5 << 30)
	return project.Reading{Name: "shop", State: "running", CreatedAt: created.UnixMilli(), StartedAt: created.UnixMilli(), Limits: project.Limits{CPU: 2, MemoryGB: 1, DiskGB: 10}, Memory: 512 << 20, Disk: &disk, Ports: []int{3000}}
}

func TestCollectorWatchesProjects(t *testing.T) {
	f := newFixture(t)
	f.projects.readings = []project.Reading{shop(f.now.Add(-time.Hour))}
	r := &f.projects.readings[0]
	f.next(t)
	if s := f.find(t, "project", "shop"); s.Health.State != Good || s.Now.CPU != nil || *s.Now.Memory != 512<<20 || !s.IsPublished || s.Limits != (Limits{2, 1 << 30, 10 << 30}) {
		t.Errorf("first look: %+v", s)
	}
	r.CPU, r.RX = r.CPU+time.Minute, 6000 // one of two cores
	f.next(t)
	if s := f.find(t, "project", "shop"); s.Now.CPU == nil || *s.Now.CPU != 50 || *s.Now.RX != 100 || *s.Now.TX != 0 {
		t.Errorf("second look: %+v", s)
	}

	// The counters begin again with a restart.
	r.StartedAt, r.CPU, r.RX = r.StartedAt+1, time.Second, 10
	f.next(t)
	if s := f.find(t, "project", "shop"); s.Now.CPU != nil || s.Now.RX != nil {
		t.Errorf("after a restart: %+v", s)
	}

	// One look without an answer can be a restart of the app.
	f.silent[project.WebSocket("shop", 3000)] = true
	f.next(t)
	if s := f.find(t, "project", "shop"); s.Health.State != Good {
		t.Errorf("missed once: %+v", s.Health)
	}
	f.next(t)
	if s := f.find(t, "project", "shop"); s.Health.State != NoAnswer || s.Health.Reasons[0] != "Nothing answers at port 3000" {
		t.Errorf("missed twice: %+v", s.Health)
	}
	clear(f.silent)
	f.next(t)

	r.Kills, r.OverLimit = 1, 1
	f.machine.OOMKills = 1
	f.next(t)
	if s := f.find(t, "project", "shop"); s.Health.State != Trouble || !strings.Contains(f.alerts["oom:shop"], "limit of 1 GB") {
		t.Errorf("%+v %v", s.Health, f.alerts)
	}
	f.next(t)
	if message := f.alerts["oom"]; message != "" {
		t.Errorf("a kill in a project was reported as one outside of it: %s", message)
	}
	r.Kills, f.machine.OOMKills = 2, 2
	f.next(t)
	for range killsShown + 1 {
		f.next(t)
	}
	if len(f.alerts) != 1 || f.alerts["pool"] == "" { // it is at 95%
		t.Errorf("alerts later: %v", f.alerts)
	}
	f.machine.OOMKills = 3
	f.next(t)
	f.next(t)
	if f.alerts["oom"] == "" {
		t.Error("a kill outside of the projects was not reported")
	}

	r.State, r.StartedAt = "stopped", 0
	f.next(t)
	if s := f.find(t, "project", "shop"); s.Health.State != Stopped || s.Now.Memory != nil {
		t.Errorf("stopped: %+v", s)
	}

	f.projects.err = errors.New("Incus is away")
	f.next(t)
	f.find(t, "project", "shop") // is still known

	report, err := f.Report("project", "shop", "1h")
	if err != nil || len(report.Series["cpu"]) != 60 || *report.Totals["kills"].Value != 2 || report.Totals["kills"].Before != nil {
		t.Errorf("%+v %v", report.Totals, err)
	}
	if _, err := f.Report("project", "shop", "1y"); !errors.Is(err, store.ErrBadRange) {
		t.Errorf("%v", err)
	}
	vps, err := f.VPSReport("24h")
	if err != nil || vps.VPS.Now.MemoryCeiling != 8<<30 || *mean(vps.Series["room"]) != 4<<30 || len(vps.Instances) != 3 {
		t.Errorf("%+v %v", vps.VPS, err)
	}
}

func TestCountsAreTakenOnceAndOnlyForWhatExists(t *testing.T) {
	f := newFixture(t)
	f.projects.readings = []project.Reading{shop(f.now.Add(-20 * time.Minute))}
	now := minuteOf(f.now)
	var three traffic.Sketch
	for i := range uint64(3) {
		three.Add(i * 0x9e3779b97f4a7c15)
	}
	of := func(name string, port int) traffic.Count {
		return traffic.Count{Target: traffic.Target{Kind: "project", Name: name, Port: port}, Requests: 100, Status: [6]int64{0, 0, 90, 0, 0, 10}, Millis: 1000, In: 5, Out: 7, Visitors: three}
	}
	blog := of("blog", 0)
	blog.Kind = "site"
	count(t, f.counts[0], now-1, of("shop", 3000), of("shop", 4000), of("gone", 3000), blog)
	count(t, f.counts[0], now-2, of("shop", 3000))
	count(t, f.counts[0], now-30, of("shop", 3000)) // before it was made: one with the same name
	if err := os.WriteFile(filepath.Join(f.counts[0], fmt.Sprintf("%d-BROKENBROKEN.json", now)), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.next(t)
	f.next(t)
	r, err := f.Report("project", "shop", "1h")
	if err != nil {
		t.Fatal(err)
	}
	if *r.Totals["requests"].Value != 300 || *r.Totals["errors"].Value != 30 || *r.Totals["bytes"].Value != 36 || *r.Totals["time"].Value != 10 || *r.Totals["visitors"].Value != 3 {
		t.Errorf("%s", asJSON(r.Totals))
	}
	if len(r.Ports) != 2 || r.Ports[0] != (PortVisits{3000, 200, 20}) || r.Status[2] != 270 {
		t.Errorf("%+v %v", r.Ports, r.Status)
	}
	if s := f.find(t, "project", "shop"); s.Requests != 300 || s.Errors != 30 || s.Visitors != 3 || s.Health.State != Trouble || s.Health.Reasons[0] != "10% of the requests of the last 15 minutes failed" {
		t.Errorf("%+v", s)
	}
	if r, _ := f.Report("site", "blog", "24h"); *r.Totals["requests"].Value != 100 || len(r.Ports) != 0 {
		t.Errorf("%s", asJSON(r))
	}
	if names, _ := f.db.Query(`SELECT count(*) FROM requests WHERE name = 'p:gone'`); names.Next() {
		var n int
		names.Scan(&n)
		if names.Close(); n != 0 {
			t.Error("counts of an instance that does not exist were kept")
		}
	}

	// Nothing of a deleted project is left for the next one of the same name.
	if err := f.Forget("project", "shop"); err != nil {
		t.Fatal(err)
	}
	r, err = f.Report("project", "shop", "1h")
	if err != nil || r.Since != 0 || r.Totals["requests"].Value != nil || r.Summary.Health.State != Unknown {
		t.Errorf("after it was deleted: %s %v", asJSON(r), err)
	}
}

func asJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestForecastNamesTheFastest(t *testing.T) {
	f := newFixture(t)
	created := f.now.Add(-20 * 24 * time.Hour)
	small := shop(created)
	small.Name = "small"
	f.projects.readings = []project.Reading{shop(created), small}
	now := minuteOf(f.now)
	for i := range int64(12 * hour) {
		at := now - 12*hour + i
		for name, u := range map[string]usage{
			vpsName:   {mem: new(4<<30 + i<<22), swap: new(int64(0)), disk: new(int64(50 << 30))},
			"p:shop":  {mem: new(100<<20 + i<<20), disk: new(int64(5 << 30))},
			"p:small": {mem: new(int64(100 << 20)), disk: new(int64(5 << 30))},
		} {
			u.at = at
			if err := f.db.addUsage(name, u); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.machine.MemUsed = 4<<30 + 12*hour<<22
	f.projects.readings[0].Memory = 100<<20 + 12*hour<<20
	f.next(t)
	s := f.find(t, "project", "shop")
	if len(s.Forecast) != 1 || s.Forecast[0].What != "memory" || s.Forecast[0].Fastest != nil {
		t.Fatalf("%+v", s.Forecast)
	}
	// 1 GB of memory, less 100 MB at the start, at 1 MB a minute.
	if left := time.UnixMilli(s.Forecast[0].At).Sub(f.now); (left - 204*time.Minute).Abs() > 10*time.Minute {
		t.Errorf("shop runs out in %v", left)
	}
	if s := f.find(t, "project", "small"); len(s.Forecast) != 0 {
		t.Errorf("small: %+v", s.Forecast)
	}
	vps, err := f.VPSReport("1h")
	if err != nil || len(vps.VPS.Forecast) != 1 || vps.VPS.Forecast[0].Fastest == nil || vps.VPS.Forecast[0].Fastest.Name != "shop" {
		t.Errorf("%+v %v", vps.VPS.Forecast, err)
	}
	if !strings.Contains(f.alerts["vps-memory-soon"], "shop grows most") {
		t.Errorf("%v", f.alerts)
	}
}

func TestHoursAreSummedUpAndOldRowsGo(t *testing.T) {
	f := newFixture(t)
	now := minuteOf(f.now) / day * day
	for _, at := range []int64{now - 8*day, now - 2*hour, now - 2*hour + 1} {
		if err := f.db.addUsage("p:a", usage{at: at, cpu: new(float64(at - now + 2*hour + 10)), rx: new(int64(60)), kills: 1}); err != nil {
			t.Fatal(err)
		}
		m := traffic.Minute{Minute: at, Counts: []traffic.Count{{Target: traffic.Target{Kind: "project", Name: "a", Port: 80}, Requests: 1}}}
		if err := f.db.addMinute(fmt.Sprint(at), m, func(t traffic.Target, _ int64) (string, bool) { return projectName(t.Name), true }); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(f.db.sumUp(now), f.db.sumUp(now), f.db.prune(now)); err != nil {
		t.Fatal(err)
	}
	hours, err := f.db.usageOf("p:a", now-30*day, now, now)
	if err != nil || len(hours) != 1 || *hours[0].cpu != 10.5 || *hours[0].rx != 120 || hours[0].kills != 2 || hours[0].minutes != 2 {
		t.Errorf("%s %v", asJSON(len(hours)), err)
	}
	visited, err := f.db.visitsOf("p:a", now-30*day, now, now)
	if err != nil || len(visited) != 1 || visited[0].requests != 2 {
		t.Errorf("%+v %v", visited, err)
	}
	if minutes, _ := f.db.usageOf("p:a", 0, now, 0); len(minutes) != 2 {
		t.Errorf("%d minutes are left", len(minutes))
	}
}

func TestADamagedDatabaseIsMadeAnew(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	if err := os.WriteFile(path, []byte(strings.Repeat("not a database ", 1000)), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.addUsage("v", usage{at: 1}); err != nil {
		t.Error(err)
	}
}

func TestAnswers(t *testing.T) {
	listen := func(serve func(net.Conn)) string {
		path := filepath.Join(t.TempDir(), "s")
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Skip(err)
		}
		t.Cleanup(func() { l.Close() })
		go func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				serve(conn)
			}
		}()
		return path
	}
	if !answers(t.Context(), listen(func(net.Conn) {})) {
		t.Error("an app that waits for a request does not count")
	}
	if answers(t.Context(), listen(func(c net.Conn) { c.Close() })) || answers(t.Context(), filepath.Join(t.TempDir(), "none")) {
		t.Error("nothing is there, but counts as an answer")
	}
}

func TestContainersAreAskedOnce(t *testing.T) {
	f := newFixture(t)
	for range 3 {
		if list, err := f.Containers(t.Context(), "shop"); err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
	}
	if f.projects.asked != 1 {
		t.Errorf("asked %d times", f.projects.asked)
	}
}

func TestWithoutAPlaceForAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(filepath.Join(file, File), Parts{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := errors.Join(c.db.addUsage("v", usage{at: 1}), c.db.sumUp(100), c.db.prune(100)); err != nil {
		t.Error(err)
	}
	if at, err := c.db.first("v"); err != nil || at != 0 && at != 1 {
		t.Error(at, err)
	}
}
