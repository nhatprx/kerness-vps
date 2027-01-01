package backups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vps-control/internal/project"
)

// description is what is kept with the copy of a project.
type description struct {
	project.Saved
	// Used is how much of the disk the files took, in bytes. Their sizes say something else when there are holes or hard
	// links in them, and ZFS compresses. It is 0 in copies from before this was kept.
	Used uint64 `json:"used"`
}

func (m *Manager) copyProject(ctx context.Context, t target, name string) error {
	return m.Projects.Read(ctx, name, func(ctx context.Context, saved project.Saved, snapshot string) error {
		size, _ := m.used(ctx, snapshot) // a copy without it is better than none
		about, err := json.Marshal(description{saved, size})
		if err != nil {
			return err
		}
		progress := m.progress("Copying " + name)
		progress(0, 0)
		return m.worker.run(ctx, job{ID: newID(), Subject: projectTag + name, Dataset: snapshot, Description: about, Repository: t.repository, UploadKBps: m.uploadKBps()}, progress)
	})
}

func (m *Manager) copyFolder(ctx context.Context, t target, f Folder) error {
	progress := m.progress("Copying " + strings.ToLower(f.Label))
	progress(0, 0)
	var about any
	if f.Prepare != nil {
		var err error
		if about, err = f.Prepare(ctx); err != nil {
			return err
		}
	}
	description, err := json.Marshal(about)
	if err != nil {
		return err
	}
	return m.worker.run(ctx, job{ID: newID(), Subject: folderTag + f.Name, Path: f.Path, Description: description, Repository: t.repository, UploadKBps: m.uploadKBps()}, progress)
}

// TakeSnapshot is for the owner. The snapshot stays until the owner deletes it.
func (m *Manager) TakeSnapshot(ctx context.Context, name string) error {
	free, total, err := m.Projects.Space(ctx)
	if err != nil {
		return err
	}
	if free < total/100*lowSpace {
		return refuse("%s", errLowSpace)
	}
	return m.Projects.TakeSnapshot(ctx, name, false)
}

func (m *Manager) DeleteSnapshot(ctx context.Context, name, snapshot string) error {
	return m.Projects.DeleteSnapshot(ctx, name, snapshot)
}

// RestoreSnapshot puts a project back, or makes a new one when as is another name.
func (m *Manager) RestoreSnapshot(ctx context.Context, name, snapshot, as string) error {
	if as == name {
		return m.Projects.RestoreSnapshot(ctx, name, snapshot)
	}
	return m.Projects.CopySnapshot(ctx, name, snapshot, as)
}

// find looks up a copy. An empty ID stands for the newest one.
func (m *Manager) find(subject, id string) (Copy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range slices.Backward(m.copies) {
		if c.subject == subject && (id == "" || c.ID == id) {
			return c, nil
		}
	}
	return Copy{}, refuse("This copy does not exist any more")
}

// RestoreCopy makes a project from a copy outside the VPS. A project that exists is never replaced. One that comes
// back under its own name starts again and gets its domains back. Under another name it stays off.
func (m *Manager) RestoreCopy(ctx context.Context, name, id, as string) error {
	return m.turn.urgent(ctx, func() error { return m.restoreCopy(ctx, name, id, as) })
}

func (m *Manager) restoreCopy(ctx context.Context, name, id, as string) error {
	if as == name && m.IsFunction(name) {
		return refuse("A function has the name %s now. Restore the instance under another name, or delete the function first", name)
	}
	t, err := m.place()
	if err != nil {
		return err
	}
	c, err := m.find(projectTag+name, id)
	if err != nil {
		return err
	}
	defer m.setWorking(nil)
	progress := m.progress("Restoring " + as)
	progress(0, c.Size)
	raw, err := m.describe(ctx, t, c)
	if err != nil {
		return err
	}
	var saved description
	if err := json.Unmarshal(raw, &saved); err != nil {
		return errors.New("The description of the instance in this copy is damaged")
	}
	free, _, err := m.Projects.Space(ctx)
	if err != nil {
		return err
	}
	if saved.Used > free {
		return refuse("This copy needs %d GB, and only %d GB of the disk for instances is free", saved.Used>>30+1, free>>30)
	}
	if saved.Used == 0 && c.Size > free { // it may fit all the same, and nobody else can find out
		m.Event(fmt.Sprintf("The files of %s have %d GB, and only %d GB of the disk for instances is free. Restoring stops if they do not fit", name, c.Size>>30+1, free>>30), false)
	}
	isSame := as == name
	err = m.Projects.Write(ctx, as, saved.Saved, isSame, func(ctx context.Context, dataset string) error {
		return m.worker.run(ctx, job{ID: newID(), Subject: projectTag + name, Dataset: dataset, Restore: c.ID, From: path.Join(c.path, diskDir), Repository: t.repository}, progress)
	})
	if err != nil || !isSame {
		return err
	}
	if saved.Storage {
		if err := m.Projects.SetStorage(ctx, name, true); err != nil {
			m.Event("The instance "+name+" is back, but it cannot reach Storage. Turn that on again on the Storage page: "+err.Error(), false)
		}
	}
	if saved.Pool { // not by itself: its key may be gone, and it may have members now, who must not get the accounts
		m.Event("The instance "+name+" is back, but it cannot reach Agent Pool. Turn that on again in the instance, and give its programs the new key", false)
	}
	if err := m.Reconnect(ctx, name); err != nil {
		m.Event("The instance "+name+" is back, but its domains are not: "+err.Error(), false)
	}
	return nil
}

// RestoreFolder brings back the files of a folder. snapshot and id are alternatives, and only the dashboard has snapshots.
func (m *Manager) RestoreFolder(ctx context.Context, name, snapshot, id string) error {
	at := slices.IndexFunc(m.Folders, func(f Folder) bool { return f.Name == name })
	if at < 0 {
		return refuse("This folder does not exist")
	}
	f := m.Folders[at]
	return m.turn.urgent(ctx, func() error {
		if snapshot == "" {
			return m.restoreFolder(ctx, f, id)
		}
		if at != 0 || !slices.ContainsFunc(m.ownSnapshots(), func(s project.Snapshot) bool { return s.Name == snapshot }) {
			return refuse("This snapshot does not exist")
		}
		err := f.Restore(ctx, 0, nil, func(context.Context) error {
			if err := errors.Join(os.RemoveAll(f.Path), os.CopyFS(f.Path, os.DirFS(filepath.Join(m.ownDir(), snapshot)))); err != nil {
				return err
			}
			m.takeSchedule(f.Path, false)
			return nil
		})
		if err != nil {
			return err
		}
		return m.reconnectAll(ctx)
	})
}

func (m *Manager) restoreFolder(ctx context.Context, f Folder, id string) error {
	t, err := m.place()
	if err != nil {
		return err
	}
	c, err := m.find(folderTag+f.Name, id)
	if err != nil {
		return err
	}
	defer m.setWorking(nil)
	progress := m.progress("Restoring " + strings.ToLower(f.Label))
	progress(0, c.Size)
	if f.Name == dashboardFolder {
		err := f.Restore(ctx, c.Size, nil, func(ctx context.Context) error {
			if err := errors.Join(os.RemoveAll(f.Path), os.Mkdir(f.Path, 0o700)); err != nil {
				return err
			}
			if err := m.restic(t.repository).run(ctx, true, nil, "restore", c.ID+":"+c.path, "--target", f.Path); err != nil {
				return err
			}
			last, err := m.find(c.subject, "")
			m.takeSchedule(f.Path, err == nil && last.ID == c.ID)
			return nil
		})
		if err != nil {
			return err
		}
		return m.reconnectAll(ctx)
	}
	var description json.RawMessage
	if f.Prepare != nil {
		if description, err = m.describe(ctx, t, c); err != nil {
			return err
		}
	}
	return f.Restore(ctx, c.Size, description, func(ctx context.Context) error {
		return m.worker.run(ctx, job{ID: newID(), Subject: c.subject, Path: f.Path, Restore: c.ID, From: c.path, Repository: t.repository}, progress)
	})
}

// describe reads what was kept with a copy.
func (m *Manager) describe(ctx context.Context, t target, c Copy) (json.RawMessage, error) {
	var raw json.RawMessage
	err := m.restic(t.repository).output(ctx, true, &raw, "dump", c.ID, path.Join(c.path, descriptionFile))
	return raw, err
}

// reconnectAll is for when the domains are known again: sites, Storage and the projects that are here get theirs back.
func (m *Manager) reconnectAll(ctx context.Context) error {
	if err := m.Reconnect(ctx, ""); err != nil {
		m.Event("The domains of static sites and Storage could not be set up again: "+err.Error(), false)
	}
	projects, err := m.Projects.Snapshots(ctx)
	if err != nil {
		return err
	}
	for _, p := range projects {
		if err := m.Reconnect(ctx, p.Project); err != nil {
			m.Event("The domains of "+p.Project+" could not be set up again: "+err.Error(), false)
		}
	}
	return nil
}

// RestoreEverything is for a new VPS: it brings back the dashboard settings, and every project that is not here.
// One that fails does not keep the others from coming back.
func (m *Manager) RestoreEverything(ctx context.Context) error {
	return m.turn.urgent(ctx, func() error {
		t, err := m.place()
		if err != nil {
			return err
		}
		if err := m.refresh(ctx, true); err != nil {
			return err
		}
		projects, err := m.Projects.Snapshots(ctx)
		if err != nil {
			return err
		}
		exists := map[string]bool{}
		for _, p := range projects {
			exists[projectTag+p.Project] = true
		}
		m.mu.Lock()
		copies := slices.Clone(m.copies)
		m.mu.Unlock()
		var failed error
		for i, f := range m.Folders {
			if i > 0 && f.InUse() { // is here, perhaps from an earlier try
				continue
			}
			if slices.ContainsFunc(copies, func(c Copy) bool { return c.subject == folderTag+f.Name }) {
				err := m.restoreFolder(ctx, f, "")
				m.tell("Restore "+strings.ToLower(f.Label), err)
				failed = errors.Join(failed, err)
			}
		}
		for _, c := range copies {
			name, isProject := strings.CutPrefix(c.subject, projectTag)
			if !isProject || exists[c.subject] {
				continue
			}
			exists[c.subject] = true
			err := m.restoreCopy(ctx, name, "", name)
			m.tell("Restore instance "+name, err)
			failed = errors.Join(failed, err)
		}
		if failed != nil { // the owner may want to try again, so new copies still wait
			return failed
		}
		if err := m.stopWaiting(t.repository, false); err != nil {
			return err
		}
		if t := m.current().Target; t != nil && t.KeepAll {
			m.Event("It is not known for how long the old VPS kept its outside copies, so none of them are deleted. Choose the number of days on the Backups page", false)
		}
		return nil
	})
}

func (m *Manager) tell(what string, err error) {
	if err != nil {
		what += ": " + err.Error()
	}
	m.Event(what, err == nil)
}

// DeleteCopies is for a project that is gone. Its copies would stay forever otherwise.
func (m *Manager) DeleteCopies(ctx context.Context, name string) error {
	t, err := m.place()
	if err != nil {
		return err
	}
	projects, err := m.Projects.Snapshots(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(projects, func(p project.Snapshots) bool { return p.Project == name }) {
		return refuse("The instance %s still exists. Its old copies are deleted after the number of days in the settings", name)
	}
	return m.deleteCopies(ctx, t, projectTag+name, nil)
}

// DeleteFolderCopies is for a folder that is not in use any more. The copies of Agent Pool have its sign-ins, and the last
// one would stay forever otherwise.
func (m *Manager) DeleteFolderCopies(ctx context.Context, name string) error {
	t, err := m.place()
	if err != nil {
		return err
	}
	at := slices.IndexFunc(m.Folders, func(f Folder) bool { return f.Name == name })
	if at < 0 {
		return refuse("This folder does not exist")
	}
	return m.deleteCopies(ctx, t, folderTag+name, func() error {
		if f := m.Folders[at]; f.InUse() {
			return refuse("%s is still in use on this VPS. Its old copies are deleted after the number of days in the settings", f.Label)
		}
		return nil
	})
}

// deleteCopies asks check, unless it is nil, when no copy or restore runs any more: those can change the answer.
func (m *Manager) deleteCopies(ctx context.Context, t target, subject string, check func() error) error {
	if _, err := m.find(subject, ""); err != nil {
		return err
	}
	return m.turn.urgent(ctx, func() error {
		if check != nil {
			if err := check(); err != nil {
				return err
			}
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		program := m.restic(t.repository)
		program.tries = 4 // a rule at the place may forbid it
		if err := program.unlock(ctx, true); err != nil {
			return err
		}
		if err := program.run(ctx, true, nil, "forget", "--host", host, "--tag", subject, "--unsafe-allow-remove-all"); err != nil {
			return fmt.Errorf("Could not delete the copies: %w", err)
		}
		// The space is freed soon, but not by the weekly check: that also deletes the old copies of everything else, and
		// after StartHere the owner has a week before it does.
		m.mu.Lock()
		m.results.Unfreed, m.freeAt = true, time.Time{}
		saved := m.Store.SetBackupResults(m.results)
		m.mu.Unlock()
		return errors.Join(saved, m.refresh(ctx, true))
	})
}
