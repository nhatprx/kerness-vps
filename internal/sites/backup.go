package sites

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"vps-control/internal/deploykey"
)

// Save brings the keys and logs of all sites to dir, for the backups. The published files can be built again.
// They are hard links, which take no space: a finished log does not change any more, and a key never does.
func (m *Manager) Save(dir string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	for _, s := range m.List() {
		if err := errors.Join(os.MkdirAll(filepath.Join(dir, s.Name), 0o700), eachFile(m.private(s.Name), func(name string) error {
			err := os.Link(filepath.Join(m.private(s.Name), name), filepath.Join(dir, s.Name, name))
			if errors.Is(err, fs.ErrNotExist) { // the oldest log goes when a build starts
				return nil
			}
			return err
		})); err != nil {
			return err
		}
	}
	return nil
}

// Restore adds the sites from a backup that are not here, with their files from Save. Each is then built again.
func (m *Manager) Restore(backup Store, dir string, isTaken func(name string) bool) error {
	var old []site
	if err := backup.StaticSites(&old); err != nil {
		return err
	}
	m.busy.Lock()
	defer m.busy.Unlock()
	var failed error
	for _, s := range old {
		if s.check() != nil || m.Exists(s.Name) || isTaken(s.Name) || len(m.List()) >= maxSites {
			continue
		}
		s.Seen, s.Live = "", 0
		s.Deployments = slices.DeleteFunc(s.Deployments, func(d Deployment) bool { return d.State == Waiting || d.State == Building })
		for i := range s.Deployments {
			s.Deployments[i].Kept = false
		}
		failed = errors.Join(failed, m.bringBack(s, filepath.Join(dir, s.Name)))
	}
	return failed
}

func (m *Manager) bringBack(s site, from string) error {
	private := m.private(s.Name)
	err := errors.Join(os.RemoveAll(private), os.RemoveAll(m.folder(s.Name)), os.MkdirAll(private, 0o700), os.MkdirAll(m.folder(s.Name), 0o750))
	if err != nil {
		return err
	}
	err = eachFile(from, func(name string) error {
		raw, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(private, name), raw, 0o600)
	})
	if err != nil {
		return err
	}
	if s.Private {
		key, err := deploykey.Open(m.keyFile(s.Name))
		if err != nil {
			return err
		}
		s.Key = key.Public
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.save(append(slices.Clone(m.sites), s))
}

func eachFile(dir string, do func(name string) error) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if e.Type().IsRegular() {
			if err := do(e.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}
