package apps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/detect"
	"vps-control/internal/project"
)

const (
	// looksFolder is next to the folders of the projects, none of which can have this name.
	looksFolder   = ".looks"
	lookWithin    = time.Minute
	maxLookMB     = 200 // for each file that git writes
	looksAtOnce   = 2
	looksInAWhile = 30 // of one person
	aWhile        = 10 * time.Minute

	errNoKey      = project.InputError("The VPS can only look into a private repository after its deploy key is at GitHub. Leave the choice to the VPS, or make it yourself")
	errManyLooks  = project.InputError("You have looked into many repositories. Try again in a few minutes")
	errBusyLooks  = project.InputError("The VPS is looking into other repositories. Try again in a moment")
	errLargeLook  = project.InputError("The repository is too large to look into. Choose yourself how it is built")
	errSlowLook   = project.InputError("It took too long to read the repository. Choose yourself how it is built")
	errLookFolder = project.InputError("The repository has no such folder")
)

// looks keeps people from filling the disk and the line of the VPS by looking into repositories.
type looks struct {
	mu   sync.Mutex
	now  map[string]bool        // the people who are looking
	last map[string][]time.Time // by person
}

func (l *looks) begin(person string) (end func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for one, times := range l.last {
		times = slices.DeleteFunc(times, func(t time.Time) bool { return time.Since(t) > aWhile })
		if l.last[one] = times; len(times) == 0 {
			delete(l.last, one)
		}
	}
	switch {
	case len(l.last[person]) >= looksInAWhile:
		return nil, errManyLooks
	case l.now[person] || len(l.now) >= looksAtOnce: // one person with slow repositories must not take all places
		return nil, errBusyLooks
	case l.last == nil:
		l.last, l.now = map[string][]time.Time{}, map[string]bool{}
	}
	l.now[person] = true
	l.last[person] = append(l.last[person], time.Now())
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.now, person)
	}, nil
}

// Detect says how the newest code of a repository can be built. It only reads the code. person is who asks. A private
// repository needs a key, so it has to be one of the app of the project name, on which the person has all rights. Or the
// person has chosen it from the list of theirs at GitHub.
func (m *Manager) Detect(ctx context.Context, person, name string, s Source) (detect.Answer, error) {
	c := Config{Repository: s.Repository, Branch: s.Branch, Private: s.Private, Folder: s.Folder, Via: s.Via, Kind: Automatic, Port: 1}
	if err := c.check(); err != nil {
		return detect.Answer{}, err
	}
	key := ""
	if s.Private && s.Via == "" {
		if key = m.keyFor(name, s); key == "" {
			return detect.Answer{}, errNoKey
		}
	}
	end, err := m.looks.begin(person)
	if err != nil {
		return detect.Answer{}, err
	}
	defer end()
	ctx, cancel := context.WithTimeoutCause(ctx, lookWithin, errSlowLook)
	defer cancel()
	answer, err := m.lookInto(ctx, person, s, key)
	switch {
	case err != nil && errors.Is(context.Cause(ctx), errSlowLook):
		return answer, errSlowLook
	case errors.Is(err, deploykey.ErrTooLarge):
		return answer, errLargeLook
	case errors.Is(err, detect.ErrNoFolder):
		return answer, errLookFolder
	}
	return answer, err
}

func (m *Manager) lookInto(ctx context.Context, person string, s Source, key string) (detect.Answer, error) {
	from, err := m.lookFrom(ctx, person, s, key)
	if err != nil {
		return detect.Answer{}, err
	}
	if _, err := newest(ctx, from, s); err != nil {
		return detect.Answer{}, err
	}
	dir := filepath.Join(m.dir, looksFolder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return detect.Answer{}, err
	}
	code, err := from.Code(ctx, dir, s.Branch, ".")
	if err != nil {
		return detect.Answer{}, err
	}
	defer code.Tar.Close()
	files, err := detect.Read(code.Tar, s.Folder)
	if err != nil {
		return detect.Answer{}, err
	}
	return files.Look().BuildIn(s.Folder), nil
}

// lookFrom is how the code comes to the VPS, with a smaller limit than for a deployment.
func (m *Manager) lookFrom(ctx context.Context, person string, s Source, key string) (repository, error) {
	if s.Via != "" {
		from, err := m.GitHub.Repository(ctx, person, s.Repository)
		from.MaxMB = maxLookMB
		return from, err
	}
	from := m.repository(s, key)
	if git, ok := from.(deploykey.Repository); ok {
		git.MaxMB = maxLookMB
		return git, nil
	}
	return from, nil
}

// keyFor is the key that a project has for a repository, or "".
func (m *Manager) keyFor(name string, s Source) string {
	a, _ := m.get(name)
	files := m.keyFiles(name, a.Config)
	i := slices.IndexFunc(a.sources(), func(one Source) bool { return one.Private && strings.EqualFold(one.Repository, s.Repository) })
	if i < 0 {
		return ""
	}
	return files[i]
}
