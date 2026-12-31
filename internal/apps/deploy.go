package apps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/buildlog"
	"vps-control/internal/deploykey"
)

const (
	lookEvery  = 5 * time.Second
	checkEvery = time.Minute
	// After failures the pause doubles, up to 32 minutes.
	maxDoublings = 5
	// A short interruption is not worth a message.
	toleratedFailures = 5
	maxLooks          = 4 // at a time, so that one slow repository does not hold up the others
	maxFetches        = 2 // at a time: each needs space on the disk of the VPS
)

// Run looks for new commits, and works for each project on one thing at a time, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	looks, fetches := make(chan struct{}, maxLooks), make(chan struct{}, maxFetches)
	for _, left := range m.leftovers() {
		_ = os.RemoveAll(left)
	}
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	for {
		for _, name := range m.names() {
			m.lookLater(ctx, name, looks)
			m.work(ctx, name, fetches)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-m.wake:
		}
	}
}

func (m *Manager) names() (names []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.apps {
		names = append(names, a.Project)
	}
	return names
}

// leftovers are folders of git from before a power cut.
func (m *Manager) leftovers() []string {
	left, _ := filepath.Glob(filepath.Join(m.dir, "*", deploykey.CodePrefix+"*"))
	return left
}

func (m *Manager) checkSoon(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.checks[name]
	c.next = time.Time{}
	m.checks[name] = c
	m.hurry()
}

// lookLater looks for a new commit in the background, if it is time to.
func (m *Manager) lookLater(ctx context.Context, name string, places chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, i := m.checks[name], m.index(name)
	if i < 0 || m.apps[i].Repository == "" || !m.apps[i].Follow && !m.apps[i].Ask || c.isLooking || time.Now().Before(c.next) {
		return
	}
	select {
	case places <- struct{}{}:
	default:
		return // the next round is soon
	}
	c.isLooking = true
	m.checks[name] = c
	go func() {
		defer func() { <-places }()
		m.look(ctx, name)
	}()
}

// look asks GitHub for the newest commits of an app.
func (m *Manager) look(ctx context.Context, name string) {
	a, _ := m.get(name)
	commits := ""
	err := m.mustRun(ctx, name)
	isOff := errors.Is(err, errStopped)
	if err == nil {
		commits, err = m.heads(ctx, name, a.Config)
	}
	m.mu.Lock()
	before := m.checks[name]
	i := m.index(name)
	if i < 0 || !m.apps[i].Config.equal(a.Config) || ctx.Err() != nil { // changed meanwhile, so this answer is about something else
		if before.isLooking = false; i >= 0 {
			m.checks[name] = before
		} else {
			delete(m.checks, name)
		}
		m.mu.Unlock()
		return
	}
	after := check{err: err}
	if err != nil && !isOff { // one that is off is no failure, and goes on soon after its start
		after.failures = before.failures + 1
	}
	after.next = time.Now().Add(checkEvery << min(after.failures, maxDoublings))
	m.checks[name] = after
	m.mu.Unlock()
	switch {
	case after.failures == toleratedFailures:
		m.notice(fmt.Sprintf("Project %s: could not look for new commits: %v", name, err), false)
	case err == nil && before.failures >= toleratedFailures:
		m.notice(fmt.Sprintf("Project %s: looking for new commits works again", name), true)
	}
	if err == nil {
		if err := m.queue(name, commits, false); err != nil && !errors.Is(err, errNoApp) {
			m.notice(fmt.Sprintf(cannotContinue, name, err), false)
		}
	}
}

// work begins what waits for a project, unless something goes on with it already. Databases come first, because the app
// may need them.
func (m *Manager) work(ctx context.Context, name string, fetches chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(name)
	if _, isWorking := m.working[name]; isWorking || i < 0 || ctx.Err() != nil {
		return
	}
	a := m.apps[i].clone()
	var do func(context.Context)
	if j := slices.IndexFunc(a.Databases, func(d database) bool { return d.State == Making || d.State == Deleting }); j >= 0 {
		do = func(ctx context.Context) { m.workOn(ctx, a, a.Databases[j]) }
	} else {
		for _, d := range slices.Backward(a.Deployments) {
			if d.State == Waiting {
				do = func(ctx context.Context) { m.deploy(ctx, a, d, fetches) }
				break
			}
		}
	}
	if do == nil {
		return
	}
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	m.working[name] = working{stop, done}
	go func() {
		defer m.hurry() // there may be more
		defer close(done)
		defer func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			delete(m.working, name)
		}()
		defer stop()
		if err := m.mustRun(ctx, name); err != nil { // off, or still coming back from a backup
			select {
			case <-ctx.Done():
			case <-time.After(lookEvery):
			}
			return
		}
		do(ctx)
	}()
}

// pause keeps a database that does not work from being tried in a tight loop.
func (m *Manager) pause(ctx context.Context, name string, err error) {
	if errors.Is(err, errNoApp) {
		return
	}
	m.notice(fmt.Sprintf(cannotContinue, name, err), false)
	select {
	case <-ctx.Done():
	case <-time.After(checkEvery):
	}
}

func (m *Manager) deploy(ctx context.Context, a app, d Deployment, fetches chan struct{}) {
	set := func(edit func(*app, *Deployment)) error {
		return m.change(a.Project, func(a *app) error {
			if now := a.deployment(d.Number); now != nil {
				edit(a, now)
				d = *now
			}
			return nil
		})
	}
	isNew := d.Version == d.Number
	err := set(func(_ *app, d *Deployment) {
		if d.State, d.StartedAt = Starting, time.Now().UnixMilli(); isNew {
			d.State = Building
		}
	})
	if err != nil {
		m.pause(ctx, a.Project, err)
		return
	}
	waited, err := m.bring(ctx, a, &d, set, fetches)
	if ctx.Err() != nil { // the dashboard stops, or the app is gone
		return
	}
	var gone []int
	saved := set(func(a *app, d *Deployment) {
		d.FinishedAt, d.WaitedMS = time.Now().UnixMilli(), waited
		if err != nil {
			d.State, d.Error = Failed, err.Error()
		} else {
			d.State, d.Kept = Ready, isNew
			a.Live = d.Version
		}
		gone = a.prune()
		if a.Stale {
			a.Stale = false
			a.again()
		}
	})
	for _, number := range gone {
		_ = os.Remove(m.logFile(a.Project, number))
	}
	switch {
	case saved != nil:
		m.pause(ctx, a.Project, saved)
	case err != nil:
		m.notice(fmt.Sprintf("Project %s: deployment %d failed: %v", a.Project, d.Number, err), false)
	default:
		m.notice(fmt.Sprintf("Project %s: deployment %d is live", a.Project, d.Number), true)
	}
}

// prune forgets old deployments. It returns those that lose their log.
func (a *app) prune() (gone []int) {
	kept := 0
	for i := range a.Deployments {
		d := &a.Deployments[i]
		if !d.Kept {
			continue
		}
		if kept++; kept > keptVersions && d.Number != a.Live {
			d.Kept = false
		}
	}
	for i := len(a.Deployments) - 1; i >= keptHistory; i-- {
		if d := a.Deployments[i]; !d.Kept && d.State != Waiting {
			gone = append(gone, d.Number)
			a.Deployments = slices.Delete(a.Deployments, i, i+1)
		}
	}
	return gone
}

// builtBefore is the last one before this that got as far as to have the code.
func (a app) builtBefore(number int) *Deployment {
	for i, d := range a.Deployments {
		if d.Number < number && d.Version == d.Number && d.Commits != "" {
			return &a.Deployments[i]
		}
	}
	return nil
}

// needed are the versions whose files stay in the project.
func (a app) needed(now int) (versions []string) {
	versions = append(versions, strconv.Itoa(now))
	for _, d := range a.Deployments {
		if d.Kept {
			versions = append(versions, strconv.Itoa(d.Version))
		}
	}
	return versions
}

// bring does the work of a deployment, and returns how long visitors got no answer.
func (m *Manager) bring(ctx context.Context, a app, d *Deployment, set func(func(*app, *Deployment)) error, fetches chan struct{}) (waited *int64, err error) {
	if err := os.MkdirAll(m.private(a.Project), 0o700); err != nil {
		return nil, err
	}
	log, err := buildlog.Create(m.logFile(a.Project, d.Number), a.secrets())
	if err != nil {
		return nil, err
	}
	defer log.Close()
	defer func() {
		if err != nil {
			fmt.Fprintf(log, "\nFailed: %v\n", err)
		} else {
			fmt.Fprintln(log, "\nDone")
		}
	}()
	s := steps{m.machine, a.Project, log}
	if err := s.setUp(ctx); err != nil {
		return nil, err
	}
	before, err := s.running(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err == nil {
			m.tidy(ctx, s, a.Project, d.Version)
		} else if ctx.Err() == nil { // or each failure would leave its files in the project
			m.tidy(ctx, s, a.Project, before.version)
		}
	}()
	env := a.variables()
	if d.Version == d.Number {
		if err := m.build(ctx, s, a, d, env, set, fetches); err != nil {
			return nil, err
		}
		if err := set(func(_ *app, d *Deployment) { d.State = Starting }); err != nil {
			return nil, err
		}
	} else {
		fmt.Fprintf(log, "Starting version %d again\n", d.Version)
	}
	if before.port != a.Port {
		if _, err := s.run(ctx, quickly, nil, "free", strconv.Itoa(a.Port)); err != nil {
			return nil, err
		}
	}
	if d.Kind == Docker {
		waited, err = s.startContainer(ctx, before, d.Version, a.Port, env)
	} else {
		waited, err = s.startCompose(ctx, before, d, a.Port, env)
	}
	return waited, err
}

// tidy is no reason for a failure: the next deployment does it again.
func (m *Manager) tidy(ctx context.Context, s steps, name string, version int) {
	a, _ := m.get(name)
	if old := a.deployment(version); old != nil {
		old.Kept = true
	}
	a.Live = version
	a.prune()
	if _, err := s.run(ctx, stopWithin, nil, "tidy", a.needed(version)...); err != nil {
		fmt.Fprintf(s.log, "Old versions could not be deleted: %v\n", err)
	}
}

// build gets the newest commit and makes its images. Nothing of it changes what visitors see.
func (m *Manager) build(ctx context.Context, s steps, a app, d *Deployment, env map[string]string, set func(func(*app, *Deployment)) error, fetches chan struct{}) error {
	select {
	case fetches <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	kind, err := m.fetch(ctx, s, a, d, set)
	<-fetches
	if err != nil {
		return err
	}
	if err := set(func(_ *app, d *Deployment) { d.Kind, d.Folder = kind, a.Folder }); err != nil {
		return err
	}
	version := strconv.Itoa(d.Version)
	if kind == Docker {
		_, err := s.run(ctx, buildWithin, nil, "image", version, a.Folder)
		return buildFailed(err)
	}
	model, err := s.model(ctx, "build", *d, a.Port, env, true)
	if err != nil {
		return err
	}
	_, err = s.send(ctx, buildWithin, model, "images")
	return buildFailed(err)
}

func buildFailed(err error) error {
	if err != nil && strings.HasPrefix(err.Error(), "The step ") {
		return errors.New("The build failed. See the log")
	}
	return err
}

// fetch brings the code into the project, and finds out how it is built.
func (m *Manager) fetch(ctx context.Context, s steps, a app, d *Deployment, set func(func(*app, *Deployment)) error) (Kind, error) {
	code, err := m.code(ctx, a.Project, a.Config, s.log)
	if err != nil {
		return "", err
	}
	defer code.close()
	err = set(func(now *app, d *Deployment) {
		d.Message = code.message(a.sources(), now.builtBefore(d.Number))
		d.Commit, _, _ = strings.Cut(code.commits, " ")
		d.Commits, now.Seen = code.commits, code.commits
	})
	if err != nil {
		return "", err
	}
	answer, err := s.run(ctx, buildWithin, code.tar, "code", strconv.Itoa(d.Version), a.Folder, string(a.Kind))
	switch kind := Kind(strings.TrimSpace(answer)); {
	case err != nil:
		return "", err
	case kind == Docker || kind == Compose:
		return kind, nil
	}
	return "", errors.New("The project did not say how the app is built")
}

// model asks Compose for its file with everything filled in, and makes ours of it. where is "build" or "run".
func (s steps) model(ctx context.Context, where string, d Deployment, port int, env map[string]string, isBuild bool) (object, error) {
	text, err := s.run(ctx, quickly, strings.NewReader(envFile(env)), "model", where, d.Folder)
	if err != nil {
		if strings.HasPrefix(err.Error(), "The step ") {
			return nil, errors.New("Compose cannot read the Compose file. See the log")
		}
		return nil, err
	}
	return composed(text, d.Version, port, env, isBuild)
}

// startContainer starts a version next to the one that visitors see, and leads them over when it answers. So nobody
// waits. If it does not answer, nothing has changed.
func (s steps) startContainer(ctx context.Context, before running, version, port int, env map[string]string) (*int64, error) {
	next := running{Docker, version, 1, port}
	if before.kind == Docker && before.slot == 1 {
		next.slot = 2
	}
	seconds := strconv.Itoa(int(answerWithin.Seconds()))
	_, err := s.send(ctx, answerWithin+stopWithin, container(version, next.slot, port, env), "start", strconv.Itoa(next.slot), seconds)
	if err == nil {
		err = s.live(ctx, next)
	}
	if err != nil {
		return nil, errors.Join(err, s.stop(ctx, next, 0))
	}
	if before.kind == "" {
		return nil, nil
	}
	if err := s.stop(ctx, before, oldStaysFor); err != nil {
		fmt.Fprintf(s.log, "The version before could not be stopped: %v\n", err)
	}
	return new(int64), nil
}

// startCompose runs a version in the place of the one before, because the containers of a Compose file share their names,
// ports and data. Visitors get no answer until the new ones run. If they never do, the version before comes back.
func (s steps) startCompose(ctx context.Context, before running, d *Deployment, port int, env map[string]string) (*int64, error) {
	next := running{Compose, d.Version, 0, port}
	if _, err := s.run(ctx, quickly, nil, "files", strconv.Itoa(d.Version)); err != nil {
		return nil, err
	}
	seconds := strconv.Itoa(int(answerWithin.Seconds()))
	begin := time.Now()
	model, err := s.model(ctx, "run", *d, port, env, false)
	changed, lost, isUp := time.Now(), "", err == nil
	if err == nil {
		lost, err = s.send(ctx, answerWithin+stopWithin, model, "up", strconv.Itoa(port), seconds)
	}
	if err == nil {
		err = s.live(ctx, next)
	}
	if err == nil {
		if before.kind == Docker {
			if err := s.stop(ctx, before, 0); err != nil {
				fmt.Fprintf(s.log, "The version before could not be stopped: %v\n", err)
			}
		}
		if before.kind == "" {
			return nil, nil
		}
		waited, _ := strconv.ParseInt(strings.TrimSpace(lost), 10, 64)
		return new(min(max(waited, 1), time.Since(begin).Milliseconds())), nil
	}
	if ctx.Err() != nil {
		return nil, err
	}
	fmt.Fprintf(s.log, "\nFailed: %v\n", err)
	switch before.kind {
	case Compose:
		fmt.Fprintf(s.log, "Going back to version %d\n", before.version)
		_, back := s.run(ctx, answerWithin+stopWithin, nil, "back", strconv.Itoa(before.version), strconv.Itoa(before.port), seconds)
		if back != nil {
			err = fmt.Errorf("%w. The version before could not start again either: %w", err, back)
		}
	case Docker:
		err = errors.Join(err, s.stop(ctx, next, 0), s.live(ctx, before))
	default:
		return nil, errors.Join(err, s.stop(ctx, next, 0))
	}
	if !isUp { // only the files had changed
		return nil, err
	}
	return new(time.Since(changed).Milliseconds()), err
}
