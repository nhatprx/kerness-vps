package sites

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/buildlog"
	"vps-control/internal/deploykey"
	"vps-control/internal/disk"
	"vps-control/internal/project"
	"vps-control/internal/siteserver"
)

const (
	lookEvery  = 5 * time.Second
	checkEvery = time.Minute
	// After failures the pause doubles, up to 32 minutes.
	maxDoublings = 5
	// A short interruption is not worth a message.
	toleratedFailures = 5
)

// Run looks for new commits and builds them, one after the other, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	go m.build(ctx)
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	for {
		for _, s := range m.List() {
			m.look(ctx, s.Name)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (m *Manager) checkSoon(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.checks[name]
	c.next = time.Time{}
	m.checks[name] = c
}

// look asks GitHub for the newest commit of a site, if it is time to.
func (m *Manager) look(ctx context.Context, name string) {
	m.mu.Lock()
	before := m.checks[name]
	m.mu.Unlock()
	if time.Now().Before(before.next) {
		return
	}
	s, err := m.get(name)
	if err != nil {
		return
	}
	commit, err := m.head(ctx, s)
	if ctx.Err() != nil {
		return
	}
	after := check{err: err}
	if err != nil {
		after.failures = before.failures + 1
	}
	after.next = time.Now().Add(checkEvery << min(after.failures, maxDoublings))
	m.mu.Lock()
	i := m.index(name)
	if i < 0 || m.sites[i].Config != s.Config { // changed meanwhile, so this answer is about something else
		m.mu.Unlock()
		return
	}
	m.checks[name] = after
	m.mu.Unlock()
	switch {
	case after.failures == toleratedFailures:
		m.notice(name, fmt.Sprintf("Static site %s: could not look for new commits: %v", name, err), false)
	case err == nil && before.failures >= toleratedFailures:
		m.notice(name, fmt.Sprintf("Static site %s: looking for new commits works again", name), true)
	}
	if err == nil {
		if err := m.queue(name, commit, false); err != nil && !errors.Is(err, ErrMissing) {
			m.notice(name, fmt.Sprintf("Static site %s: could not start a deployment: %v", name, err), false)
		}
	}
}

func (m *Manager) build(ctx context.Context) {
	_ = m.builder.CleanBuilds(ctx) // tried again before each build
	m.settle()
	for {
		for m.buildNext(ctx) {
		}
		select {
		case <-ctx.Done():
			return
		case <-m.work:
		}
	}
}

// settle ends what a power cut or a restart interrupted, before the first build: visitors get what is stored as live,
// and files that no deployment has go.
func (m *Manager) settle() {
	for _, v := range m.List() {
		var err error
		m.mu.Lock()
		if i := m.index(v.Name); i >= 0 {
			err = m.settleSite(m.sites[i])
		}
		m.mu.Unlock()
		if s, missing := m.get(v.Name); missing == nil {
			err = errors.Join(err, m.measure(s))
		}
		if err != nil {
			m.notice(v.Name, fmt.Sprintf("Static site %s: could not clean up after a restart: %v", v.Name, err), false)
		}
	}
}

func (m *Manager) settleSite(s site) error {
	left, err := filepath.Glob(filepath.Join(m.private(s.Name), deploykey.CodePrefix+"*"))
	entries, err2 := os.ReadDir(m.folder(s.Name))
	err = errors.Join(err, err2)
	for _, e := range entries {
		number, _ := strconv.Atoi(e.Name()) // 0 for an unfinished one
		if d := s.deployment(number); e.IsDir() && (d == nil || !d.Kept) {
			left = append(left, filepath.Join(m.folder(s.Name), e.Name()))
		}
	}
	for _, path := range left {
		err = errors.Join(err, os.RemoveAll(path))
	}
	if s.Live > 0 {
		return errors.Join(err, m.point(s))
	}
	if gone := os.Remove(filepath.Join(m.folder(s.Name), siteserver.LiveFile)); !errors.Is(gone, fs.ErrNotExist) {
		err = errors.Join(err, gone)
	}
	return err
}

// buildNext builds what has waited longest, but see isBefore. It returns false when nothing waits.
func (m *Manager) buildNext(ctx context.Context) bool {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	m.mu.Lock()
	var s site
	var next *Deployment
	for _, one := range m.sites {
		for i, d := range one.Deployments {
			if d.State == Waiting && (next == nil || m.isBefore(one.Name, d, s.Name, *next)) {
				s, next = one.clone(), &one.Deployments[i]
			}
		}
	}
	if next == nil || ctx.Err() != nil {
		m.mu.Unlock()
		return false
	}
	number := next.Number
	done := make(chan struct{})
	m.now = running{s.Name, stop, done}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.now = running{}
		m.hasBuilt(s.Name)
		m.mu.Unlock()
		close(done)
	}()

	err := m.change(s.Name, func(s *site) error {
		d := s.deployment(number)
		d.State, d.StartedAt = Building, time.Now().UnixMilli()
		return nil
	})
	if err != nil {
		if !errors.Is(err, ErrMissing) {
			m.notice(s.Name, fmt.Sprintf("Static site %s: could not start a deployment: %v", s.Name, err), false)
			select { // the database does not work, so do not try this in a tight loop
			case <-ctx.Done():
			case <-time.After(checkEvery):
			}
		}
		return true
	}
	made, err := m.deploy(ctx, s, number)
	if ctx.Err() != nil { // the dashboard stops, or the site was deleted
		return false
	}
	m.finish(s.Name, number, made, err)
	return true
}

// result is what a deployment takes of the disk, and what all of the site may take.
type result struct{ size, room int64 }

// deploy makes the files of a deployment ready to be served.
func (m *Manager) deploy(ctx context.Context, s site, number int) (made result, err error) {
	log, err := buildlog.Create(m.logFile(s.Name, number), s.Env)
	if err != nil {
		return made, err
	}
	defer log.Close()
	target := m.files(s.Name, number)
	unfinished := target + ".new"
	defer os.RemoveAll(unfinished)
	if err := errors.Join(os.RemoveAll(unfinished), os.RemoveAll(target)); err != nil {
		return made, err
	}
	receive := func(tar io.Reader) (err error) {
		if made.room, err = m.room(ctx, s.Name); err != nil { // as late as this, because a build takes long
			return fmt.Errorf("Could not find out how much disk is left for this instance: %w", err)
		}
		if isFull(m.public) {
			return errors.New("The disk of the VPS is nearly full, so nothing new is published")
		}
		made.size, err = unpack(tar, unfinished, made.room, log)
		return err
	}

	fmt.Fprintf(log, "Getting branch %s of %s\n", s.Branch, s.Repository)
	code, err := m.fetch(ctx, s)
	if err == nil {
		defer code.Tar.Close()
		fmt.Fprintf(log, "Commit %.7s: %s\n", code.Commit, code.Message)
		err = m.change(s.Name, func(s *site) error {
			d := s.deployment(number)
			d.Commit, d.Message = code.Commit, code.Message
			if s.Seen != "" { // "" asks for another deployment
				s.Seen = code.Commit
			}
			return nil
		})
	}
	switch {
	case err != nil:
	case s.Command == "":
		err = receive(code.Tar)
	default:
		_ = m.builder.CleanBuilds(ctx)
		err = m.builder.Build(ctx, project.Build{Person: m.ownerOf(s.Name), Source: code.Tar, Script: script(s), Output: s.Output, Log: log, Receive: receive})
	}
	if err == nil {
		if _, missing := os.Stat(unfinished + "/" + siteserver.FilesFolder + "/index.html"); missing != nil {
			err = errors.New("There is no index.html in the output folder, so the site would have no first page")
		}
	}
	if err == nil {
		err = disk.Sync() // or a power cut in the next half minute leaves empty files behind
	}
	if err == nil {
		err = os.Rename(unfinished, target)
	}
	if err != nil {
		fmt.Fprintf(log, "\nFailed: %v\n", err)
		return made, err
	}
	fmt.Fprintln(log, "\nDone")
	return made, nil
}

// script is what runs in the container. The variables come last, so that the owner has the last word.
func script(s site) string {
	var b strings.Builder
	b.WriteString("set -e\nexport CI=true NO_COLOR=1 COREPACK_ENABLE_DOWNLOAD_PROMPT=0 npm_config_update_notifier=false npm_config_fund=false npm_config_audit=false\n")
	for name, value := range s.Env {
		fmt.Fprintf(&b, "export %s=%s\n", name, quote(value))
	}
	b.WriteString(`run() { echo; echo "> $*"; "$@"; }
if [ -f pnpm-lock.yaml ]; then run pnpm install --frozen-lockfile
elif [ -f yarn.lock ]; then run yarn install
elif [ -f package-lock.json ] || [ -f npm-shrinkwrap.json ]; then run npm ci
elif [ -f package.json ]; then run npm install
fi
`)
	fmt.Fprintf(&b, "echo; echo %s\n%s\n", quote("> "+s.Command), s.Command)
	return b.String()
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// finish makes a deployment live if it worked. If not, visitors keep what they have.
func (m *Manager) finish(name string, number int, made result, failed error) {
	room := int64(noLimit)
	var gone []Deployment
	err := m.change(name, func(s *site) error {
		d := s.deployment(number)
		d.FinishedAt = time.Now().UnixMilli()
		if failed != nil {
			d.State, d.Error = Failed, failed.Error()
		} else {
			d.State, d.Kept, d.Size = Ready, true, made.size
			s.Live, room = number, made.room
		}
		gone = s.prune(room)
		return nil
	})
	if errors.Is(err, ErrMissing) {
		return
	}
	failed = errors.Join(failed, err)
	if err != nil {
		m.giveUp(name, number, failed)
		gone = nil
	}
	for _, d := range gone {
		_ = os.RemoveAll(m.files(name, d.Number)) // what stays behind goes with the next start
		if !d.Kept {
			_ = os.Remove(m.logFile(name, d.Number))
		}
	}
	if failed != nil {
		m.notice(name, fmt.Sprintf("Static site %s: deployment %d failed: %v", name, number, failed), false)
		return
	}
	m.notice(name, fmt.Sprintf("Static site %s: deployment %d is live", name, number), true)
}

// giveUp is for a deployment whose end could not be saved. It must not look as if it still went on.
func (m *Manager) giveUp(name string, number int, failed error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(name)
	if i < 0 {
		return
	}
	d := m.sites[i].deployment(number)
	d.State, d.Error, d.FinishedAt = Failed, failed.Error(), time.Now().UnixMilli()
	_ = m.save(m.sites) // if this fails too, it is saved with the next change
	_ = os.RemoveAll(m.files(name, number))
}

// prune forgets old deployments, and more of them when the site takes more than room. It returns those that lose their
// files, and with Kept false also their log.
func (s *site) prune(room int64) (gone []Deployment) {
	kept := 0
	for i := range s.Deployments {
		d := &s.Deployments[i]
		if !d.Kept {
			continue
		}
		if kept++; kept > keptDeployments && d.Number != s.Live {
			gone = append(gone, *d)
			d.Kept = false
		}
	}
	for i := len(s.Deployments) - 1; i >= 0 && room >= 0 && s.used() > room; i-- {
		if d := &s.Deployments[i]; d.Kept && d.Number != s.Live {
			gone = append(gone, *d)
			d.Kept = false
		}
	}
	for i := len(s.Deployments) - 1; i >= keptHistory; i-- {
		if d := s.Deployments[i]; !d.Kept {
			gone = append(gone, d)
			s.Deployments = slices.Delete(s.Deployments, i, i+1)
		}
	}
	return gone
}
