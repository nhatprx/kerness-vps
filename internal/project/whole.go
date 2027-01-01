package project

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
)

// For a computer that is the VPS itself: cmd/vps-setup stops all projects with the command stop, and takes away what VPS Control
// has made in Incus. Whatever else is in this Incus belongs to the owner of the computer.

// Whole is everything of ours in Incus.
type Whole struct {
	Projects []string // that somebody has made
	Running  []string
	Others   []string // instances of ours that nobody sees: those of builds and functions, and those that projects are copied from
	// Functions are those of Others in which functions wait now. The dashboard starts them again by itself.
	Functions []string
	Caches    []string // of builds, by project
	Networks  []string
	HasACL    bool
	HasPool   bool
	// Foreign are instances that are not ours, and PoolUsers is what keeps our pool from going with the rest.
	Foreign, PoolUsers []string

	isOn map[string]bool // of all of ours
}

func (w Whole) IsEmpty() bool {
	return len(w.Projects)+len(w.Others)+len(w.Caches)+len(w.Networks) == 0 && !w.HasACL && !w.HasPool
}

// Look changes nothing.
func (m *Manager) Look(ctx context.Context) (w Whole, err error) {
	var instances []struct {
		instance
		Project string `json:"project"` // a room of its own in Incus. We have only the usual one
	}
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/instances?recursion=1&all-projects=true", nil, &instances); err != nil {
		return w, err
	}
	ours := []string{}
	w.isOn = map[string]bool{}
	for _, i := range instances {
		isHidden := isHidden(i.Name) || strings.HasPrefix(i.Name, readyPrefix)
		switch isUsual := i.Project == "" || i.Project == "default"; {
		case !isUsual:
			w.Foreign = append(w.Foreign, i.Name)
			continue
		case isHidden:
			w.Others = append(w.Others, i.Name)
		case i.Config[imageKey] == "":
			w.Foreign = append(w.Foreign, i.Name)
			continue
		default: // also one that is not finished
			w.Projects = append(w.Projects, i.Name)
		}
		ours = append(ours, "/1.0/instances/"+i.Name)
		if w.isOn[i.Name] = i.Status == "Running"; w.isOn[i.Name] && !isHidden {
			w.Running = append(w.Running, i.Name)
		}
		if w.isOn[i.Name] && strings.HasPrefix(i.Name, functionsPrefix) {
			w.Functions = append(w.Functions, i.Name)
		}
	}
	var networks []struct {
		Name    string            `json:"name"`
		Managed bool              `json:"managed"`
		Config  map[string]string `json:"config"`
	}
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/networks?recursion=1", nil, &networks); err != nil {
		return w, err
	}
	for _, n := range networks {
		if n.Managed && strings.HasPrefix(n.Name, "vc-") && n.Config["security.acls"] == acl {
			w.Networks = append(w.Networks, n.Name)
		}
	}
	if w.HasACL, err = m.has(ctx, "/1.0/network-acls/"+acl, nil); err != nil {
		return w, err
	}
	var disk struct {
		UsedBy []string `json:"used_by"`
	}
	if w.HasPool, err = m.has(ctx, "/1.0/storage-pools/"+pool, &disk); err != nil {
		return w, err
	}
	for _, user := range disk.UsedBy {
		user, room, _ := strings.Cut(user, "?")
		if name, isCache := strings.CutPrefix(user, volumes+"/"+cachePrefix); isCache && !strings.Contains(room, "project=") {
			w.Caches = append(w.Caches, name)
			continue
		}
		isOurs := !strings.Contains(room, "project=") && slices.ContainsFunc(ours, func(one string) bool { return user == one || strings.HasPrefix(user, one+"/") })
		if !isOurs && !strings.HasPrefix(user, "/1.0/images/") { // Incus keeps these itself, and they go with the pool
			w.PoolUsers = append(w.PoolUsers, strings.TrimPrefix(user, "/1.0/"))
		}
	}
	for _, list := range []*[]string{&w.Projects, &w.Running, &w.Others, &w.Functions, &w.Caches, &w.Networks, &w.Foreign} {
		slices.Sort(*list)
	}
	return w, nil
}

func (m *Manager) has(ctx context.Context, path string, into any) (bool, error) {
	err := m.incus.call(ctx, http.MethodGet, path, nil, into)
	if isStatus(err, http.StatusNotFound) {
		return false, nil
	}
	return err == nil, err
}

// ShutDown stops these projects one after the other. One that does not end by itself is cut off.
func (m *Manager) ShutDown(ctx context.Context, names []string) (err error) {
	for _, name := range names {
		err = errors.Join(err, m.Stop(ctx, name))
	}
	return err
}

// StopRest is for what still runs of ours when the dashboard is off, such as a site that was being built.
func (m *Manager) StopRest(ctx context.Context) error {
	w, err := m.Look(ctx)
	if err != nil {
		return err
	}
	for _, name := range slices.Concat(w.Projects, w.Others) {
		if w.isOn[name] {
			err = errors.Join(err, m.shutDown(ctx, name))
		}
	}
	return err
}

// StartAll leaves out what is gone. What runs already is no error, because this can be the second try.
func (m *Manager) StartAll(ctx context.Context, names []string) (err error) {
	for _, name := range names {
		i, e := m.own(ctx, name)
		if errors.Is(e, ErrMissing) || e == nil && i.Status == "Running" {
			continue
		}
		if e == nil {
			e = m.Start(ctx, name)
		}
		err = errors.Join(err, e)
	}
	return err
}

// RemoveAll removes everything of ours, with all data. It can run again after it was cut off.
func (m *Manager) RemoveAll(ctx context.Context, each func(name string)) error {
	w, err := m.Look(ctx)
	if err != nil {
		return err
	}
	for _, name := range slices.Concat(w.Projects, w.Others) {
		each(name)
		err = errors.Join(err, m.remove(ctx, name))
	}
	for _, name := range w.Caches {
		err = errors.Join(err, m.ForgetCache(ctx, name))
	}
	if err != nil {
		return err // the rest is still in use
	}
	var paths []string
	for _, name := range w.Networks {
		paths = append(paths, networkPath(name))
	}
	if w.HasACL {
		paths = append(paths, "/1.0/network-acls/"+acl)
	}
	if w.HasPool && len(w.PoolUsers) == 0 {
		paths = append(paths, "/1.0/storage-pools/"+pool)
	}
	for _, path := range paths {
		if e := m.incus.call(ctx, http.MethodDelete, path, nil, nil); !isStatus(e, http.StatusNotFound) {
			err = errors.Join(err, e)
		}
	}
	return err
}

// IsThere says whether there is an Incus that could answer.
func IsThere(socket string) bool {
	_, err := os.Lstat(socket)
	return !errors.Is(err, os.ErrNotExist)
}
