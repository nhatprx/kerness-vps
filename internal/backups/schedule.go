package backups

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"vps-control/internal/project"
)

const (
	lookEvery  = time.Minute
	retryAfter = time.Hour
	// lateAfter is how long after its time a backup may still be missing before that is a problem of its own.
	lateAfter    = 12 * time.Hour
	upkeepEvery  = 7 * 24 * time.Hour
	placeRetry   = 10 * time.Minute
	upkeepWithin = 12 * time.Hour
	// checkedData is how much of the copies is downloaded and compared each time, chosen at random.
	checkedData = "500M"
	// lowSpace is the part of the projects' disk, in percent, that snapshots must leave free. When it is full, every
	// project stops working.
	lowSpace = 10
)

var errLowSpace = fmt.Errorf("Less than %d%% of the disk for instances is free, so no snapshot was taken", lowSpace)

// Run makes backups at their time until ctx ends. What was missed while the VPS was off is done soon after a start.
func (m *Manager) Run(ctx context.Context) {
	m.worker.stop()
	m.clean()
	if !m.IsPaused() {
		// The owner may want to restore something right away. What goes wrong here comes up again in copyRound.
		_ = m.turn.background(ctx, func(ctx context.Context) error { return m.refresh(ctx, false) })
	}
	pause(ctx, m.wait)
	names, err := m.Projects.RemoveUnfinished(ctx)
	for _, name := range names {
		m.Event("Restoring "+name+" was interrupted, and the incomplete instance was removed. Start the restore again", false)
	}
	if err != nil && ctx.Err() == nil {
		m.Event("Could not remove an incomplete instance: "+err.Error(), false)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			m.copyRound(ctx)
			pause(ctx, lookEvery)
		}
	}()
	// Apart from the copies, which can take days the first time.
	for ctx.Err() == nil {
		m.snapshotRound(ctx)
		pause(ctx, lookEvery)
	}
	<-done
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// RunNow makes everything due.
func (m *Manager) RunNow() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked, m.retryAt = time.Now(), time.Time{}
}

// due is the moment since which there should be a new backup.
func (m *Manager) due(now time.Time) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	at := m.settings.scheduled(now)
	if m.asked.After(at) {
		at = m.asked
	}
	return at
}

// layer is one of the two kinds of backups. Its text is part of the keys of alerts.
type layer string

const (
	ofSnapshots layer = "snapshot"
	ofCopies    layer = "copy"
)

func (l layer) records(r *results) map[string]record {
	if l == ofSnapshots {
		return r.Snapshots
	}
	return r.Copies
}

// alertKey has the tag of the subject and not its name, because a folder and a project may have the same one.
type alertKey struct {
	about   string // backup or backup late
	of      layer
	subject string
}

func (m *Manager) alert(key alertKey, isBad bool, message string) {
	m.mu.Lock()
	if isBad {
		m.raised[key] = true
	} else {
		delete(m.raised, key)
	}
	m.mu.Unlock()
	m.Alert(key.about+":"+string(key.of)+" "+key.subject, isBad, message)
}

// endAlerts is for what is not backed up any more, because nothing else would end them.
func (m *Manager) endAlerts(isOver func(alertKey) bool) {
	m.mu.Lock()
	var over []alertKey
	for key := range m.raised {
		if isOver(key) {
			over = append(over, key)
		}
	}
	m.mu.Unlock()
	for _, key := range over {
		m.alert(key, false, "")
	}
}

func (r record) isDue(at, now time.Time) bool {
	return r.OK < at.UnixMilli() && (r.Tried < at.UnixMilli() || now.Sub(time.UnixMilli(r.Tried)) >= retryAfter)
}

// note keeps how a backup went, and raises or ends the alert about it. what is a whole phrase, such as "The snapshot of shop".
func (m *Manager) note(of layer, subject, what string, start time.Time, err error) {
	m.mu.Lock()
	r := of.records(&m.results)[subject]
	if err == nil {
		// What was asked for in the meantime is not in it.
		r = record{OK: start.UnixMilli(), Tried: start.UnixMilli()}
	} else {
		r.Tried, r.Error = time.Now().UnixMilli(), err.Error()
	}
	of.records(&m.results)[subject] = r
	saved := m.Store.SetBackupResults(m.results)
	m.mu.Unlock()
	if saved != nil {
		err = errors.Join(err, saved)
	}
	message := what + " failed"
	if err != nil {
		message += ": " + err.Error()
	}
	m.alert(alertKey{"backup", of, subject}, err != nil, message)
}

// late raises an alert when a backup is missing without having failed, for example because a project is always busy.
// Only a backup ends it, and not that the next one becomes due.
func (m *Manager) late(of layer, s subject, at, now time.Time) {
	m.mu.Lock()
	r := of.records(&m.results)[s.tag]
	before := m.settings.scheduled(at.Add(-time.Minute))
	since := m.started
	if of == ofCopies && m.placed.After(since) {
		since = m.placed
	}
	m.mu.Unlock()
	if r.Error != "" {
		return // has an alert already
	}
	if r.OK < before.UnixMilli() && !s.createdAt.After(before) {
		at = before
	}
	if at.After(since) {
		since = at
	}
	isLate := r.OK < at.UnixMilli() && now.Sub(since) > lateAfter
	m.alert(alertKey{"backup late", of, s.tag}, isLate, s.what+" is late. It was due on "+at.Format("2 Jan at 15:04 MST"))
}

func (m *Manager) snapshotRound(ctx context.Context) {
	if m.IsPaused() {
		return
	}
	now := time.Now()
	at := m.due(now)
	free, total, err := m.Projects.Space(ctx)
	var projects []project.Snapshots
	if err == nil {
		projects, err = m.Projects.Snapshots(ctx)
	}
	if ctx.Err() != nil {
		return
	}
	message := "Backups cannot reach the instances"
	if err != nil {
		message += ": " + err.Error()
	}
	m.Alert("backup:projects", err != nil, message)
	isLow := err == nil && total > 0 && free < total/100*lowSpace
	if err == nil {
		m.Alert("backup:space", isLow, fmt.Sprintf("Less than %d%% of the disk for instances is free. When it is full, all instances stop working. The oldest automatic snapshots are deleted first", lowSpace))
	}
	days := m.current().SnapshotDays
	for _, p := range projects {
		if m.IsPaused() {
			return
		}
		s := subject{tag: projectTag + p.Project, what: "The snapshot of " + p.Project, createdAt: p.CreatedAt}
		if !p.CreatedAt.After(at) {
			if m.record(ofSnapshots, s.tag).isDue(at, now) {
				taken := errLowSpace
				if !isLow {
					taken = m.Projects.TakeSnapshot(ctx, p.Project, true)
				}
				if !errors.Is(taken, project.ErrBusy) && !errors.Is(taken, project.ErrMissing) && ctx.Err() == nil {
					m.note(ofSnapshots, s.tag, s.what, now, taken)
				}
			}
			m.late(ofSnapshots, s, at, now)
		}
		for _, s := range expired(p.List, now.AddDate(0, 0, -days)) {
			_ = m.Projects.DeleteSnapshot(ctx, p.Project, s.Name) // tried again in a minute
		}
	}
	if isLow {
		m.makeSpace(ctx, projects)
	}

	own := folderTag + dashboardFolder
	if m.record(ofSnapshots, own).isDue(at, now) {
		m.note(ofSnapshots, own, "The snapshot of the dashboard settings", now, m.takeOwnSnapshot())
	}
	for _, s := range expired(m.ownSnapshots(), now.AddDate(0, 0, -days)) {
		_ = m.deleteOwnSnapshot(s.Name)
	}
	if projects != nil {
		m.forgetMissing(projects)
	}
}

func (m *Manager) record(of layer, subject string) record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return of.records(&m.results)[subject]
}

// expired are the automatic snapshots from before a moment. The last one always stays: old is better than none.
func expired(list []project.Snapshot, before time.Time) []project.Snapshot {
	var old []project.Snapshot
	var last *project.Snapshot
	for _, s := range list {
		if !s.Automatic {
			continue
		}
		if last != nil && last.CreatedAt < before.UnixMilli() {
			old = append(old, *last)
		}
		last = &s
	}
	return old
}

// makeSpace deletes the oldest automatic snapshot of all, but never the last one of a project. One at a time is
// enough, because ZFS needs a moment to free the space.
func (m *Manager) makeSpace(ctx context.Context, projects []project.Snapshots) {
	name, oldest := "", project.Snapshot{}
	for _, p := range projects {
		if old := expired(p.List, time.Now()); len(old) > 0 && (name == "" || old[0].CreatedAt < oldest.CreatedAt) {
			name, oldest = p.Project, old[0]
		}
	}
	if name != "" && m.Projects.DeleteSnapshot(ctx, name, oldest.Name) == nil {
		m.Event("Deleted the oldest automatic snapshot of "+name+", because the disk for instances is almost full", true)
	}
}

// forgetMissing drops the results of deleted projects, so that a new project with the same name starts afresh.
func (m *Manager) forgetMissing(projects []project.Snapshots) {
	exists := map[string]bool{}
	for _, f := range m.Folders {
		exists[folderTag+f.Name] = true
	}
	for _, p := range projects {
		exists[projectTag+p.Project] = true
	}
	m.mu.Lock()
	for _, records := range []map[string]record{m.results.Snapshots, m.results.Copies} {
		for subject := range records {
			if !exists[subject] {
				delete(records, subject)
			}
		}
	}
	m.mu.Unlock()
	m.endAlerts(func(key alertKey) bool { return !exists[key.subject] })
}

// subject is one thing to copy to the place outside.
type subject struct {
	tag, what string
	createdAt time.Time
	copy      func(ctx context.Context, t target) error
}

func (m *Manager) subjects(ctx context.Context) ([]subject, error) {
	projects, err := m.Projects.Snapshots(ctx)
	if err != nil {
		return nil, err
	}
	var all []subject
	for i, f := range m.Folders {
		if !f.InUse() {
			continue
		}
		what := "The outside copy of " + f.Label
		if i == 0 {
			what = "The outside copy of the dashboard settings"
		}
		all = append(all, subject{tag: folderTag + f.Name, what: what, copy: func(ctx context.Context, t target) error {
			return m.copyFolder(ctx, t, f)
		}})
	}
	for _, p := range projects {
		all = append(all, subject{projectTag + p.Project, "The outside copy of " + p.Project, p.CreatedAt, func(ctx context.Context, t target) error {
			return m.copyProject(ctx, t, p.Project)
		}})
	}
	return all, nil
}

// copyRound does not copy while the target is waiting, but it still reads the list of what is there, and says after a
// while that copies are late.
func (m *Manager) copyRound(ctx context.Context) {
	t, err := m.place()
	if err != nil || m.IsPaused() {
		return
	}
	m.mu.Lock()
	isResting, isListed := time.Now().Before(m.retryAt), m.isListed
	isUnfreed := !t.Waiting && m.results.Unfreed && !time.Now().Before(m.freeAt)
	m.mu.Unlock()
	if isResting {
		return
	}
	now := time.Now()
	at := m.due(now)
	all, err := m.subjects(ctx)
	if err != nil {
		return // the snapshots have the alert about this
	}
	isUpkeepDue := !t.Waiting && m.upkeepRecord().OK < now.Add(-upkeepEvery).UnixMilli() && m.upkeepRecord().Tried < now.Add(-retryAfter).UnixMilli()
	var due []subject
	for _, s := range all {
		if !t.Waiting && !s.createdAt.After(at) && m.record(ofCopies, s.tag).isDue(at, now) {
			due = append(due, s)
		}
	}
	if isListed && len(due) == 0 && !isUpkeepDue && !isUnfreed {
		m.lateCopies(all, at, now)
		return
	}
	// One look at the place first. If it cannot be reached, that is one alert and not one for each project.
	err = m.turn.background(ctx, func(ctx context.Context) error { return m.refresh(ctx, false) })
	if errors.Is(err, errInterrupted) || ctx.Err() != nil {
		return
	}
	message := "The place for copies outside the VPS cannot be used"
	if err != nil {
		message += ": " + err.Error()
		m.mu.Lock()
		m.retryAt = time.Now().Add(placeRetry)
		m.mu.Unlock()
	}
	m.Alert("backup:place", err != nil, message)
	if err != nil {
		return
	}
	for _, s := range due {
		if m.IsPaused() {
			return
		}
		start := time.Now()
		err := m.turn.background(ctx, func(ctx context.Context) error {
			defer m.setWorking(nil)
			return s.copy(ctx, t)
		})
		switch {
		case errors.Is(err, errInterrupted) || ctx.Err() != nil:
			return
		case errors.Is(err, project.ErrBusy) || errors.Is(err, project.ErrMissing) || errors.Is(err, context.Canceled):
			continue // being changed or deleted; it stays due
		}
		m.note(ofCopies, s.tag, s.what, start, err)
		_ = m.turn.background(ctx, func(ctx context.Context) error { return m.refresh(ctx, false) })
	}
	if isUnfreed {
		m.free(ctx, t)
	}
	if isUpkeepDue {
		m.upkeep(ctx, t)
	}
	m.lateCopies(all, at, time.Now())
}

func (m *Manager) lateCopies(all []subject, at, now time.Time) {
	for _, s := range all {
		if !s.createdAt.After(at) {
			m.late(ofCopies, s, at, now)
		}
	}
}

func (m *Manager) upkeepRecord() record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.results.Upkeep
}

// free deletes what only the copies needed that the owner has deleted. It deletes no copies.
func (m *Manager) free(ctx context.Context, t target) {
	err := m.turn.background(ctx, func(ctx context.Context) error {
		defer m.setWorking(nil)
		m.setWorking(&Working{What: "Freeing the space of deleted copies"})
		ctx, cancel := context.WithTimeout(ctx, upkeepWithin)
		defer cancel()
		if now := m.current().Target; now == nil || now.repository != t.repository {
			return errInterrupted
		}
		r := m.restic(t.repository)
		if err := r.unlock(ctx, false); err != nil {
			return err
		}
		prune := r
		prune.tries = 20
		// A rule at the place may protect files that are not old enough. They go with other copies later.
		if err := prune.run(ctx, false, nil, "prune"); err != nil && !isProtected(err) {
			return err
		}
		size, err := r.size(ctx)
		if err != nil {
			return err
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.results.Size, m.results.Unfreed = size, false
		return m.Store.SetBackupResults(m.results)
	})
	if errors.Is(err, errInterrupted) || ctx.Err() != nil {
		return
	}
	message := "Could not free the space of deleted copies"
	if err != nil {
		message += ": " + err.Error()
		m.mu.Lock()
		m.freeAt = time.Now().Add(retryAfter)
		m.mu.Unlock()
	}
	m.Alert("backup:free", err != nil, message)
}

// upkeep deletes old copies and checks the rest.
func (m *Manager) upkeep(ctx context.Context, t target) {
	err := m.turn.background(ctx, func(ctx context.Context) error {
		defer m.setWorking(nil)
		m.setWorking(&Working{What: "Checking the outside copies"})
		ctx, cancel := context.WithTimeout(ctx, upkeepWithin)
		defer cancel()
		r := m.restic(t.repository)
		if err := r.unlock(ctx, false); err != nil {
			return err
		}
		forget := r
		forget.tries = 20
		m.mu.Lock()
		days, now := m.settings.CopyDays, m.settings.Target
		m.mu.Unlock()
		if now == nil || now.repository != t.repository || now.Waiting { // the number of days is about another place
			return errInterrupted
		}
		// Counted from the newest copy of each project, so the copies of a deleted project stay.
		// A rule at the place may protect files that are not old enough, such as those of an interrupted copy. They go
		// some other week.
		command := []string{"forget", "--host", host, "--group-by", "host,tags", "--keep-within", strconv.Itoa(days) + "d", "--keep-last", "1", "--prune"}
		if now.KeepAll {
			command = []string{"prune"} // only what no copy needs
		}
		if err := forget.run(ctx, false, nil, command...); err != nil && !isProtected(err) {
			return fmt.Errorf("Could not delete old copies: %w", err)
		}
		if err := r.run(ctx, false, nil, "check", "--read-data-subset", checkedData); err != nil {
			return fmt.Errorf("The copies are damaged or could not be checked: %w", err)
		}
		size, err := r.size(ctx)
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.results.Size = size
		m.mu.Unlock()
		return m.refresh(ctx, false)
	})
	if errors.Is(err, errInterrupted) || ctx.Err() != nil {
		return
	}
	now := time.Now().UnixMilli()
	m.mu.Lock()
	m.results.Upkeep.Tried, m.results.Upkeep.Error = now, ""
	if err == nil {
		m.results.Upkeep.OK = now
	} else {
		m.results.Upkeep.Error = err.Error()
	}
	err = errors.Join(err, m.Store.SetBackupResults(m.results))
	m.mu.Unlock()
	message := "The weekly check of the outside copies failed"
	if err != nil {
		message += ": " + err.Error()
	}
	m.Alert("backup:upkeep", err != nil, message)
}
