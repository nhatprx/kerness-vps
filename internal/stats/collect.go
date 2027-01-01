package stats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"syscall"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/siteserver"
	"vps-control/internal/system"
	"vps-control/internal/traffic"
)

const (
	sampleEvery  = 10 * time.Second
	forecastEach = 10 // minutes
	measureEach  = 30 // minutes, for the folders of the sites
	pruneEach    = hour
	// The counters write a minute a few seconds after its end.
	afterMinute = 10 * time.Second
	askWithin   = 30 * time.Second
	killsShown  = 10 // minutes, for the alert
	warnBefore  = 24 * time.Hour
	mostFile    = 16 << 20
)

// Projects is what the statistics need of package project.
type Projects interface {
	Readings(ctx context.Context) ([]project.Reading, error)
	FunctionReadings(ctx context.Context) ([]project.Reading, error) // the names are the IDs of people
	Pool(ctx context.Context) (used, total uint64, err error)
	Containers(ctx context.Context, name string) ([]project.Inner, error)
}

// Site is a static site. Live is 0 as long as it shows nothing.
type Site struct {
	Name string
	Live int
}

type Parts struct {
	Projects Projects
	// Machine is the last reading of the VPS, or nil.
	Machine func() *system.Metrics
	Sites   func() []Site
	// Functions may be nil.
	Functions func() []Function
	// Alert raises and ends an alert for the owner.
	Alert func(key string, isBad bool, message string)
	// DiskPercent is where the owner wants to hear of a full disk.
	DiskPercent func() int

	// The tests replace these.
	counts []string
	answer func(ctx context.Context, socket string) bool
	folder string
}

// Collector looks at everything once a minute.
type Collector struct {
	Parts
	db database

	busy sync.Mutex // one round, or one removal, at a time

	mu         sync.Mutex
	until      int64 // the first minute that is not complete yet
	instances  map[Key]*instance
	vps        VPS
	forgotten  map[Key]int64
	containers containers

	// Only a round uses these.
	samples []system.Metrics
	kills   struct{ vps, projects, told, before uint64 }
	// functionKills are those of the machines with functions, by person.
	functionKills map[string]uint64
	hasProjects   bool
	hadMachine    bool
	lastMachine   system.Metrics
}

// instance is what is known of one between the rounds.
type instance struct {
	Summary
	createdAt int64
	last      *project.Reading
	lastAt    time.Time
	missed    map[int]int // looks in a row at a port without an answer
	killedAt  int64       // minute
	hasLive   bool
	fullDisk  float64 // percent of the disk that all functions of the person share
}

func New(path string, parts Parts) (*Collector, error) {
	db, err := open(path)
	if err != nil {
		log.Printf("The statistics are only kept until the next start: %v", err)
		if db, err = inMemory(); err != nil {
			return nil, err
		}
	}
	parts.counts = []string{traffic.CountsOfProjects, traffic.CountsOfSites}
	parts.answer, parts.folder = answers, siteserver.Public
	return &Collector{Parts: parts, db: db, instances: map[Key]*instance{}, forgotten: map[Key]int64{}}, nil
}

func (c *Collector) Close() error { return c.db.Close() }

func (c *Collector) Run(ctx context.Context) {
	tick := time.NewTicker(sampleEvery)
	defer tick.Stop()
	done := minuteOf(time.Now())
	for {
		if now := c.Machine(); now != nil {
			c.samples = append(c.samples, *now)
		}
		if minute := minuteOf(time.Now().Add(-afterMinute)); minute > done || c.isNew() {
			done = minute
			c.round(ctx, time.Now())
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (c *Collector) isNew() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.until == 0
}

// round takes in the minute that has just ended.
func (c *Collector) round(ctx context.Context, now time.Time) {
	c.busy.Lock()
	defer c.busy.Unlock()
	minute := minuteOf(now) - 1
	ctx, cancel := context.WithTimeout(ctx, askWithin)
	defer cancel()
	var errs []error
	keep := func(err error) { errs = append(errs, err) }

	readings, err := c.Projects.Readings(ctx)
	if err == nil {
		keep(c.takeProjects(readings, now, minute))
		c.hasProjects = true
	}
	c.takeSites(minute)
	var functions []project.Reading // nil when they are not known
	if c.Functions != nil && len(c.Functions()) > 0 {
		functions, _ = c.Projects.FunctionReadings(ctx) // if Incus is away, Readings says so
	}
	keep(c.takeFunctions(functions, minute))
	keep(c.takeVPS(ctx, minute))
	if c.hasProjects { // before that, the counts would seem to be about nothing
		keep(c.takeCounts())
	}
	c.look(ctx, readings)
	if minute%pruneEach == 5 || c.isNew() { // a little after the hour, when all counts are there
		keep(c.db.sumUp(minute + 1))
		keep(c.db.prune(minute + 1))
		if err == nil {
			keep(c.forgetGone(minute))
		}
	}
	c.mu.Lock()
	isFirst := c.until == 0
	c.until = minute + 1
	c.mu.Unlock()
	keep(c.describe(minute, isFirst || minute%forecastEach == 0))
	// Incus can be away for a while, and the page of the projects says so.
	if err := errors.Join(errs...); err != nil && ctx.Err() == nil {
		log.Printf("Statistics: %v", err)
	}
}

func signed[N uint64 | int64](n N) *int64 { return new(int64(n)) }

func (c *Collector) takeProjects(readings []project.Reading, now time.Time, minute int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var errs []error
	found := map[Key]bool{}
	for _, r := range readings {
		key := Key{traffic.OfProject, r.Name}
		found[key] = true
		i := c.instances[key]
		if i == nil || i.createdAt != r.CreatedAt {
			i = &instance{Summary: Summary{Key: key}, missed: map[int]int{}, createdAt: r.CreatedAt}
			c.instances[key] = i
		}
		u := usage{at: minute}
		if r.Disk != nil {
			u.disk = signed(*r.Disk)
		}
		before := i.last
		isSame := before != nil && r.State == "running" && before.State == "running" && before.StartedAt == r.StartedAt && r.CPU >= before.CPU
		i.State, i.StartedAt, i.IsPublished = r.State, r.StartedAt, len(r.Ports) > 0
		i.Now = Now{Disk: u.disk}
		i.Limits = Limits{r.Limits.CPU, int64(r.Limits.MemoryGB) << 30, int64(r.Limits.DiskGB) << 30}
		if r.State == "running" {
			u.mem = signed(r.Memory)
			i.Now.Memory = u.mem
		}
		if isSame {
			seconds := now.Sub(i.lastAt).Seconds()
			if r.Limits.CPU > 0 && seconds > 0 {
				u.cpu = new(min(100, (r.CPU-before.CPU).Seconds()/seconds/float64(r.Limits.CPU)*100))
			}
			grown := func(a, b uint64) *int64 { return signed(b - min(a, b)) }
			u.rx, u.tx = grown(before.RX, r.RX), grown(before.TX, r.TX)
			if seconds > 0 {
				i.Now.RX, i.Now.TX = new(float64(*u.rx)/seconds), new(float64(*u.tx)/seconds)
			}
			i.Now.CPU = u.cpu
			if kills := r.Kills - min(before.Kills, r.Kills); kills > 0 {
				u.kills, i.killedAt = int64(kills), minute
				c.kills.projects += kills
				message := fmt.Sprintf("Linux ended a program in the instance %s, because the VPS had no RAM left", r.Name)
				if r.OverLimit > before.OverLimit {
					message = fmt.Sprintf("Linux ended a program in the instance %s, because it reached its limit of %d GB of RAM", r.Name, r.Limits.MemoryGB)
				}
				c.Alert("oom:"+r.Name, true, message)
			}
		}
		if i.killedAt == 0 || minute-i.killedAt > killsShown {
			c.Alert("oom:"+r.Name, false, "")
		}
		i.last, i.lastAt = &r, now
		errs = append(errs, c.db.addUsage(projectName(r.Name), u))
	}
	for key := range c.instances {
		if key.Kind == traffic.OfProject && !found[key] {
			delete(c.instances, key)
			c.Alert("oom:"+key.Name, false, "")
		}
	}
	return errors.Join(errs...)
}

func (c *Collector) takeSites(minute int64) {
	sites := c.Sites()
	sizes := map[string]int64{}
	for _, s := range sites { // before the lock: this can take a while
		if minute%measureEach == 0 || !c.isKnown(Key{traffic.OfSite, s.Name}) {
			sizes[s.Name] = sizeOf(filepath.Join(c.folder, s.Name))
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	found := map[Key]bool{}
	for _, s := range sites {
		key := Key{traffic.OfSite, s.Name}
		found[key] = true
		i := c.instances[key]
		if i == nil {
			i = &instance{Summary: Summary{Key: key, State: "running"}, missed: map[int]int{}}
			c.instances[key] = i
		}
		i.hasLive, i.IsPublished = s.Live > 0, s.Live > 0
		if size, ok := sizes[s.Name]; ok {
			i.Now.Disk = &size
		}
		if err := c.db.addUsage(siteName(s.Name), usage{at: minute, disk: i.Now.Disk}); err != nil {
			log.Printf("Statistics: %v", err)
		}
	}
	for key := range c.instances {
		if key.Kind == traffic.OfSite && !found[key] {
			delete(c.instances, key)
		}
	}
}

func (c *Collector) isKnown(key Key) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.instances[key] != nil
}

func sizeOf(folder string) (sum int64) {
	_ = filepath.WalkDir(folder, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil // what is being deleted
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			sum += info.Size()
		}
		return nil
	})
	return sum
}

func (c *Collector) takeVPS(ctx context.Context, minute int64) error {
	samples := c.samples
	c.samples = nil
	used, total, err := c.Projects.Pool(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	var errs []error
	if err == nil {
		c.vps.Now.Pool, c.vps.Now.PoolTotal = int64(used), int64(total)
		limit := c.DiskPercent()
		c.Alert("pool", percent(float64(used), float64(total)) >= float64(limit), fmt.Sprintf("The disk that all instances share is more than %d%% full", limit))
		errs = append(errs, c.db.addUsage(poolName, usage{at: minute, disk: signed(used)}))
	}
	if len(samples) == 0 {
		return errors.Join(errs...)
	}
	last := samples[len(samples)-1]
	average := func(of func(system.Metrics) float64) *float64 {
		sum := 0.0
		for _, s := range samples {
			sum += of(s)
		}
		return new(sum / float64(len(samples)))
	}
	u := usage{at: minute, cpu: average(func(s system.Metrics) float64 { return s.CPU }), swap: signed(last.SwapUsed), room: signed(last.MemTotal), disk: signed(last.DiskUsed),
		mem: new(int64(*average(func(s system.Metrics) float64 { return float64(s.MemUsed) }))),
		rx:  new(int64(*average(func(s system.Metrics) float64 { return s.RX }) * 60)), tx: new(int64(*average(func(s system.Metrics) float64 { return s.TX }) * 60))}
	n := &c.vps.Now
	n.CPU, n.Memory, n.MemoryTotal, n.MemoryCeiling = last.CPU, int64(last.MemUsed), int64(last.MemTotal), int64(max(last.MemTotal, last.MemCeiling))
	n.Swap, n.SwapTotal, n.Disk, n.DiskTotal, n.RX, n.TX = int64(last.SwapUsed), int64(last.SwapTotal), int64(last.DiskUsed), int64(last.DiskTotal), last.RX, last.TX
	if c.hadMachine && last.OOMKills > c.lastMachine.OOMKills {
		u.kills = int64(last.OOMKills - c.lastMachine.OOMKills)
		c.kills.vps += uint64(u.kills)
	}
	c.hadMachine, c.lastMachine = true, last
	// Linux counts those in projects too. The two are not read at the same moment, so only what is still there in the next
	// round counts as one outside of the projects.
	outside := c.kills.vps - min(c.kills.projects, c.kills.vps)
	isNew := min(outside, c.kills.before) > c.kills.told
	c.kills.told, c.kills.before = max(c.kills.told, min(outside, c.kills.before)), outside
	if isNew {
		c.vps.killedAt = minute
	}
	c.Alert("oom", c.vps.killedAt > 0 && minute-c.vps.killedAt <= killsShown, "The VPS ran out of RAM, and Linux ended a program outside of the instances")
	return errors.Join(append(errs, c.db.addUsage(vpsName, u))...)
}

var countFile = regexp.MustCompile(`^[0-9]{1,12}-[A-Z0-9]{10,60}\.json$`)

// takeCounts reads what the counters have written. They are other programs that talk to strangers, so only numbers are
// taken over, and only for what exists.
func (c *Collector) takeCounts() error {
	c.mu.Lock()
	born := map[Key]int64{}
	for key, i := range c.instances {
		born[key] = max(i.createdAt/millis(1), c.forgotten[key])
		if key.Kind == OfFunction { // the last visits of a project with this name do not count for it
			born[key] = max(born[key], c.forgotten[Key{traffic.OfProject, key.Name}])
		}
	}
	c.mu.Unlock()
	now := minuteOf(time.Now())
	nameOf := func(t traffic.Target, minute int64) (name string, isWanted bool) {
		c.mu.Lock()
		key := c.counted(t)
		c.mu.Unlock()
		since, ok := born[key]
		return key.name(), ok && minute >= max(since, now-day/2) && minute <= now+1 && t.Port >= 0 && t.Port <= 65535
	}
	var errs []error
	for _, folder := range c.counts {
		files, err := os.ReadDir(folder)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		for _, f := range files {
			if !countFile.MatchString(f.Name()) || !f.Type().IsRegular() {
				continue
			}
			var isSeen bool
			if err := c.db.QueryRow(`SELECT count(*) FROM seen WHERE file = ?`, f.Name()).Scan(&isSeen); err != nil || isSeen {
				errs = append(errs, err)
				continue
			}
			var m traffic.Minute
			if err := readCounts(folder, f.Name(), &m); err != nil {
				errs = append(errs, err)
				m = traffic.Minute{Minute: now} // it would not get better
			}
			errs = append(errs, c.db.addMinute(f.Name(), m, nameOf))
		}
	}
	return errors.Join(errs...)
}

func readCounts(folder, name string, into *traffic.Minute) error {
	root, err := os.OpenRoot(folder) // follows no link out of it
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0) // does not wait for anybody, whatever it is
	if err != nil {
		return err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, mostFile))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// look asks every port that domains lead to, and the sites.
func (c *Collector) look(ctx context.Context, readings []project.Reading) {
	type place struct {
		key    Key
		port   int
		socket string
	}
	var places []place
	for _, r := range readings {
		if r.State != "running" {
			continue
		}
		for _, port := range r.Ports {
			places = append(places, place{Key{traffic.OfProject, r.Name}, port, project.WebSocket(r.Name, port)})
		}
	}
	c.mu.Lock()
	for key, i := range c.instances {
		if key.Kind == traffic.OfSite && i.hasLive {
			places = append(places, place{key, 0, siteserver.Socket(key.Name)})
		}
	}
	c.mu.Unlock()
	missing := make([]bool, len(places))
	room := make(chan struct{}, 16)
	var all sync.WaitGroup
	for n, p := range places {
		all.Go(func() {
			room <- struct{}{}
			defer func() { <-room }()
			missing[n] = !c.answer(ctx, p.socket)
		})
	}
	all.Wait()
	if ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	next := map[Key]map[int]int{}
	for n, p := range places {
		i := c.instances[p.key]
		if i == nil || !missing[n] {
			continue
		}
		if next[p.key] == nil {
			next[p.key] = map[int]int{}
		}
		next[p.key][p.port] = i.missed[p.port] + 1
	}
	for key, i := range c.instances {
		i.missed = next[key]
	}
}

const staysOpen = 400 * time.Millisecond

// answers says whether an app is behind a socket. Incus takes every visitor in, and closes at once when it finds nobody in
// the project. No request is sent, so the app does not notice.
func answers(ctx context.Context, socket string) bool {
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(staysOpen))
	_, err = conn.Read(make([]byte, 1))
	var late net.Error
	return err == nil || errors.As(err, &late) && late.Timeout()
}

// describe makes what the pages show of now.
func (c *Collector) describe(minute int64, withForecast bool) error {
	c.mu.Lock()
	keys := []Key{}
	for key := range c.instances {
		keys = append(keys, key)
	}
	c.mu.Unlock()
	var errs []error
	for _, key := range keys {
		visited, err := c.db.visitsOf(key.name(), minute+1-day, minute+1, 0)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var today, recent visits
		for _, v := range visited {
			today.add(v.visits)
			if v.at > minute-errorsWithin {
				recent.add(v.visits)
			}
		}
		c.mu.Lock()
		i := c.instances[key]
		if i == nil {
			c.mu.Unlock()
			continue
		}
		i.Requests, i.Errors = today.requests, today.status[5]
		// The sketches are larger than the rest, so the visitors are counted again less often.
		needsVisitors := today.requests > 0 && (withForecast || i.Visitors == 0)
		if today.requests == 0 {
			i.Visitors = 0
		}
		s := signs{kind: key.Kind, state: i.State, hasLive: i.hasLive, requests: recent.requests, errors: recent.status[5]}
		if i.Now.Memory != nil {
			s.memory = percent(float64(*i.Now.Memory), float64(i.Limits.Memory))
		}
		if i.Now.Disk != nil {
			s.disk = percent(float64(*i.Now.Disk), float64(i.Limits.Disk))
		}
		for port, times := range i.missed {
			if times >= missedLooks {
				s.silent = append(s.silent, port)
			}
		}
		slices.Sort(s.silent)
		if i.killedAt > 0 && minute-i.killedAt < killsWithin {
			s.kills = 1
		}
		if key.Kind == OfFunction {
			s.disk = i.fullDisk
		}
		i.Health = judge(s)
		limits, startedAt := i.Limits, i.StartedAt
		c.mu.Unlock()
		if needsVisitors {
			from := (minute + 1 - day) / hour * hour
			sketches, err := c.db.sketchesOf(key.name(), hour, from, minute+1)
			errs = append(errs, err)
			c.mu.Lock()
			if i := c.instances[key]; i != nil && err == nil {
				i.Visitors = int64(visitorsIn(sketches, from, minute+1))
			}
			c.mu.Unlock()
		}
		if !withForecast || key.Kind != traffic.OfProject {
			continue
		}
		list, err := c.forecast(key.name(), minute+1, float64(limits.Memory), float64(limits.Disk), startedAt)
		errs = append(errs, err)
		c.mu.Lock()
		if i := c.instances[key]; i != nil && err == nil {
			i.Forecast = list
		}
		c.mu.Unlock()
	}
	if withForecast {
		errs = append(errs, c.forecastVPS(keys, minute+1))
	}
	return errors.Join(errs...)
}

func (k Key) name() string {
	switch k.Kind {
	case traffic.OfSite:
		return siteName(k.Name)
	case OfFunction:
		return functionName(k.Name)
	}
	return projectName(k.Name)
}

// points are averages of a value in the steps of a window that ends at now.
func points(rows []usage, w window, now int64, of func(usage) *int64) (list []point) {
	from, sums, counts := now-w.span, make([]float64, w.span/w.step), make([]float64, w.span/w.step)
	for _, u := range rows {
		if value := of(u); value != nil && u.at >= from && u.at < now {
			n := (u.at - from) / w.step
			sums[n], counts[n] = sums[n]+float64(*value), counts[n]+1
		}
	}
	for n, sum := range sums {
		if counts[n] > 0 {
			list = append(list, point{float64(from + int64(n)*w.step + w.step/2), sum / counts[n]})
		}
	}
	return list
}

func diskOf(u usage) *int64   { return u.disk }
func memoryOf(u usage) *int64 { return u.mem }

// history reads what a window needs. The minutes are only for the short one.
func (c *Collector) history(name string, now int64) (map[window][]usage, error) {
	recent, err1 := c.db.usageOf(name, now-windows[0].span, now, 0)
	hours, err2 := c.db.usageOf(name, now-windows[len(windows)-1].span, now, now/hour*hour)
	all := map[window][]usage{}
	for n, w := range windows {
		all[w] = hours
		if n == 0 {
			all[w] = recent
		}
	}
	return all, errors.Join(err1, err2)
}

func (c *Collector) forecast(name string, now int64, memory, disk float64, startedAt int64) ([]Forecast, error) {
	history, err := c.history(name, now)
	if err != nil {
		return nil, err
	}
	list := []Forecast{}
	if startedAt > 0 { // a restart gives the memory back
		sinceStart := func(u usage) *int64 {
			if u.at < startedAt/millis(1) {
				return nil
			}
			return u.mem
		}
		if f := soonest(ofMemory, memory, func(w window) []point { return points(history[w], w, now, sinceStart) }); f != nil {
			list = append(list, *f)
		}
	}
	if f := soonest(ofDisk, disk, func(w window) []point { return points(history[w], w, now, diskOf) }); f != nil {
		list = append(list, *f)
	}
	return list, nil
}

// forecastVPS works with what all use together, and not with what they may use: that can be more than there is.
func (c *Collector) forecastVPS(keys []Key, now int64) error {
	history, err := c.history(vpsName, now)
	if err != nil {
		return err
	}
	pool, err := c.history(poolName, now)
	if err != nil {
		return err
	}
	c.mu.Lock()
	n := c.vps.Now
	c.mu.Unlock()
	withSwap := func(u usage) *int64 {
		if u.mem == nil || u.swap == nil {
			return u.mem
		}
		return new(*u.mem + *u.swap)
	}
	list := []Forecast{}
	add := func(of func(usage) *int64, found ...*Forecast) error {
		var first *Forecast
		for _, f := range found {
			if f != nil && (first == nil || f.At < first.At) {
				first = f
			}
		}
		if first == nil {
			return nil
		}
		var err error
		first.Fastest, err = c.fastest(keys, first.window, now, of)
		list = append(list, *first)
		return err
	}
	err1 := add(memoryOf, soonest(ofMemory, float64(n.MemoryCeiling+n.SwapTotal), func(w window) []point { return points(history[w], w, now, withSwap) }))
	err2 := add(diskOf, soonest(ofDisk, float64(n.DiskTotal), func(w window) []point { return points(history[w], w, now, diskOf) }),
		soonest(ofDisk, float64(n.PoolTotal), func(w window) []point { return points(pool[w], w, now, diskOf) }))
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vps.Forecast = list
	c.warn(ofMemory, "RAM", "vps-memory-soon")
	c.warn(ofDisk, "disk", "vps-disk-soon")
	return errors.Join(err1, err2)
}

// warn tells the owner while there is still time to do something. The date moves with every look, so the alert only ends
// when it is far away again.
func (c *Collector) warn(what, name, key string) {
	left := time.Duration(0)
	message := ""
	for _, f := range c.vps.Forecast {
		if f.What != what {
			continue
		}
		left = time.Until(time.UnixMilli(f.At))
		message = fmt.Sprintf("The VPS may run out of %s in about %.0f hours, if its use goes on to grow like this. This is an estimate", name, max(1, left.Hours()))
		if f.Fastest != nil {
			message += fmt.Sprintf(". %s grows most", f.Fastest.Name)
		}
	}
	isSoon := message != "" && left < warnBefore
	if !isSoon && message != "" && left < 2*warnBefore {
		return
	}
	c.Alert(key, isSoon, message)
}

// fastest finds the instance that grows most, when it has at least a quarter of what all grow together.
func (c *Collector) fastest(keys []Key, w window, now int64, of func(usage) *int64) (*Key, error) {
	best, most, sum := Key{}, 0.0, 0.0
	for _, key := range keys {
		history, err := c.history(key.name(), now)
		if err != nil {
			return nil, err
		}
		slope, _ := slopeOf(points(history[w], w, now, of))
		sum += max(0, slope)
		if slope > most {
			best, most = key, slope
		}
	}
	if most == 0 || most < sum/4 {
		return nil, nil
	}
	return &best, nil
}

// Forget deletes all about a project, a site or a function that is deleted. A new one of the same name may belong to somebody else.
func (c *Collector) Forget(kind, name string) error {
	c.busy.Lock()
	defer c.busy.Unlock()
	key := Key{kind, name}
	c.mu.Lock()
	delete(c.instances, key)
	delete(c.containers.known, name)
	c.forgotten[key] = minuteOf(time.Now()) + 1
	c.mu.Unlock()
	return c.db.forget(key.name())
}

// forgetGone is for what was deleted outside of the dashboard. It gets a day, because a backup can bring it back.
func (c *Collector) forgetGone(minute int64) error {
	names, err := c.db.names()
	if err != nil {
		return err
	}
	c.mu.Lock()
	for key := range c.instances {
		delete(names, key.name())
	}
	for key, at := range c.forgotten {
		if at < minute-day {
			delete(c.forgotten, key)
		}
	}
	c.mu.Unlock()
	delete(names, vpsName)
	delete(names, poolName)
	for name, last := range names {
		if last < minute-day-hour {
			err = errors.Join(err, c.db.forget(name))
		}
	}
	return err
}
