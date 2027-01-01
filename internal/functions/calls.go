package functions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/project"
	"vps-control/internal/schedule"
)

// Answer is what a function says to Try. The body is cut off after 1 MB.
type Answer struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
	MS     int64  `json:"ms"`
}

const maxBody = 1 << 20

var methods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

// Try calls a function as a visitor would, also while it has no address.
func (m *Manager) Try(ctx context.Context, name, method, path, kind, body string) (Answer, error) {
	f, err := m.get(name)
	switch {
	case err != nil:
		return Answer{}, err
	case f.Live == 0:
		return Answer{}, errNotLive
	case !slices.Contains(methods, method):
		return Answer{}, project.InputError("Choose one of the methods " + strings.Join(methods, ", "))
	case !validPath.MatchString(path):
		return Answer{}, errBadPath
	case len(kind) > 200 || strings.ContainsFunc(kind, func(r rune) bool { return r < ' ' || r > '~' }):
		return Answer{}, project.InputError("The type of the body is not valid")
	case len(body) > maxBody:
		return Answer{}, project.InputError("The body can have at most 1 MB")
	}
	done, err := m.ask(f.Person)
	if err != nil {
		return Answer{}, err
	}
	defer done()
	return m.call(ctx, f, "try", method, path, kind, body)
}

// call asks a function and notes how that went.
func (m *Manager) call(ctx context.Context, f function, by, method, path, kind, body string) (a Answer, err error) {
	door := strconv.Itoa(f.Port)
	if by == "schedule" {
		door = by
	}
	// The function gets its whole time, and a moment to start before that.
	within := time.Duration(f.Timeout+15) * time.Second
	run := Run{At: time.Now().UnixMilli(), By: by, Path: path}
	text, err := steps{m.machine, f.Person, io.Discard}.run(ctx, within+15*time.Second, strings.NewReader(body), "call",
		f.Name, method, path, kind, strconv.Itoa(f.Timeout+15), door, strconv.Itoa(maxShown))
	if ctx.Err() != nil {
		return a, context.Cause(ctx)
	}
	if err == nil {
		a, err = readAnswer(text)
	}
	run.Status, run.MS = a.Status, a.MS
	switch {
	case err != nil:
		run.Error, run.MS = err.Error(), time.Now().UnixMilli()-run.At
	case a.Status >= 400:
		run.Error = fmt.Sprintf("The function answered with status %d", a.Status)
	}
	m.note(f.Name, run)
	return a, err
}

func readAnswer(text string) (a Answer, err error) {
	about, body, ok := strings.Cut(text, "\n")
	status, took, _ := strings.Cut(about, " ")
	seconds, err1 := strconv.ParseFloat(took, 64)
	code, err2 := strconv.Atoi(status)
	if !ok || errors.Join(err1, err2) != nil {
		return a, errors.New("The machine for functions gave no answer that makes sense")
	}
	return Answer{code, strings.ToValidUTF8(body, "\uFFFD"), int64(math.Ceil(seconds * 1000))}, nil
}

// note remembers a call for as long as the dashboard runs. A schedule that begins to fail, or works again, gets a message.
func (m *Manager) note(name string, run Run) {
	m.mu.Lock()
	if m.index(name) < 0 {
		m.mu.Unlock()
		return
	}
	runs := append([]Run{run}, m.runs[name]...)
	m.runs[name] = runs[:min(len(runs), keptRuns)]
	before, now := m.isFailing[name], run.Error != ""
	if run.By == "schedule" {
		m.isFailing[name] = now
	}
	m.mu.Unlock()
	switch {
	case run.By != "schedule" || before == now:
	case now:
		m.notice(name, fmt.Sprintf("Function %s: its schedule failed: %s", name, run.Error), false)
	default:
		m.notice(name, fmt.Sprintf("Function %s: its schedule works again", name), true)
	}
}

func (m *Manager) loop() *schedule.Loop {
	return &schedule.Loop{Entries: m.entries, Run: m.runSchedule, Skipped: func(key string) {
		if f, s, err := m.scheduled(key); err == nil {
			m.note(f.Name, Run{At: time.Now().UnixMilli(), By: "schedule", Path: s.Path, Error: "Left out, because the run before had not ended"})
		}
	}}
}

func (m *Manager) entries() (entries []schedule.Entry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.functions {
		if f.Live == 0 || m.of(f.Person).leaving == f.Name {
			continue
		}
		for i, s := range f.Schedules {
			entries = append(entries, schedule.Entry{Key: f.Name + " " + strconv.Itoa(i), Cron: s.Cron, Zone: s.Zone})
		}
	}
	return entries
}

// scheduled finds what a key of entries stands for.
func (m *Manager) scheduled(key string) (f function, s Schedule, err error) {
	name, i, _ := strings.Cut(key, " ")
	at, _ := strconv.Atoi(i)
	if f, err = m.get(name); err != nil {
		return f, s, err
	}
	if at >= len(f.Schedules) {
		return f, s, errMissing
	}
	return f, f.Schedules[at], nil
}

func (m *Manager) runSchedule(ctx context.Context, key string) {
	f, _, err := m.scheduled(key)
	if err != nil {
		return
	}
	// Each call is a program on the VPS, so those of one person take turns when they are many.
	calls := m.person(f.Person).calls
	select {
	case calls <- struct{}{}:
		defer func() { <-calls }()
	case <-ctx.Done():
		return
	}
	f, s, err := m.scheduled(key) // again, because that may have taken a while
	if err == nil {
		_, _ = m.call(ctx, f, "schedule", "POST", s.Path, "", "")
	}
}
