package backups

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vps-control/internal/project"
)

// The dashboard's own data is what it takes to set up a VPS again: password hash, devices, the database, and the files that
// other parts of the dashboard keep next to it.
// It is not in a project, so its snapshots are plain copies in the data directory.

const (
	dashboardFolder = "dashboard"
	databaseFile    = "dashboard.db"
	stampFormat     = "auto-20060102-150405"
)

func (m *Manager) dashboard() Folder {
	path := filepath.Join(m.Dir, "backup")
	return Folder{
		Name: dashboardFolder, Label: "Dashboard settings", Path: path,
		InUse:   func() bool { return true },
		Prepare: func(context.Context) (any, error) { return nil, m.saveOwn(path) },
		// Devices and the owner's password stay as they are. With those of an old VPS, the device in use would be locked out.
		Restore: func(ctx context.Context, _ uint64, _ json.RawMessage, fill func(ctx context.Context) error) error {
			defer os.RemoveAll(path)
			if err := fill(ctx); err != nil {
				return err
			}
			return m.Import(path)
		},
	}
}

// takeSchedule is for before the other settings, so that a failure there does not leave a new VPS with the default.
func (m *Manager) takeSchedule(dir string, isLast bool) {
	if err := m.takeOver(dir, isLast); err != nil {
		m.Event("The schedule of the backups could not be brought back. Check it on the Backups page: "+err.Error(), false)
	}
}

func (m *Manager) saveOwn(dir string) error {
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return err
	}
	for _, name := range []string{"config.json", "tunnel.json"} {
		raw, err := os.ReadFile(filepath.Join(m.Dir, name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			return err
		}
	}
	return errors.Join(m.Store.SaveCopy(filepath.Join(dir, databaseFile)), m.Export(dir))
}

func (m *Manager) ownDir() string { return filepath.Join(m.Dir, "snapshots") }

func (m *Manager) takeOwnSnapshot() error {
	final := filepath.Join(m.ownDir(), time.Now().UTC().Format(stampFormat))
	err := m.saveOwn(final + ".new")
	if err == nil {
		err = os.Rename(final+".new", final)
	}
	if err != nil { // the next try has another name
		err = errors.Join(err, os.RemoveAll(final+".new"))
	}
	return err
}

func (m *Manager) ownSnapshots() []project.Snapshot {
	list := []project.Snapshot{}
	entries, err := os.ReadDir(m.ownDir())
	if err != nil {
		return list
	}
	for _, e := range entries {
		if at, err := time.Parse(stampFormat, e.Name()); err == nil {
			list = append(list, project.Snapshot{Name: e.Name(), CreatedAt: at.UnixMilli(), Automatic: true})
		}
	}
	slices.SortFunc(list, func(a, b project.Snapshot) int { return cmp.Compare(a.CreatedAt, b.CreatedAt) })
	return list
}

func (m *Manager) deleteOwnSnapshot(name string) error {
	if _, err := time.Parse(stampFormat, name); err != nil {
		return refuse("This snapshot does not exist")
	}
	return os.RemoveAll(filepath.Join(m.ownDir(), name))
}

// clean removes what a power cut left in the data directory.
func (m *Manager) clean() {
	_ = os.Remove(filepath.Join(m.Dir, jobFile))
	entries, err := os.ReadDir(m.ownDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".new") {
			_ = os.RemoveAll(filepath.Join(m.ownDir(), e.Name()))
		}
	}
}
