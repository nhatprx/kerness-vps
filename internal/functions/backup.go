package functions

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Export brings the keys of all repositories to dir, for the backups. All else is in the database, or can be built again.
func (m *Manager) Export(dir string) error {
	for _, f := range m.all("") {
		raw, err := os.ReadFile(m.keyFile(f.Name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := errors.Join(err, os.MkdirAll(filepath.Join(dir, f.Name), 0o700), os.WriteFile(filepath.Join(dir, f.Name, "key"), raw, 0o600)); err != nil {
			return err
		}
	}
	return nil
}

// Restore adds the functions from a backup that are not here, and deploys them. isTaken is for names that something else has
// now. A function is not open until SetPorts says so.
func (m *Manager) Restore(backup Store, dir string, isTaken func(name string) bool) error {
	var old []function
	if err := backup.Functions(&old); err != nil {
		return err
	}
	var failed error
	for _, f := range old {
		f.Config = f.complete()
		if checkName(f.Name) != nil || f.check() != nil || f.Person == "" || m.Exists(f.Name) || isTaken(f.Name) {
			continue
		}
		f.Seen, f.Live, f.Last, f.IsOpen, f.Deployments = "", 0, 0, false, nil
		f.fresh()
		failed = errors.Join(failed, m.insert(f, func() error {
			raw, err := os.ReadFile(filepath.Join(dir, f.Name, "key"))
			if errors.Is(err, fs.ErrNotExist) {
				return nil // a new one, which the page shows
			}
			return errors.Join(err, os.WriteFile(m.keyFile(f.Name), raw, 0o600))
		}))
	}
	return failed
}
