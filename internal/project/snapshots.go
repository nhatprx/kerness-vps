package project

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// automatic starts the names of the snapshots that are deleted again after some days.
	automatic = "auto-"
	// passing starts the names of the snapshots that only exist while they are copied to another place.
	passing = "copy-"
	// originKey is on a project made from a snapshot: the project that it came from, and the time of the snapshot.
	originKey = "user.vps-control.origin"
)

var (
	errNoSnapshot = InputError("This snapshot does not exist")
	validSnapshot = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
)

// Snapshot is the state of a project at one moment, on the same disk.
type Snapshot struct {
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	Automatic bool   `json:"automatic"`
}

// moment is a snapshot as Incus describes it.
type moment struct {
	Name      string                       `json:"name"`
	CreatedAt time.Time                    `json:"created_at"`
	Config    map[string]string            `json:"config"`
	Devices   map[string]map[string]string `json:"devices"`
}

// Snapshots are those of one project, oldest first.
type Snapshots struct {
	Project   string
	CreatedAt time.Time // of the project
	List      []Snapshot
	Size      *uint64 // what the pool would get back without them, or nil if it is not known
}

func (i instance) snapshots() []Snapshot {
	list := []Snapshot{}
	for _, s := range i.Snapshots {
		if !strings.HasPrefix(s.Name, passing) {
			list = append(list, Snapshot{s.Name, s.CreatedAt.UnixMilli(), strings.HasPrefix(s.Name, automatic)})
		}
	}
	slices.SortFunc(list, func(a, b Snapshot) int { return cmp.Compare(a.CreatedAt, b.CreatedAt) })
	return list
}

// Snapshots lists all projects with their snapshots.
func (m *Manager) Snapshots(ctx context.Context) ([]Snapshots, error) {
	var found []instance
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/instances?recursion=2", nil, &found); err != nil {
		return nil, err
	}
	sizes := m.snapshotSizes(ctx)
	all := []Snapshots{}
	for _, i := range found {
		if !i.isOurs() {
			continue
		}
		s := Snapshots{Project: i.Name, CreatedAt: i.CreatedAt, List: i.snapshots()}
		if size, ok := sizes[i.Name]; ok {
			s.Size = &size
		}
		all = append(all, s)
	}
	return all, nil
}

// snapshotSizes asks ZFS, because Incus only knows what each snapshot holds alone and not what they hold together.
func (m *Manager) snapshotSizes(ctx context.Context) map[string]uint64 {
	parent, err := m.datasets(ctx)
	if err != nil {
		return nil
	}
	out, err := m.zfs(ctx, "list", "-Hp", "-d", "1", "-o", "name,usedbysnapshots", parent)
	if err != nil {
		return nil
	}
	sizes := map[string]uint64{}
	for line := range strings.Lines(string(out)) {
		if f := strings.Fields(line); len(f) == 2 {
			if size, err := strconv.ParseUint(f[1], 10, 64); err == nil {
				sizes[strings.TrimPrefix(f[0], parent+"/")] = size
			}
		}
	}
	return sizes
}

func runZFS(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "zfs", args...).Output()
}

// restorable refuses a snapshot that ZFS could not bring back: one that holds more than the disk may have and, if the
// project itself has to go back to it, one that is followed by data that something else needs.
func (m *Manager) restorable(ctx context.Context, name, snapshot string, diskGB int, inPlace bool) error {
	parent, err := m.datasets(ctx)
	if err != nil {
		return err
	}
	out, err := m.zfs(ctx, "list", "-Hp", "-t", "snapshot", "-d", "1", "-s", "createtxg", "-o", "name,referenced,clones", parent+"/"+name)
	if err != nil {
		return fmt.Errorf("Could not read the snapshots from ZFS: %w", err)
	}
	found := false
	for line := range strings.Lines(string(out)) {
		f := append(strings.Split(strings.TrimRight(line, "\n"), "\t"), "", "")
		_, at, _ := strings.Cut(f[0], "@")
		if at == "snapshot-"+snapshot {
			found = true
			size, err := strconv.ParseUint(f[1], 10, 64)
			if err != nil {
				return fmt.Errorf("Could not read the size of the snapshot: %w", err)
			}
			if size > uint64(diskGB)*gib {
				return InputError(fmt.Sprintf("The snapshot holds %.1f GB, but the disk of %s has only %d GB. Set the disk to at least %d GB first", float64(size)/gib, name, diskGB, (size+gib-1)/gib))
			}
			continue
		}
		// Incus gives a snapshot another name instead of deleting it while a copy needs it, also a copy of a copy.
		isNeeded := !strings.HasPrefix(at, "snapshot-") || strings.Trim(f[2], "-") != ""
		if found && inPlace && isNeeded {
			return InputError("Another instance was made from newer data of this one and still needs it. Restore the snapshot as a new instance instead")
		}
	}
	if !found {
		return errNoSnapshot
	}
	return nil
}

// datasets is the ZFS dataset that has one dataset for each project.
func (m *Manager) datasets(ctx context.Context) (string, error) {
	var found struct {
		Driver string            `json:"driver"`
		Config map[string]string `json:"config"`
	}
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/storage-pools/"+pool, nil, &found); err != nil {
		return "", err
	}
	if found.Driver != "zfs" {
		return "", errors.New("The disk for instances does not use ZFS")
	}
	return cmp.Or(found.Config["zfs.pool_name"], pool) + "/containers", nil
}

func snapshotPath(name, snapshot string) string {
	return instancePath(name) + "/snapshots/" + url.PathEscape(snapshot)
}

func stamp() string { return time.Now().UTC().Format("20060102-150405") }

// TakeSnapshot also works while the project runs. Its apps notice nothing.
func (m *Manager) TakeSnapshot(ctx context.Context, name string, isAutomatic bool) error {
	prefix := "manual-"
	if isAutomatic {
		prefix = automatic
	}
	return m.takeSnapshot(ctx, name, prefix+stamp())
}

func (m *Manager) takeSnapshot(ctx context.Context, name, snapshot string) error {
	return m.act(ctx, name, "Taking a snapshot", func() error {
		return m.incus.call(ctx, http.MethodPost, instancePath(name)+"/snapshots", object{"name": snapshot, "stateful": false}, nil)
	})
}

func (m *Manager) DeleteSnapshot(ctx context.Context, name, snapshot string) error {
	if !validSnapshot.MatchString(snapshot) {
		return errNoSnapshot
	}
	return m.act(ctx, name, "Deleting a snapshot", func() error {
		err := m.incus.call(ctx, http.MethodDelete, snapshotPath(name, snapshot), nil, nil)
		if isStatus(err, http.StatusNotFound) {
			return errNoSnapshot
		}
		return err
	})
}

func (m *Manager) moment(ctx context.Context, name, snapshot string) (found moment, err error) {
	if !validSnapshot.MatchString(snapshot) {
		return found, errNoSnapshot
	}
	err = m.incus.call(ctx, http.MethodGet, snapshotPath(name, snapshot), nil, &found)
	if isStatus(err, http.StatusNotFound) {
		return found, errNoSnapshot
	}
	return found, err
}

// RestoreSnapshot puts a project back to an earlier state. What came after it is lost, and that includes newer
// snapshots: ZFS can only go back to the last one.
func (m *Manager) RestoreSnapshot(ctx context.Context, name, snapshot string) error {
	return m.act(ctx, name, "Restoring", func() (err error) {
		target, err := m.moment(ctx, name, snapshot)
		if err != nil {
			return err
		}
		var all []instance
		if err := m.incus.call(ctx, http.MethodGet, "/1.0/instances?recursion=2", nil, &all); err != nil {
			return err
		}
		at := slices.IndexFunc(all, func(i instance) bool { return i.Name == name })
		if at < 0 {
			return ErrMissing
		}
		now := all[at]
		// A project made from a newer snapshot keeps that snapshot alive. Found out only halfway, the newer ones would be gone for nothing.
		for _, other := range all {
			from, taken, _ := strings.Cut(other.Config[originKey], " ")
			if when, _ := strconv.ParseInt(taken, 10, 64); from == name && when > target.CreatedAt.UnixMilli() && when > now.CreatedAt.UnixMilli() {
				return InputError(fmt.Sprintf("The instance %s was made from a newer snapshot and still needs it. Restore this one as a new instance instead, or delete %s first", other.Name, other.Name))
			}
		}
		if err := m.restorable(ctx, name, snapshot, now.limits().DiskGB, true); err != nil {
			return err
		}
		m.endRead(name)
		if now.Status != "Stopped" {
			if err := m.shutDown(ctx, name); err != nil {
				return err
			}
			// Also when the rest fails, because the project was in use.
			defer func() { err = errors.Join(err, m.setState(context.WithoutCancel(ctx), name, "start", false)) }()
		}
		slices.SortFunc(now.Snapshots, func(a, b moment) int { return b.CreatedAt.Compare(a.CreatedAt) })
		for _, s := range now.Snapshots {
			if s.Name != snapshot && s.CreatedAt.After(target.CreatedAt) {
				if err := m.incus.call(ctx, http.MethodDelete, snapshotPath(name, s.Name), nil, nil); err != nil {
					return err
				}
			}
		}
		if err := m.incus.call(ctx, http.MethodPut, instancePath(name), object{"restore": snapshot}, nil); err != nil {
			return err
		}
		// Only the data goes back. Resources and domains stay as they are now.
		return m.edit(ctx, name, func(s *settings) error {
			for _, key := range []string{"limits.cpu", "limits.memory"} {
				s.Config[key] = now.Config[key]
			}
			s.Config[guestAPIKey] = "false" // an old snapshot brings the default back
			s.Devices = now.Devices
			return nil
		})
	})
}

// CopySnapshot makes a new project from a snapshot. It stays off, so that no app runs twice without being asked to.
func (m *Manager) CopySnapshot(ctx context.Context, name, snapshot, as string) error {
	from, err := m.own(ctx, name)
	if err != nil {
		return err
	}
	source, err := m.moment(ctx, name, snapshot)
	if err != nil {
		return err
	}
	if !validName.MatchString(as) {
		return ErrBadName
	}
	limits := from.limits()
	if err := m.restorable(ctx, name, snapshot, limits.DiskGB, false); err != nil {
		return err
	}
	end, err := m.begin(as, job{"Restoring", &Project{Name: as, State: "other", Image: imageLabel(from.Config[imageKey]), CreatedAt: time.Now().UnixMilli(), Limits: limits}})
	if err != nil {
		return err
	}
	defer end()
	endSource, err := m.begin(name, job{label: "Copying a snapshot"})
	if err != nil {
		return err
	}
	defer endSource()
	err = m.build(ctx, as, from.Config[imageKey], limits, object{"type": "copy", "source": name + "/" + snapshot},
		map[string]string{originKey: fmt.Sprintf("%s %d", name, source.CreatedAt.UnixMilli())}, extrasOff(source.Devices))
	if err != nil {
		return err
	}
	return m.orRemove(ctx, as, m.edit(ctx, as, func(s *settings) error {
		maps.DeleteFunc(s.Devices, func(_ string, d map[string]string) bool { return d["type"] == "none" })
		return nil
	}))
}

// extrasOff keeps Incus from taking over the domains, the Storage and the Agent Pool of the source. They belong to that
// project.
func extrasOff(devices map[string]map[string]string) map[string]map[string]string {
	off := map[string]map[string]string{}
	for device := range devices {
		if device != "root" && device != "eth0" {
			off[device] = map[string]string{"type": "none"}
		}
	}
	return off
}

type reader struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// endRead ends the copying of a project's data to another place, which would be in the way.
func (m *Manager) endRead(name string) {
	m.mu.Lock()
	r, ok := m.readers[name]
	m.mu.Unlock()
	if ok {
		r.cancel()
		<-r.done
	}
}

// Saved is what it takes to make a project again, apart from its files.
type Saved struct {
	Image        string `json:"image"`
	Limits       Limits `json:"limits"`
	Architecture string `json:"architecture"`
	// Owners tells which user numbers the files have on the disk.
	Owners string `json:"owners"`
	// Storage is whether it could reach Storage.
	Storage bool `json:"storage"`
	// Pool is whether it could reach Agent Pool.
	Pool bool `json:"pool"`
}

const ownersKey = "volatile.last_state.idmap"

// Read hands the data of a project, as it is at this moment, to copy: a ZFS snapshot that only exists until copy
// returns. The project can be used meanwhile. Deleting or restoring it ends the context.
func (m *Manager) Read(ctx context.Context, name string, copy func(ctx context.Context, saved Saved, snapshot string) error) error {
	i, err := m.own(ctx, name)
	if err != nil {
		return err
	}
	parent, err := m.datasets(ctx)
	if err != nil {
		return err
	}
	// Left over from a power cut.
	for _, s := range i.Snapshots {
		if strings.HasPrefix(s.Name, passing) {
			_ = m.DeleteSnapshot(ctx, name, s.Name)
		}
	}
	snapshot := passing + stamp()
	if err := m.takeSnapshot(ctx, name, snapshot); err != nil {
		return err
	}
	defer func() {
		// Busy only for a moment, or gone together with the project.
		for range 30 {
			if !errors.Is(m.DeleteSnapshot(context.WithoutCancel(ctx), name, snapshot), ErrBusy) {
				return
			}
			time.Sleep(time.Second)
		}
	}()
	state, err := m.moment(ctx, name, snapshot)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m.mu.Lock()
	if _, busy := m.jobs[name]; busy {
		m.mu.Unlock()
		return ErrBusy
	}
	r := reader{cancel, make(chan struct{})}
	m.readers[name] = r
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.readers, name)
		m.mu.Unlock()
		close(r.done)
	}()
	saved := Saved{
		Image: i.Config[imageKey], Limits: i.limits(), Architecture: runtime.GOARCH, Owners: state.Config[ownersKey],
		Storage: i.Devices[storageDevice] != nil, Pool: i.Devices[poolDevice] != nil,
	}
	return copy(ctx, saved, parent+"/"+name+"@snapshot-"+snapshot)
}

// Write makes a project from data that fill puts into its empty ZFS dataset. The project does not count as one
// until that is done.
func (m *Manager) Write(ctx context.Context, name string, saved Saved, start bool, fill func(ctx context.Context, dataset string) error) error {
	switch {
	case !validName.MatchString(name):
		return ErrBadName
	case saved.Image == "" || saved.Limits.DiskGB < minDiskGB || saved.Limits.CPU < 1 || saved.Limits.MemoryGB < 1 || !json.Valid([]byte(cmp.Or(saved.Owners, "[]"))):
		return errors.New("The description of the instance in this copy is damaged")
	case saved.Architecture != runtime.GOARCH:
		return InputError(fmt.Sprintf("This instance was made on a computer with another kind of processor (%s), so it cannot run here", saved.Architecture))
	}
	parent, err := m.datasets(ctx)
	if err != nil {
		return err
	}
	most, err := m.capacity(ctx)
	if err != nil {
		return err
	}
	// The new VPS may be a smaller one. The disk is not a promise, so it stays.
	saved.Limits.CPU, saved.Limits.MemoryGB = min(saved.Limits.CPU, most.CPU), min(saved.Limits.MemoryGB, most.MemoryGB)
	end, err := m.begin(name, job{"Restoring", &Project{Name: name, State: "other", Image: imageLabel(saved.Image), CreatedAt: time.Now().UnixMilli(), Limits: saved.Limits}})
	if err != nil {
		return err
	}
	defer end()
	if err := m.build(ctx, name, saved.Image, saved.Limits, object{"type": "none"}, map[string]string{unfinishedKey: "true"}, nil); err != nil {
		return err
	}
	err = fill(ctx, parent+"/"+name)
	if err == nil {
		err = m.edit(ctx, name, func(s *settings) error {
			delete(s.Config, unfinishedKey)
			s.Config[ownersKey] = cmp.Or(saved.Owners, "[]")
			return nil
		})
	}
	if err := m.orRemove(ctx, name, err); err != nil || !start {
		return err
	}
	return m.setState(ctx, name, "start", false)
}

// RemoveUnfinished deletes what a power cut left of projects that were being restored, and returns their names.
func (m *Manager) RemoveUnfinished(ctx context.Context) (names []string, err error) {
	var found []instance
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/instances?recursion=1", nil, &found); err != nil {
		return nil, err
	}
	for _, i := range found {
		if i.Config[unfinishedKey] == "" {
			continue
		}
		end, busy := m.begin(i.Name, job{label: "Deleting"})
		if busy != nil {
			continue // is being restored right now
		}
		err = errors.Join(err, m.remove(ctx, i.Name))
		end()
		names = append(names, i.Name)
	}
	return names, err
}
