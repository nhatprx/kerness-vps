package functions

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"vps-control/internal/buildlog"
	"vps-control/internal/deploykey"
	"vps-control/internal/github"
	"vps-control/internal/project"
)

const (
	lookEvery  = 5 * time.Second
	checkEvery = time.Minute
	// After failures the pause doubles, up to 32 minutes.
	maxDoublings = 5
	// A short interruption is not worth a message.
	toleratedFailures = 5
	maxCodeSize       = 300 << 20 // of one version, with what it needs
	maxFetches        = 2         // at a time for all people: each needs space on the disk of the VPS
	leastFree         = 2 << 30   // on that disk, or nothing is fetched. All that maxFetches can take fits twice
)

// Run deploys, looks for new commits, keeps the machines running and starts the schedules, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	_ = m.machine.CleanFunctionBuilds(ctx) // before the first build, and what stays behind goes the next time
	var all sync.WaitGroup
	defer all.Wait()
	all.Go(func() { m.every(ctx, lookEvery, m.lookAtAll) })
	all.Go(func() { m.keep(ctx) })
	all.Go(func() { m.loop().Start(ctx) })
	for ctx.Err() == nil {
		for _, id := range m.waiting() {
			all.Go(func() {
				for m.deployNext(ctx, id) {
				}
			})
		}
		select {
		case <-ctx.Done():
		case <-m.wake:
		}
	}
}

func (m *Manager) every(ctx context.Context, pause time.Duration, do func(ctx context.Context)) {
	tick := time.NewTicker(pause)
	defer tick.Stop()
	for {
		do(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// waiting returns the people for whom something has to be deployed, and for whom nothing goes on yet. Each gets a worker.
func (m *Manager) waiting() (people []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.functions {
		if p := m.of(f.Person); f.newest().State == Waiting && !p.isWorking {
			p.isWorking = true
			people = append(people, f.Person)
		}
	}
	return people
}

// deployNext deploys what has waited longest for a person. It returns false when nothing waits.
func (m *Manager) deployNext(ctx context.Context, id string) bool {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	m.mu.Lock()
	p := m.of(id)
	var next *function
	for i := range m.functions {
		f := &m.functions[i]
		if f.Person == id && f.newest().State == Waiting && f.Name != p.leaving && (next == nil || f.newest().At < next.newest().At) {
			next = f
		}
	}
	if next == nil || ctx.Err() != nil {
		p.isWorking = false
		m.mu.Unlock()
		return false
	}
	name, number := next.Name, next.newest().Number
	now := &working{name, stop, make(chan struct{})}
	p.now = now
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		p.now = nil
		m.mu.Unlock()
		close(now.done)
	}()

	start := time.Now()
	err := m.change(name, func(f *function) error {
		if f.newest().Number != number {
			return errMissing
		}
		d := f.deployment(number)
		d.State, d.StartedAt = Building, start.UnixMilli()
		return nil
	})
	if errors.Is(err, errMissing) {
		return true
	}
	if err != nil {
		m.notice(name, fmt.Sprintf("Function %s: could not start a deployment: %v", name, err), false)
		select { // the database does not work, so do not try this in a tight loop
		case <-ctx.Done():
		case <-time.After(checkEvery):
		}
		return true
	}
	err = m.deploy(ctx, id, name, number)
	if ctx.Err() != nil { // the dashboard stops, or the function is being deleted
		return true
	}
	m.finish(ctx, name, number, time.Since(start), err)
	return true
}

func (m *Manager) deploy(ctx context.Context, id, name string, number int) error {
	f, err := m.get(name)
	if err != nil {
		return err
	}
	log, err := buildlog.Create(m.logFile(name, number), f.Env)
	if err != nil {
		return err
	}
	defer log.Close()
	err = m.prepare(ctx, id, log)
	if err == nil {
		err = m.bring(ctx, name, number, log)
	}
	if err != nil {
		fmt.Fprintf(log, "\nFailed: %v\n", err)
		return err
	}
	fmt.Fprintln(log, "\nDone")
	return nil
}

// bring does all in the machine, which is ready for it.
func (m *Manager) bring(ctx context.Context, name string, number int, log *buildlog.Log) error {
	f, err := m.get(name) // again, because a new machine has changed what there is to do
	if err != nil {
		return err
	}
	log.Hide(f.Env) // the variables can also have changed meanwhile, as making a machine takes minutes
	s := steps{m.machine, f.Person, log}
	d := *f.deployment(number)
	if d.From > 0 {
		fmt.Fprintf(log, "Taking the code of deployment %d\n", d.From)
		_, err = s.run(ctx, codeWithin, nil, "again", name, strconv.Itoa(d.From), strconv.Itoa(number))
	} else {
		d.Runtime, d.Entry = f.Runtime, f.Entry
		err = m.build(ctx, f, &d, log)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(log, "\nStarting it once, to see whether it works")
	if _, err := s.run(ctx, checkWithin, strings.NewReader(envFile(f.Env)), "check", f.words(d)...); err != nil {
		return err
	}
	if _, err := s.run(ctx, quickly, nil, "live", f.words(d)...); err != nil {
		return err
	}
	// Saved here and not in finish, so that what runs and what is stored differ for as short as possible.
	return m.change(name, func(f *function) error {
		to := f.deployment(number)
		to.Runtime, to.Entry, to.Kept = d.Runtime, d.Entry, true
		f.Live = number
		return nil
	})
}

// build brings new code into the machine, with all that it needs. It notes in d what it is.
func (m *Manager) build(ctx context.Context, f function, d *Deployment, log io.Writer) error {
	number := strconv.Itoa(d.Number)
	receive := func(code io.Reader) error {
		in := &limited{from: code, left: maxCodeSize}
		_, err := steps{m.machine, f.Person, log}.run(ctx, codeWithin, in, "code", f.Name, number)
		if in.left < 0 {
			return fmt.Errorf("The code is too large. With all that it needs, it can have at most %d MB", maxCodeSize>>20)
		}
		return err
	}
	if f.Repository == "" {
		code, err := pack(map[string]string{f.Entry: f.Code})
		if err != nil {
			return err
		}
		return receive(code)
	}
	code, err := m.fetch(ctx, f, log)
	if err != nil {
		return err
	}
	defer code.Tar.Close()
	fmt.Fprintf(log, "Commit %.7s: %s\n", code.Commit, code.Message)
	d.Commit, d.Message = code.Commit, code.Message
	err = m.change(f.Name, func(f *function) error {
		to := f.deployment(d.Number)
		to.Commit, to.Message = code.Commit, code.Message
		if f.Seen != "" { // "" asks for another deployment
			f.Seen = code.Commit
		}
		return nil
	})
	if err != nil {
		return err
	}
	needs := "package.json"
	if f.Runtime == Python {
		needs = "requirements.txt"
	}
	hasNeeds, err := has(code.Tar, needs)
	if err != nil {
		return err
	}
	if !hasNeeds {
		return receive(code.Tar)
	}
	return m.machine.Build(ctx, project.Build{Person: f.Person, IsFunction: true, Source: code.Tar, Script: buildScript(f), Output: ".", Log: log, Receive: receive})
}

// fetch gets the code of a function onto the VPS. It must not fill the disk there, which everything else needs too.
func (m *Manager) fetch(ctx context.Context, f function, log io.Writer) (code deploykey.Code, err error) {
	done, err := m.fetches.Take(ctx, f.Person, func() { fmt.Fprintln(log, "Waiting until others have their code") })
	if err != nil {
		return code, err
	}
	defer done()
	if space, err := m.space(m.dir); err == nil && space.Available < leastFree {
		return code, fmt.Errorf("The VPS has less than %d GB of free space, so it gets no code from GitHub. Tell its owner", leastFree>>30)
	}
	fmt.Fprintf(log, "Getting branch %s of %s\n", f.Branch, f.Repository)
	code, err = m.reader(f).Code(ctx, m.private(f.Name), f.Branch, f.Folder)
	if errors.Is(err, deploykey.ErrTooLarge) {
		err = fmt.Errorf("The repository is too large. For a function, it can have at most %d MB", maxCodeSize>>20)
	}
	return code, err
}

// has says whether there is a file of this name at the top, and goes back to the beginning.
func has(file io.ReadSeeker, name string) (bool, error) {
	in, found := tar.NewReader(file), false
	for !found {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return false, err
		}
		found = strings.TrimPrefix(h.Name, "./") == name
	}
	_, err := file.Seek(0, io.SeekStart)
	return found, err
}

// buildScript is what runs in the machine of a build. The variables come last, so that the person has the last word. What is
// only for the build does not go along with the function.
func buildScript(f function) string {
	var b strings.Builder
	b.WriteString("set -e\nexport CI=true NO_COLOR=1 COREPACK_ENABLE_DOWNLOAD_PROMPT=0 YARN_NODE_LINKER=node-modules PIP_DISABLE_PIP_VERSION_CHECK=1 npm_config_update_notifier=false npm_config_fund=false npm_config_audit=false\n")
	for name, value := range f.Env {
		fmt.Fprintf(&b, "export %s='%s'\n", name, strings.ReplaceAll(value, "'", `'\''`))
	}
	b.WriteString("run() { echo; echo \"> $*\"; \"$@\"; }\n")
	if f.Runtime == Python {
		b.WriteString("run python3 -m pip install --no-cache-dir --target .kerness-packages -r requirements.txt\n")
		return b.String()
	}
	b.WriteString(`has_build() { node -e 'process.exit(require("./package.json").scripts?.build ? 0 : 1)'; }
if [ -f pnpm-lock.yaml ]; then
  run pnpm install --frozen-lockfile
  if has_build; then run pnpm run build; fi
  CI=true run pnpm prune --prod
elif [ -f yarn.lock ]; then
  run yarn install
  if has_build; then run yarn run build; fi
elif [ -f package-lock.json ] || [ -f npm-shrinkwrap.json ]; then
  run npm ci
  if has_build; then run npm run build; fi
  run npm prune --omit=dev
else
  run npm install
  if has_build; then run npm run build; fi
  run npm prune --omit=dev
fi
`)
	return b.String()
}

// limited ends with an error after more than left.
type limited struct {
	from io.Reader
	left int64
}

func (l *limited) Read(p []byte) (int, error) {
	n, err := l.from.Read(p)
	if l.left -= int64(n); l.left < 0 {
		return 0, errors.New("too large")
	}
	return n, err
}

// finish says how a deployment ended. If it failed, visitors keep what they have.
func (m *Manager) finish(ctx context.Context, name string, number int, took time.Duration, failed error) {
	var gone []int
	end := func(f *function) error {
		d := f.deployment(number)
		if d.State, d.MS = Ready, took.Milliseconds(); failed != nil {
			d.State, d.Error = Failed, failed.Error()
		}
		gone = f.prune()
		return nil
	}
	if err := m.change(name, end); err != nil {
		if errors.Is(err, errMissing) {
			return
		}
		failed = errors.Join(failed, err)
		m.giveUp(name, number, failed)
	}
	for _, old := range gone {
		_ = os.Remove(m.logFile(name, old))
	}
	if f, err := m.get(name); err == nil && failed == nil {
		s := steps{m.machine, f.Person, io.Discard}
		words := []string{name}
		for _, d := range f.Deployments {
			if d.Kept {
				words = append(words, strconv.Itoa(d.Number))
			}
		}
		_, _ = s.run(ctx, quickly, nil, "prune", words...) // what stays behind goes the next time
		m.refreshDoors(ctx, f.Person)
	}
	if failed != nil {
		m.notice(name, fmt.Sprintf("Function %s: deployment %d failed: %v", name, number, failed), false)
		return
	}
	m.notice(name, fmt.Sprintf("Function %s: deployment %d is live", name, number), true)
}

// giveUp is for a deployment whose end could not be saved. It must not look as if it still went on.
func (m *Manager) giveUp(name string, number int, failed error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.index(name); i >= 0 {
		d := m.functions[i].deployment(number)
		d.State, d.Error = Failed, failed.Error()
		_ = m.store.SetFunctions(m.functions) // if this fails too, it is saved with the next change
	}
}

type repository interface {
	Newest(ctx context.Context, branch string) (string, error)
	Code(ctx context.Context, dir, branch, folder string) (deploykey.Code, error)
}

func (m *Manager) reader(f function) repository {
	if f.Via == github.Via {
		from := m.GitHub.Reader(f.Grant, f.Repository)
		from.MaxMB = maxCodeSize >> 20
		return from
	}
	from := m.repository(f)
	from.MaxMB = maxCodeSize >> 20
	return from
}

// choose returns the grant that a function needs with its new settings, or nil when it does not come through the GitHub App.
func (m *Manager) choose(ctx context.Context, before function, c Config) (*github.Grant, error) {
	if c.Via != github.Via {
		return nil, nil
	}
	old := before.Grant
	if !strings.EqualFold(before.Repository, c.Repository) {
		old = nil
	}
	m.mu.Lock()
	isWorking := m.checks[before.Name].err == nil
	m.mu.Unlock()
	g, err := m.GitHub.Choose(ctx, c.Repository, old, isWorking)
	return &g, err
}

// head returns the newest commit of the branch.
func (m *Manager) head(ctx context.Context, f function) (string, error) {
	commit, err := m.reader(f).Newest(ctx, f.Branch)
	if err == nil && commit == "" {
		return "", project.InputError("The repository " + f.Repository + " has no branch " + f.Branch)
	}
	return commit, err
}

func (m *Manager) checkSoon(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.checks[name]
	c.next = time.Time{}
	m.checks[name] = c
}

func (m *Manager) lookAtAll(ctx context.Context) {
	for _, f := range m.all("") {
		if f.Repository != "" {
			m.look(ctx, f)
		}
	}
}

// look asks GitHub for the newest commit of a function, if it is time to.
func (m *Manager) look(ctx context.Context, f function) {
	m.mu.Lock()
	before := m.checks[f.Name]
	m.mu.Unlock()
	if time.Now().Before(before.next) {
		return
	}
	commit, err := m.head(ctx, f)
	if ctx.Err() != nil {
		return
	}
	after := check{err: err}
	if err != nil {
		after.failures = before.failures + 1
	}
	after.next = time.Now().Add(checkEvery << min(after.failures, maxDoublings))
	m.mu.Lock()
	i := m.index(f.Name)
	if i < 0 || !m.functions[i].isSameCode(f.Config) { // changed meanwhile, so this answer is about something else
		m.mu.Unlock()
		return
	}
	m.checks[f.Name] = after
	m.mu.Unlock()
	switch {
	case after.failures == toleratedFailures:
		m.notice(f.Name, fmt.Sprintf("Function %s: could not look for new commits: %v", f.Name, err), false)
	case err == nil && before.failures >= toleratedFailures:
		m.notice(f.Name, fmt.Sprintf("Function %s: looking for new commits works again", f.Name), true)
	}
	if err == nil {
		if err := m.queue(f.Name, commit, false); err != nil && !errors.Is(err, errMissing) {
			m.notice(f.Name, fmt.Sprintf("Function %s: could not start a deployment: %v", f.Name, err), false)
		}
	}
}

var errSame = errors.New("nothing new")

// queue asks for a deployment of a commit.
func (m *Manager) queue(name, commit string, isForced bool) error {
	err := m.change(name, func(f *function) error {
		if f.Seen == commit && !isForced {
			return errSame
		}
		f.Seen = commit
		f.add(Deployment{Commit: commit})
		return nil
	})
	if errors.Is(err, errSame) {
		return nil
	}
	return err
}

// leftovers deletes what git left behind when the VPS stopped in the middle.
func (m *Manager) leftovers() {
	old, _ := filepath.Glob(filepath.Join(m.dir, "*", deploykey.CodePrefix+"*"))
	for _, path := range slices.Sorted(slices.Values(old)) {
		_ = os.RemoveAll(path)
	}
}
