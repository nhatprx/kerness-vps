package apps

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"vps-control/internal/deploykey"
)

// Export brings the keys of all repositories to dir, for the backups. Images, files and databases are in the project,
// and come back with it.
func (m *Manager) Export(dir string) error {
	m.busy.Lock()
	defer m.busy.Unlock()
	for _, name := range m.names() {
		raw, err := os.ReadFile(m.keyFile(name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := errors.Join(err, os.MkdirAll(filepath.Join(dir, name), 0o700), os.WriteFile(filepath.Join(dir, name, "key"), raw, 0o600)); err != nil {
			return err
		}
	}
	return nil
}

// Restore adds the apps from a backup that are not here. isTaken is for the projects that are here already: one of the
// same name may belong to somebody else by now, who must not get the secrets of the old one.
func (m *Manager) Restore(backup Store, dir string, isTaken func(name string) bool) error {
	var old []app
	if err := backup.Apps(&old); err != nil {
		return err
	}
	m.busy.Lock()
	defer m.busy.Unlock()
	var failed error
	for _, a := range old {
		if m.Exists(a.Project) || isTaken(a.Project) || !filepath.IsLocal(a.Project) || a.Repository != "" && a.check() != nil {
			continue
		}
		a.Deployments = slices.DeleteFunc(a.Deployments, func(d Deployment) bool { return d.State != Ready && d.State != Failed })
		a.Databases = slices.DeleteFunc(a.Databases, func(d database) bool { return engines[d.Kind].label == "" || d.State == Deleting })
		failed = errors.Join(failed, m.bringBack(a, filepath.Join(dir, a.Project, "key")))
	}
	return failed
}

func (m *Manager) bringBack(a app, key string) error {
	if err := errors.Join(os.RemoveAll(m.private(a.Project)), os.MkdirAll(m.private(a.Project), 0o700)); err != nil {
		return err
	}
	if a.Private {
		raw, err := os.ReadFile(key)
		if err == nil {
			err = os.WriteFile(m.keyFile(a.Project), raw, 0o600)
		} else if errors.Is(err, fs.ErrNotExist) {
			err = nil // a new one, which the page shows
		}
		if err != nil {
			return err
		}
		secret, err := deploykey.Open(m.keyFile(a.Project))
		if err != nil {
			return err
		}
		a.Key = secret.Public
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.save(append(slices.Clone(m.apps), a))
}
