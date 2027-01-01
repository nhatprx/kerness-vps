package functions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"vps-control/internal/project"
)

// prepare has the machine of a person running with all that is stored for it. A machine that is new, or that has lost
// something, gets that again through new deployments.
func (m *Manager) prepare(ctx context.Context, id string, log io.Writer) error {
	p := m.person(id)
	release, err := p.machine.take(ctx)
	if err != nil {
		return err
	}
	defer release()
	return m.makeReady(ctx, id, p, log)
}

// makeReady needs the lock of the machine.
func (m *Manager) makeReady(ctx context.Context, id string, p *person, log io.Writer) error {
	limits, err := m.limits(id)
	if err != nil {
		return err
	}
	isNew, err := m.machine.EnsureFunctions(ctx, id, limits.Limits, log)
	if isNew || err != nil {
		m.forget(p)
	}
	if err != nil {
		return err
	}
	m.mu.Lock()
	isReady := p.isReady
	m.mu.Unlock()
	if isReady {
		return nil
	}
	s := steps{m.machine, id, log}
	if err := s.setUp(ctx); err != nil {
		return fmt.Errorf("Could not prepare the machine for functions: %w", err)
	}
	there, err := s.state(ctx)
	if err != nil {
		return err
	}
	for name := range there {
		if f, err := m.get(name); (err != nil || f.Person != id) && checkName(name) == nil {
			if _, err := s.run(ctx, quickly, nil, "remove", name); err != nil {
				return err
			}
		}
	}
	for _, f := range m.all(id) {
		if f.Last == 0 || !isNew && there[f.Name] == f.Live {
			continue
		}
		err := m.change(f.Name, func(f *function) error {
			if isNew {
				for i := range f.Deployments {
					f.Deployments[i].Kept, f.Deployments[i].From = false, 0
				}
			}
			if f.Live == 0 || f.newest().goesOn() {
				return nil
			}
			f.add(Deployment{})
			return nil
		})
		if err != nil && !errors.Is(err, errMissing) {
			return err
		}
	}
	m.mu.Lock()
	p.doors = nil // what the machine has is not known after a restart
	m.mu.Unlock()
	if err := m.openDoors(ctx, id, ""); err != nil {
		return err
	}
	m.mu.Lock()
	p.isReady = true
	m.mu.Unlock()
	return nil
}

// openDoors opens the doors of a person that are needed, and closes all others, also that of without. It needs the lock of
// the machine.
func (m *Manager) openDoors(ctx context.Context, id, without string) error {
	m.mu.Lock()
	p := m.of(id)
	doors := []project.Door{}
	for _, f := range m.functions {
		isSeen := slices.Contains(p.seen, f.Name)
		if f.Person == id && f.Live > 0 && f.Name != without && (f.IsOpen || isSeen) {
			doors = append(doors, project.Door{Name: f.Name, IsOpen: f.IsOpen, IsSeen: isSeen})
		}
	}
	isSame := p.doors != nil && slices.Equal(p.doors, doors)
	m.mu.Unlock()
	if isSame {
		return nil
	}
	if err := m.machine.SetFunctionDoors(ctx, id, doors); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p.doors = doors
	return nil
}

// refreshDoors is openDoors for a machine that may not be ready. Then that comes first.
func (m *Manager) refreshDoors(ctx context.Context, id string) {
	p := m.person(id)
	release, err := p.machine.take(ctx)
	if err != nil {
		return
	}
	defer release()
	if err := m.openDoors(ctx, id, ""); err != nil {
		m.forget(p) // keep tries it again
	}
}

// SetPorts opens the way from the VPS to a function for its visitors when ports has project.FunctionPort, and closes it
// otherwise. So domains can treat a function like a project.
func (m *Manager) SetPorts(ctx context.Context, name string, ports []int) error {
	isOpen := slices.Contains(ports, project.FunctionPort)
	f, err := m.get(name)
	if err != nil {
		return project.ErrMissing // which domains know
	}
	if f.IsOpen != isOpen {
		if err := m.change(name, func(f *function) error { f.IsOpen = isOpen; return nil }); err != nil {
			return err
		}
	}
	return m.useDoors(ctx, f)
}

// OpenView lets the dashboard, and nobody else, reach a function, at project.ViewSocket(name, project.FunctionPort).
func (m *Manager) OpenView(ctx context.Context, name string) error {
	f, err := m.get(name)
	if err != nil {
		return err
	}
	if f.Live == 0 {
		return errNotLive
	}
	m.mu.Lock()
	p := m.of(f.Person)
	if !slices.Contains(p.seen, name) { // nobody needs so many at once, and the page opens them again
		p.seen = append([]string{name}, p.seen[:min(len(p.seen), maxSeen-1)]...)
	}
	m.mu.Unlock()
	return m.useDoors(ctx, f)
}

func (m *Manager) useDoors(ctx context.Context, f function) error {
	if f.Live == 0 {
		return nil // with its first deployment
	}
	p := m.person(f.Person)
	release, err := p.machine.take(ctx)
	if err != nil {
		return err
	}
	defer release()
	m.mu.Lock()
	isReady := p.isReady
	m.mu.Unlock()
	if !isReady {
		return m.makeReady(ctx, f.Person, p, io.Discard)
	}
	return m.openDoors(ctx, f.Person, "")
}

// Fit gives the machine of a person the limits of now. Without a machine there is nothing to do.
func (m *Manager) Fit(ctx context.Context, id string) error {
	if !m.hasMachine(id) {
		return nil
	}
	return m.prepare(ctx, id, io.Discard)
}

func (m *Manager) hasMachine(id string) bool {
	return slices.ContainsFunc(m.all(id), func(f function) bool { return f.Person == id && f.Live > 0 })
}

// keep has all machines running, also after something else has stopped one. Those of nobody go once at the start.
func (m *Manager) keep(ctx context.Context) {
	m.leftovers()
	isTidy := false
	m.every(ctx, checkEvery, func(ctx context.Context) {
		if !isTidy {
			isTidy = m.tidy(ctx) == nil
		}
		people := map[string]bool{}
		for _, f := range m.all("") {
			people[f.Person] = people[f.Person] || f.Live > 0
		}
		for id, hasLive := range people {
			if hasLive && ctx.Err() == nil {
				m.keepOne(ctx, id)
			}
		}
	})
}

func (m *Manager) keepOne(ctx context.Context, id string) {
	p := m.person(id)
	select {
	case p.machine <- struct{}{}:
		defer func() { <-p.machine }()
	default:
		return // something goes on with it
	}
	m.mu.Lock()
	isLeaving := p.leaving != ""
	m.mu.Unlock()
	if isLeaving {
		return
	}
	err := m.makeReady(ctx, id, p, io.Discard)
	if ctx.Err() != nil {
		return
	}
	names := m.all(id)
	if len(names) == 0 {
		return
	}
	if err != nil {
		if p.failures++; p.failures == toleratedFailures {
			m.notice(names[0].Name, fmt.Sprintf("The functions do not run: %v", err), false)
		}
		return
	}
	if p.failures >= toleratedFailures {
		m.notice(names[0].Name, "The functions run again", true)
	}
	p.failures = 0
}

// tidy deletes the machines of people who have no functions.
func (m *Manager) tidy(ctx context.Context) error {
	people, err := m.machine.PeopleWithFunctions(ctx)
	if err != nil {
		return err
	}
	for _, id := range people {
		release, e := m.person(id).machine.take(ctx)
		if e != nil {
			return e
		}
		if m.Count(id) == 0 {
			err = errors.Join(err, m.machine.DeleteFunctions(ctx, id))
		}
		release()
	}
	return err
}
