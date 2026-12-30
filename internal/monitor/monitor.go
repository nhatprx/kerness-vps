// Package monitor polls the machine, records history and raises alerts.
package monitor

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"vps-control/internal/host"
	"vps-control/internal/store"
	"vps-control/internal/system"
)

const (
	pollEvery       = 4 * time.Second
	persistEvery    = 30 * time.Second
	containersEvery = 30 * time.Second
	sitesEvery      = time.Minute
	pruneEvery      = time.Hour
)

type Machine interface {
	Metrics() (system.Metrics, error)
	Containers(ctx context.Context, withStats bool) ([]system.Container, error)
}

type SiteStatus struct {
	URL       string  `json:"url"`
	OK        *bool   `json:"ok"`
	Status    *int    `json:"status"`
	LatencyMS *int64  `json:"latencyMs"`
	Error     *string `json:"error"`
	CheckedAt *int64  `json:"checkedAt"`
}

// Snapshot matches the type of the same name in web/src/types.ts.
type Snapshot struct {
	TS           int64           `json:"ts"`
	VMName       string          `json:"vmName"`
	Guest        *system.Metrics `json:"guest"`
	Machine      *host.Machine   `json:"machine"`
	GuestError   *string         `json:"guestError"`
	Sites        []SiteStatus    `json:"sites"`
	ActiveAlerts []string        `json:"activeAlerts"`
	LastEvent    *store.Event    `json:"lastEvent"`
}

type Monitor struct {
	name    string
	store   *store.Store
	machine Machine
	windows Windows
	alerts  *alerts

	mu           sync.Mutex
	metrics      *system.Metrics
	metricsErr   error
	samples      []system.Metrics
	sites        map[string]SiteStatus
	lastEvent    *store.Event
	wasRunning   map[string]bool
	expectedDown map[string]time.Time // containers asked to stop, and since when they are; zero while they still run
	subscribers  map[chan struct{}]bool
}

// Windows is the machine that runs the VPS.
type Windows interface {
	Machine() *host.Machine // nil when it is not connected
	SetGuest(g host.Guest)  // tells it how busy the VPS is
}

func New(name string, st *store.Store, machine Machine, windows Windows) *Monitor {
	return &Monitor{
		name: name, store: st, machine: machine, windows: windows, alerts: newAlerts(),
		sites: map[string]SiteStatus{}, wasRunning: map[string]bool{}, expectedDown: map[string]time.Time{}, subscribers: map[chan struct{}]bool{},
	}
}

func (m *Monitor) Name() string { return m.name }

// Run blocks until ctx ends. Jobs are independent, so a slow site check never delays the metrics.
func (m *Monitor) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, job := range []struct {
		every time.Duration
		work  func(context.Context)
	}{
		{pollEvery, m.poll}, {persistEvery, m.persist}, {containersEvery, m.checkContainers}, {sitesEvery, m.CheckSites}, {pruneEvery, m.prune},
	} {
		wg.Go(func() {
			tick := time.NewTicker(job.every)
			defer tick.Stop()
			for {
				job.work(ctx)
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		})
	}
	wg.Wait()
}

// Subscribe returns a channel that signals whenever Snapshot has something new. Slow readers skip updates.
func (m *Monitor) Subscribe() (updates <-chan struct{}, cancel func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribers[ch] = true
	return ch, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.subscribers, ch)
	}
}

func (m *Monitor) publish() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range m.subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Event records what happened by itself.
func (m *Monitor) Event(kind store.EventKind, message string, ok bool) {
	m.EventBy("", kind, message, ok)
}

// EventBy records what a person did.
func (m *Monitor) EventBy(person string, kind store.EventKind, message string, ok bool) {
	e, err := m.store.AddEvent(kind, person, message, ok)
	if err != nil {
		log.Printf("Could not save the event %q: %v", message, err)
		return
	}
	m.mu.Lock()
	m.lastEvent = &e
	m.mu.Unlock()
	m.publish()
}

func (m *Monitor) Snapshot() (Snapshot, error) {
	settings, err := m.store.Settings()
	if err != nil {
		return Snapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Snapshot{
		TS: time.Now().UnixMilli(), VMName: m.name, Guest: m.metrics, Machine: m.windows.Machine(),
		Sites: []SiteStatus{}, ActiveAlerts: m.alerts.active(), LastEvent: m.lastEvent,
	}
	if m.metricsErr != nil {
		text := m.metricsErr.Error()
		s.GuestError = &text
	}
	for _, u := range settings.Sites {
		site, ok := m.sites[u]
		if !ok {
			site = SiteStatus{URL: u}
		}
		s.Sites = append(s.Sites, site)
	}
	return s, nil
}

// Report raises an alert when a condition of another part of the dashboard turns bad, and ends it when it is good again.
func (m *Monitor) Report(key string, isBad bool, message string) { m.check(key, isBad, 0, message) }

func (m *Monitor) check(key string, bad bool, hold time.Duration, message string) {
	kind, icon := store.Alert, "🔴"
	what, text := m.alerts.check(key, bad, hold, message, time.Now())
	switch what {
	case unchanged:
		return
	case recovered:
		kind, icon = store.Recovery, "🟢"
	}
	m.Event(kind, text, what == recovered)
	go func() {
		err := m.SendTelegram(context.Background(), fmt.Sprintf("%s [%s] %s", icon, m.name, text))
		if err != nil && !errors.Is(err, errTelegramUnset) {
			m.Event(store.Alert, "Could not send the alert: "+err.Error(), false)
		}
	}()
}

func (m *Monitor) poll(context.Context) {
	defer m.publish()
	metrics, err := m.machine.Metrics()
	m.mu.Lock()
	m.metrics, m.metricsErr = &metrics, err
	if err != nil {
		m.metrics = nil
	} else {
		m.samples = append(m.samples, metrics)
	}
	m.mu.Unlock()
	if err != nil {
		return
	}
	m.windows.SetGuest(host.Guest{CPU: metrics.CPU, MemUsed: metrics.MemUsed, MemTotal: metrics.MemTotal, DiskUsed: metrics.DiskUsed, DiskTotal: metrics.DiskTotal, UptimeSec: metrics.UptimeSec})
	s, err := m.store.Settings()
	if err != nil {
		log.Printf("Could not read the settings: %v", err)
		return
	}
	hold := time.Duration(s.SustainMinutes) * time.Minute
	m.check("cpu", metrics.CPU >= float64(s.CPUPercent), hold, fmt.Sprintf("VPS CPU above %d%%", s.CPUPercent))
	m.check("mem", metrics.MemPercent() >= float64(s.MemPercent), hold, fmt.Sprintf("VPS RAM above %d%%", s.MemPercent))
	m.check("disk", metrics.DiskPercent() >= float64(s.DiskPercent), time.Minute, fmt.Sprintf("VPS disk above %d%%", s.DiskPercent))
}

func (m *Monitor) persist(context.Context) {
	m.mu.Lock()
	samples := m.samples
	m.samples = nil
	m.mu.Unlock()
	if len(samples) == 0 {
		return
	}
	average := func(value func(system.Metrics) float64) *float64 {
		sum := 0.0
		for _, s := range samples {
			sum += value(s)
		}
		sum /= float64(len(samples))
		return &sum
	}
	err := m.store.AddMetrics(store.Point{
		TS:  time.Now().UnixMilli(),
		CPU: average(func(s system.Metrics) float64 { return s.CPU }),
		Mem: average(system.Metrics.MemPercent), Disk: average(system.Metrics.DiskPercent),
		RX: average(func(s system.Metrics) float64 { return s.RX }), TX: average(func(s system.Metrics) float64 { return s.TX }),
	})
	if err != nil {
		log.Printf("Could not save the figures: %v", err)
	}
}

func (m *Monitor) prune(context.Context) {
	if err := m.store.Prune(time.Now()); err != nil {
		log.Printf("Could not delete old data: %v", err)
	}
}

// ExpectContainer tells the monitor that a stop was requested, so it is not reported as a crash.
func (m *Monitor) ExpectContainer(name string, down bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if down {
		m.expectedDown[name] = time.Time{}
	} else {
		delete(m.expectedDown, name)
	}
}

// ContainerStopped follows a stop that worked. Somebody may start the container again before the next look at it, and
// then a later crash has to be reported.
func (m *Monitor) ContainerStopped(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.expectedDown[name]; ok {
		m.expectedDown[name] = time.Now()
	}
}

func (m *Monitor) checkContainers(ctx context.Context) {
	asked := time.Now()
	list, err := m.machine.Containers(ctx, false)
	if err != nil {
		return // Docker may simply not be installed; the Docker page shows the reason.
	}
	type finding struct {
		name    string
		bad     bool
		message string
	}
	var findings []finding
	present := map[string]bool{}
	m.mu.Lock()
	for _, c := range list {
		present[c.Name] = true
		running := c.State == "running"
		stopped, expected := m.expectedDown[c.Name]
		switch {
		case running:
			m.wasRunning[c.Name] = true
			if !stopped.IsZero() && asked.After(stopped) { // started again
				delete(m.expectedDown, c.Name)
			}
		case expected && stopped.IsZero():
			m.expectedDown[c.Name] = asked
		}
		f := finding{name: c.Name, message: "Container " + c.Name + " stopped"}
		if running && strings.Contains(c.Status, "(unhealthy)") {
			f.bad, f.message = true, "Container "+c.Name+" is unhealthy"
		} else if !running {
			f.bad = m.wasRunning[c.Name] && !expected
		}
		findings = append(findings, f)
	}
	for name := range m.wasRunning {
		if !present[name] {
			delete(m.wasRunning, name)
			delete(m.expectedDown, name)
		}
	}
	m.mu.Unlock()
	for _, f := range findings {
		m.check("container:"+f.name, f.bad, containersEvery-time.Second, f.message)
	}
	m.alerts.retain("container:", present)
}

func (m *Monitor) CheckSites(ctx context.Context) {
	settings, err := m.store.Settings()
	if err != nil {
		log.Printf("Could not read the settings: %v", err)
		return
	}
	wanted := map[string]bool{}
	var wg sync.WaitGroup
	for _, u := range settings.Sites {
		wanted[u] = true
		wg.Go(func() {
			site, reason := probe(ctx, u)
			if ctx.Err() != nil {
				return
			}
			m.mu.Lock()
			m.sites[u] = site
			m.mu.Unlock()
			m.check("site:"+u, !*site.OK, sitesEvery-5*time.Second, fmt.Sprintf("%s not reachable (%s)", u, reason))
		})
	}
	wg.Wait()
	m.mu.Lock()
	for u := range m.sites {
		if !wanted[u] {
			delete(m.sites, u)
		}
	}
	m.mu.Unlock()
	m.alerts.retain("site:", wanted)
	m.publish()
}

func probe(ctx context.Context, address string) (site SiteStatus, reason string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	start := time.Now()
	checked, ok := start.UnixMilli(), false
	site = SiteStatus{URL: address, OK: &ok, CheckedAt: &checked}
	fail := func(err error) (SiteStatus, string) {
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			err = wrapped.Err // the URL is already shown next to the reason
		}
		text := err.Error()
		site.Error = &text
		return site, text
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fail(err)
	}
	req.Header.Set("User-Agent", "uptime-check")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fail(err)
	}
	res.Body.Close()
	latency := time.Since(start).Milliseconds()
	ok = res.StatusCode < 400
	site.Status, site.LatencyMS = &res.StatusCode, &latency
	return site, fmt.Sprint(res.StatusCode)
}
