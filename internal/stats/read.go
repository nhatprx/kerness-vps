package stats

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/store"
	"vps-control/internal/traffic"
)

// The types here match those in web/src/stats.ts. Sizes are in bytes, times in milliseconds since 1970, and what is not
// known is null.

type Limits struct {
	CPU    int   `json:"cpu"`
	Memory int64 `json:"memory"`
	Disk   int64 `json:"disk"`
}

// Now is the last reading. CPU is in percent of the limit, RX and TX are in bytes per second.
type Now struct {
	CPU    *float64 `json:"cpu"`
	Memory *int64   `json:"memory"`
	Disk   *int64   `json:"disk"`
	RX     *float64 `json:"rx"`
	TX     *float64 `json:"tx"`
}

// Summary is how one instance is now. Requests, Errors and Visitors are those of the last 24 hours, and the visitors an estimate. The limits of a site and of a function are 0.
type Summary struct {
	Key
	State       string     `json:"state"`
	IsPublished bool       `json:"isPublished"`
	StartedAt   int64      `json:"startedAt"`
	Limits      Limits     `json:"limits"`
	Now         Now        `json:"now"`
	Health      Health     `json:"health"`
	Forecast    []Forecast `json:"forecast"`
	Requests    int64      `json:"requests"`
	Errors      int64      `json:"errors"`
	Visitors    int64      `json:"visitors"`
}

// VPS is how the VPS is now. Memory is what programs use, and MemoryTotal what the VPS has at the moment. It can get up to
// MemoryCeiling. Pool is the disk that the projects share. It lies on Disk.
type VPS struct {
	Now struct {
		CPU           float64 `json:"cpu"`
		Memory        int64   `json:"memory"`
		MemoryTotal   int64   `json:"memoryTotal"`
		MemoryCeiling int64   `json:"memoryCeiling"`
		Swap          int64   `json:"swap"`
		SwapTotal     int64   `json:"swapTotal"`
		Disk          int64   `json:"disk"`
		DiskTotal     int64   `json:"diskTotal"`
		Pool          int64   `json:"pool"`
		PoolTotal     int64   `json:"poolTotal"`
		RX            float64 `json:"rx"`
		TX            float64 `json:"tx"`
	} `json:"now"`
	Forecast []Forecast `json:"forecast"`

	killedAt int64
}

// Series has one value for each step, the oldest first. A value is null where nothing is known.
type Series = []*float64

// Span is the time that a report is about.
type Span struct {
	Range string `json:"range"`
	Start int64  `json:"start"`
	Step  int64  `json:"step"`
	// Since is when the first figures are from, or 0 when there are none.
	Since int64 `json:"since"`
}

// Total is one number for the whole time, and the same for the time of that length before it, or null if that is not
// completely known.
type Total struct {
	Value  *float64 `json:"value"`
	Before *float64 `json:"before"`
}

// PortVisits is about one port of a project.
type PortVisits struct {
	Port     int   `json:"port"`
	Requests int64 `json:"requests"`
	Errors   int64 `json:"errors"`
}

// Report is about one instance. The keys of Series and Totals are cpu, memory, disk, rx, tx, requests, visitors, errors,
// bytes, time (the mean) and slow (what 90% of the requests stay below), both in milliseconds. Kills only is a total.
type Report struct {
	Span
	Series  map[string]Series `json:"series"`
	Totals  map[string]Total  `json:"totals"`
	Status  [6]int64          `json:"status"` // requests by the first digit of the answer, and at 0 those without one
	Ports   []PortVisits      `json:"ports"`
	Summary Summary           `json:"summary"`
}

// VPSReport is about the VPS. The keys of Series are cpu, memory, swap, room (the memory that it had), disk, pool, rx and tx.
type VPSReport struct {
	Span
	Series    map[string]Series `json:"series"`
	VPS       VPS               `json:"vps"`
	Instances []Summary         `json:"instances"`
}

var ranges = map[string]window{"1h": {hour, 1}, "24h": {day, 15}, "7d": {7 * day, 2 * hour}, "30d": {30 * day, 6 * hour}}

func (c *Collector) end() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cmp.Or(c.until, minuteOf(time.Now()))
}

// detailFrom is where the minutes begin. Before that there are only hours.
func detailFrom(now int64) int64 { return (now - detailFor + hour) / hour * hour }

type spread struct {
	from int64
	w    window
}

func (s spread) at(minute int64) int { return int((minute - s.from) / s.w.step) }
func (s spread) len() int            { return int(s.w.span / s.w.step) }

// averages puts rows into steps. A sum of bytes becomes a rate per second.
func averages(rows []usage, s spread) map[string]Series {
	type cell struct{ sum, weight float64 }
	names := []string{"cpu", "memory", "swap", "room", "disk", "rx", "tx"}
	cells := map[string][]cell{}
	for _, name := range names {
		cells[name] = make([]cell, s.len())
	}
	for _, u := range rows {
		n := s.at(max(u.at, s.from))
		if n >= s.len() {
			continue
		}
		weight := float64(max(1, u.minutes))
		add := func(name string, value *int64, part float64) {
			if value != nil {
				cells[name][n].sum += float64(*value) * part
				cells[name][n].weight += weight
			}
		}
		if u.cpu != nil {
			cells["cpu"][n].sum += *u.cpu * weight
			cells["cpu"][n].weight += weight
		}
		add("memory", u.mem, weight)
		add("swap", u.swap, weight)
		add("room", u.room, weight)
		add("disk", u.disk, weight)
		add("rx", u.rx, 1.0/60)
		add("tx", u.tx, 1.0/60)
	}
	all := map[string]Series{}
	for _, name := range names {
		list := make(Series, s.len())
		for n, one := range cells[name] {
			if one.weight > 0 {
				list[n] = new(one.sum / one.weight)
			}
		}
		all[name] = list
	}
	return all
}

func mean(list Series) *float64 {
	sum, n := 0.0, 0.0
	for _, value := range list {
		if value != nil {
			sum, n = sum+*value, n+1
		}
	}
	if n == 0 {
		return nil
	}
	return new(sum / n)
}

// newest is the last known value: how full a disk is on average says nothing.
func newest(list Series) *float64 {
	for _, value := range slices.Backward(list) {
		if value != nil {
			return value
		}
	}
	return nil
}

// visitorsIn counts everybody once a day: the secret behind the sketches changes at midnight (UTC).
func visitorsIn(rows []sketchRow, from, to int64) float64 {
	days := map[int64]traffic.Sketch{}
	for _, r := range rows {
		if r.at >= from && r.at < to {
			sum := days[r.at/day]
			sum.Merge(r.sketch)
			days[r.at/day] = sum
		}
	}
	sum := int64(0)
	for _, one := range days {
		sum += one.Estimate()
	}
	return float64(sum)
}

// Report tells how an instance did in a range, which is 1h, 24h, 7d or 30d.
func (c *Collector) Report(kind, name, rangeName string) (Report, error) {
	w, ok := ranges[rangeName]
	if !ok {
		return Report{}, store.ErrBadRange
	}
	key := Key{kind, name}
	now := c.end()
	s := spread{now - w.span, w}
	r := Report{Span: Span{Range: rangeName, Start: millis(s.from), Step: millis(w.step)}, Totals: map[string]Total{}, Ports: []PortVisits{}}
	c.mu.Lock()
	if i := c.instances[key]; i != nil {
		r.Summary = i.Summary
	}
	c.mu.Unlock()
	r.Summary.Key = key
	r.Summary.Health.Reasons = append([]string{}, r.Summary.Health.Reasons...)
	r.Summary.Health.State = cmp.Or(r.Summary.Health.State, Unknown)
	r.Summary.Forecast = append([]Forecast{}, r.Summary.Forecast...)

	before := spread{s.from - w.span, w}
	detail := detailFrom(now)
	rows, err1 := c.db.usageOf(key.name(), before.from, now, detail)
	visited, err2 := c.db.visitsOf(key.name(), before.from, now, detail)
	first, err3 := c.db.first(key.name())
	size := int64(slot)
	if w.span > day {
		size = hour
	}
	sketches, err4 := c.db.sketchesOf(key.name(), size, before.from, now)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return r, err
	}
	r.Since = millis(first)
	hasBefore := first > 0 && first <= before.from+w.step && before.from >= now-hoursFor
	var old, current []usage
	for _, u := range rows {
		if u.at < s.from {
			old = append(old, u)
		} else {
			current = append(current, u)
		}
	}
	r.Series = averages(current, s)
	delete(r.Series, "swap")
	delete(r.Series, "room")
	oldSeries := averages(old, before)
	total := func(name string, value, earlier *float64) {
		if !hasBefore {
			earlier = nil
		}
		r.Totals[name] = Total{value, earlier}
	}
	for _, name := range []string{"cpu", "memory", "rx", "tx"} {
		total(name, mean(r.Series[name]), mean(oldSeries[name]))
	}
	total("disk", newest(r.Series["disk"]), newest(oldSeries["disk"]))
	kills := [2]float64{}
	for _, u := range old {
		kills[0] += float64(u.kills)
	}
	for _, u := range current {
		kills[1] += float64(u.kills)
	}
	total("kills", new(kills[1]), new(kills[0]))
	if first == 0 {
		first = now // nothing is known, so there is nothing to show, not even a zero
	}
	c.addVisits(&r, visited, sketches, s, first, total)
	return r, nil
}

func (c *Collector) addVisits(r *Report, rows []visitRow, sketches []sketchRow, s spread, first int64, total func(name string, value, earlier *float64)) {
	steps := make([]visits, s.len())
	var sum, earlier visits
	ports := map[int]*PortVisits{}
	for _, v := range rows {
		if v.at < s.from {
			earlier.add(v.visits)
			continue
		}
		if n := s.at(v.at); n < len(steps) {
			steps[n].add(v.visits)
		}
		sum.add(v.visits)
		if ports[v.port] == nil {
			ports[v.port] = &PortVisits{Port: v.port}
		}
		ports[v.port].Requests += v.requests
		ports[v.port].Errors += v.status[5]
	}
	r.Status = sum.status
	if r.Summary.Kind == traffic.OfProject {
		for _, one := range ports {
			r.Ports = append(r.Ports, *one)
		}
		slices.SortFunc(r.Ports, func(a, b PortVisits) int { return cmp.Compare(a.Port, b.Port) })
	}
	names := []string{"requests", "visitors", "errors", "bytes", "time", "slow"}
	for _, name := range names {
		r.Series[name] = make(Series, s.len())
	}
	for n, v := range steps {
		from := s.from + int64(n)*s.w.step
		if from+s.w.step <= first {
			continue // before that, nobody counted
		}
		visitors := float64(v.visitors)
		if s.w.step >= slot {
			visitors = visitorsIn(sketches, from, from+s.w.step)
		}
		for name, value := range map[string]float64{"requests": float64(v.requests), "visitors": visitors, "errors": float64(v.status[5]), "bytes": float64(v.in + v.out)} {
			r.Series[name][n] = new(value)
		}
		r.Series["time"][n], r.Series["slow"][n] = times(v)
	}
	seen := func(value float64) *float64 {
		if r.Since == 0 {
			return nil
		}
		return new(value)
	}
	total("requests", seen(float64(sum.requests)), new(float64(earlier.requests)))
	total("visitors", seen(visitorsIn(sketches, s.from/slot*slot, s.from+s.w.span)), new(visitorsIn(sketches, s.from-s.w.span, s.from/slot*slot)))
	total("errors", seen(float64(sum.status[5])), new(float64(earlier.status[5])))
	total("bytes", seen(float64(sum.in+sum.out)), new(float64(earlier.in+earlier.out)))
	time, slow := times(sum)
	oldTime, oldSlow := times(earlier)
	total("time", time, oldTime)
	total("slow", slow, oldSlow)
}

func times(v visits) (mean, slow *float64) {
	if v.requests == 0 {
		return nil, nil
	}
	return new(v.millis / float64(v.requests)), new(traffic.Quantile(v.slow, 0.9))
}

// Instances are all of them as they are now.
func (c *Collector) Instances() []Summary {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := []Summary{}
	for _, i := range c.instances {
		s := i.Summary
		s.Forecast = append([]Forecast{}, s.Forecast...)
		s.Health.State, s.Health.Reasons = cmp.Or(s.Health.State, Unknown), append([]string{}, s.Health.Reasons...)
		list = append(list, s)
	}
	slices.SortFunc(list, func(a, b Summary) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Kind, b.Kind)) })
	return list
}

// VPSReport tells how the VPS did, and how all instances are now.
func (c *Collector) VPSReport(rangeName string) (VPSReport, error) {
	w, ok := ranges[rangeName]
	if !ok {
		return VPSReport{}, store.ErrBadRange
	}
	now := c.end()
	s := spread{now - w.span, w}
	r := VPSReport{Span: Span{Range: rangeName, Start: millis(s.from), Step: millis(w.step)}, Instances: c.Instances()}
	rows, err1 := c.db.usageOf(vpsName, s.from, now, detailFrom(now))
	pool, err2 := c.db.usageOf(poolName, s.from, now, detailFrom(now))
	first, err3 := c.db.first(vpsName)
	r.Since = millis(first)
	r.Series = averages(rows, s)
	r.Series["pool"] = averages(pool, s)["disk"]
	c.mu.Lock()
	r.VPS = c.vps
	c.mu.Unlock()
	r.VPS.Forecast = append([]Forecast{}, r.VPS.Forecast...)
	return r, errors.Join(err1, err2, err3)
}

const containersFor = 20 * time.Second

// containers remembers what Docker in a project has said, because asking starts programs in there.
type containers struct {
	known map[string]*said
}

type said struct {
	asking sync.Mutex
	at     time.Time
	list   []project.Inner
	err    error
}

// asking keeps many viewers from starting many programs.
var asking = make(chan struct{}, 3)

func (c *Collector) Containers(ctx context.Context, name string) ([]project.Inner, error) {
	c.mu.Lock()
	if c.containers.known == nil {
		c.containers.known = map[string]*said{}
	}
	s := c.containers.known[name]
	if s == nil {
		s = &said{}
		c.containers.known[name] = s
	}
	c.mu.Unlock()
	s.asking.Lock()
	defer s.asking.Unlock()
	if time.Since(s.at) < containersFor {
		return s.list, s.err
	}
	select {
	case asking <- struct{}{}:
		defer func() { <-asking }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// Not that of the viewer, because others wait for the same answer.
	s.list, s.err = c.Projects.Containers(context.WithoutCancel(ctx), name)
	s.at = time.Now()
	return s.list, s.err
}
