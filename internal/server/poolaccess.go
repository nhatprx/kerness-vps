package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"vps-control/internal/accounts"
	"vps-control/internal/pool"
	"vps-control/internal/project"
)

// PoolAccess decides which projects can use Agent Pool. Its accounts are the owner's alone, and everybody who can open a
// project can read the key in its files. So:
//
//   - A project that can reach Agent Pool has a key that works, and no members.
//   - A key ends together with the switch, and with the project.
//   - A project made from a snapshot or a copy may have the key of the first one in its files. That key stays, or making the
//     copy would stop the programs of the first project. Instead, the new project cannot get members until the key has ended.
//
// What cannot be done at once, because Agent Pool is off or Incus does not answer, is done later by Run.
type PoolAccess struct {
	parts PoolAccessParts

	mu   sync.Mutex // one change at a time, also of the rights on projects
	keys poolKeys

	isRestoring bool   // the files of Agent Pool are being replaced
	isUnsure    bool   // the projects have to be looked at, whatever keys says
	told        string // the last failure in the events
	toldAt      time.Time
}

type PoolAccessParts struct {
	Store    PoolAccessStore
	Projects Projects
	Pool     Pool
	Accounts *accounts.Manager
	// HasData is false when Agent Pool was never used, or everything was deleted. Then it has no keys either.
	HasData func() bool
	Notice  func(message string, ok bool)
}

type PoolAccessStore interface {
	PoolAccess(value any) error
	SetPoolAccess(value any) error
}

type keyState string

const (
	keyWorks  keyState = "works"  // or is just being made
	keyEnding keyState = "ending" // has to be taken back, and may work until then
	keyEnded  keyState = "ended"  // but it can come back with a backup of Agent Pool, so its name is not forgotten
)

// poolKeys never contains a key itself.
type poolKeys struct {
	Of map[string]keyState `json:"of"` // by project
	// In names the projects whose keys may be in the files of another one. That stays when the other one is deleted: there
	// may be a copy of it outside the VPS.
	In map[string][]string `json:"in"`
	// CameBack says that Agent Pool's files are from a backup. So it may have keys that this VPS did not make, until endAll is
	// done. As long as that is so, no key counts as ended: whoever can read it may have one of another project too.
	CameBack bool `json:"cameBack"`
}

func (k poolKeys) mayWork(project string) bool {
	return k.Of[project] == keyWorks || k.Of[project] == keyEnding
}

func (k poolKeys) add(in string, of ...string) {
	all := slices.Concat(k.In[in], of)
	slices.Sort(all)
	if all = slices.Compact(all); len(all) > 0 {
		k.In[in] = all
	}
}

func (k poolKeys) remove(in string, of ...string) {
	left := slices.DeleteFunc(slices.Clone(k.In[in]), func(name string) bool { return slices.Contains(of, name) })
	if k.In[in] = left; len(left) == 0 {
		delete(k.In, in)
	}
}

func NewPoolAccess(parts PoolAccessParts) (*PoolAccess, error) {
	a := &PoolAccess{parts: parts, isUnsure: true}
	err := parts.Store.PoolAccess(&a.keys)
	if a.keys.Of == nil {
		a.keys.Of = map[string]keyState{}
	}
	if a.keys.In == nil {
		a.keys.In = map[string][]string{}
	}
	return a, err
}

func conflict(format string, args ...any) error {
	return failure{http.StatusConflict, fmt.Sprintf(format, args...)}
}

// projectKeys starts the names of the keys in Agent Pool that belong to projects.
const projectKeys = "project "

func keyOfProject(name string) string { return projectKeys + name }

// isReserved is about the name of a key for a device. Agent Pool drops spaces around it, in the sense of JavaScript.
func isReserved(name string) bool {
	name = strings.TrimFunc(name, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
	return strings.HasPrefix(strings.ToLower(name), projectKeys)
}

func (a *PoolAccess) save() error {
	if err := a.parts.Store.SetPoolAccess(a.keys); err != nil {
		return fmt.Errorf("Could not save which instances have a key for Agent Pool: %w", err)
	}
	return nil
}

// note is save for where the work has to go on all the same. What is in memory counts until the next start.
func (a *PoolAccess) note() {
	if err := a.save(); err != nil {
		log.Print(err)
	}
}

func (a *PoolAccess) ended(name string) error {
	a.keys.Of[name] = keyEnded
	for in := range maps.Clone(a.keys.In) {
		a.keys.remove(in, name)
	}
	return a.save()
}

// end takes a key back. When that fails, Run goes on trying.
func (a *PoolAccess) end(ctx context.Context, name string) error {
	if !a.keys.CameBack && !a.parts.HasData() {
		return a.ended(name)
	}
	if a.keys.Of[name] != keyEnding { // before the try, which may be cut off
		a.keys.Of[name] = keyEnding
		a.note()
	}
	switch {
	case a.isRestoring:
		return pool.ErrOff
	case a.keys.CameBack:
		return a.endAll(ctx)
	}
	if err := a.parts.Pool.RemoveKey(ctx, keyOfProject(name)); err != nil {
		return err
	}
	return a.ended(name)
}

// endAll takes back the keys of all projects that came with a backup of Agent Pool, also of those that this VPS has never
// heard of: the files of one of them may come later, under another name.
func (a *PoolAccess) endAll(ctx context.Context) error {
	names, err := a.parts.Pool.Keys(ctx)
	if err != nil {
		return err
	}
	for _, key := range names {
		if strings.HasPrefix(key, projectKeys) {
			if err := a.parts.Pool.RemoveKey(ctx, key); err != nil {
				return err
			}
		}
	}
	for name := range a.keys.Of {
		a.keys.Of[name] = keyEnded
	}
	clear(a.keys.In)
	a.keys.CameBack = false
	return a.save()
}

// explain says what is left when a key could not be taken back. That Agent Pool is off is no failure: no key works then.
func (a *PoolAccess) explain(name string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pool.ErrOff):
		a.parts.Notice("The Agent Pool key of the instance "+name+" ends as soon as Agent Pool runs again", true)
		return nil
	}
	return fmt.Errorf("The instance %s cannot reach Agent Pool any more, but its key could not be ended yet. The VPS goes on trying: %w", name, err)
}

// membersOf are the people besides the owner with any right on a project. Those who are disabled count too.
func (a *PoolAccess) membersOf(name string) (names []string) {
	for _, p := range a.parts.Accounts.People() {
		if _, has := p.Rights[name]; has {
			names = append(names, p.Name)
		}
	}
	return names
}

func find(list project.List, name string) (project.Project, bool) {
	at := slices.IndexFunc(list.Projects, func(p project.Project) bool { return p.Name == name })
	if at < 0 {
		return project.Project{}, false
	}
	return list.Projects[at], true
}

// Use turns Agent Pool on or off for a project. The key is new each time, and nobody can see it again later.
func (a *PoolAccess) Use(ctx context.Context, name string, on bool) (key string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !on {
		if err := a.parts.Projects.SetPool(ctx, name, false); err != nil {
			return "", err
		}
		return "", a.explain(name, a.end(ctx, name))
	}
	list, err := a.parts.Projects.List(ctx)
	if err != nil {
		return "", err
	}
	now, ok := find(list, name)
	if !ok {
		return "", project.ErrMissing
	}
	if members := a.membersOf(name); len(members) > 0 {
		return "", conflict("Agent Pool is for your own accounts, and everybody who can open an instance can read its key. First take the permission for %s from %s", name, strings.Join(members, ", "))
	}
	// This also finds out whether Agent Pool runs, before anything has changed.
	if a.keys.CameBack {
		err = a.endAll(ctx)
	} else {
		err = a.parts.Pool.RemoveKey(ctx, keyOfProject(name))
	}
	if err != nil {
		return "", err
	}
	if err := a.ended(name); err != nil { // projects made from this one have the old key
		return "", err
	}
	a.keys.Of[name] = keyWorks
	if err := a.save(); err != nil {
		return "", errors.Join(err, a.ended(name))
	}
	if !now.Pool {
		if err := a.parts.Projects.SetPool(ctx, name, true); err != nil {
			return "", errors.Join(err, a.ended(name))
		}
	}
	key, err = a.parts.Pool.AddKey(ctx, keyOfProject(name), nil)
	if err != nil { // it may have been made all the same
		_ = a.end(ctx, name)
		if a.parts.Projects.SetPool(ctx, name, false) != nil {
			a.isUnsure = true
		}
		return "", err
	}
	return key, nil
}

// Share runs give, which gives somebody rights on these projects, unless that also gave them the owner's accounts.
func (a *PoolAccess) Share(ctx context.Context, projects []string, give func() error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	list, err := a.parts.Projects.List(ctx)
	if err != nil {
		return err
	}
	for _, name := range projects {
		now, ok := find(list, name)
		if !ok { // or a later project of that name would be shared by surprise
			return badRequest("There is no instance named " + name)
		}
		of := slices.DeleteFunc(slices.Clone(a.keys.In[name]), func(one string) bool { return !a.keys.mayWork(one) })
		switch {
		case now.Pool || a.keys.Of[name] == keyWorks:
			return conflict("The instance %s uses Agent Pool, which is for your own accounts. Everybody who can open the instance can read its key. Turn Agent Pool off in the instance first", name)
		case a.keys.Of[name] == keyEnding:
			return conflict("The instance %s may have a key for Agent Pool in its files that still works. The VPS ends it as soon as Agent Pool runs. Turn that on for a moment and try again, or choose Delete everything there", name)
		case len(of) > 0:
			first := strings.Join(of, " and ")
			return conflict("The instance %s was made from a copy of %s, so it may have a key for Agent Pool in its files that still works. Turn Agent Pool off in %s first. After that, you can turn it on there again with a new key", name, first, first)
		}
	}
	return give()
}

// mayHaveKeys says whether a new project of this name would be taken for one with a key for Agent Pool that still works.
func (a *PoolAccess) mayHaveKeys(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.keys.mayWork(name) || slices.ContainsFunc(a.keys.In[name], a.keys.mayWork)
}

// Gone is for a project that was deleted.
func (a *PoolAccess) Gone(ctx context.Context, name string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.keys.mayWork(name) {
		return nil
	}
	return a.explain(name, a.end(ctx, name))
}

// suspect is about the key of a project whose files came from outside the VPS, and perhaps from an old one. If Agent Pool came
// back from there too, or still does, the key works again, and this VPS has never heard of it.
func (a *PoolAccess) suspect(ctx context.Context, name string) {
	if a.keys.Of[name] != "" {
		return
	}
	if !a.keys.CameBack {
		a.keys.Of[name] = keyEnded
		a.note()
	} else if err := a.end(ctx, name); err != nil {
		log.Printf("The Agent Pool key of the instance %s has not ended yet: %v", name, err)
	}
}

// CameBack is for a project from a copy outside the VPS, under its own name.
func (a *PoolAccess) CameBack(ctx context.Context, name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.suspect(ctx, name)
}

// AllCameBack is for whatever there was outside the VPS.
func (a *PoolAccess) AllCameBack(ctx context.Context) {
	if list, err := a.parts.Projects.List(ctx); err == nil {
		for _, p := range list.Projects {
			a.CameBack(ctx, p.Name)
		}
	}
	a.Check(ctx) // people came back too
}

// Copy runs work, which makes the project as from a snapshot of name, or from its copy outside the VPS. Whose keys it may
// have is noted before there are any files.
func (a *PoolAccess) Copy(ctx context.Context, name, as string, isFromOutside bool, work func() error) error {
	added, err := a.inherit(ctx, name, as, isFromOutside)
	if err != nil {
		return err
	}
	if err = work(); err == nil || len(added) == 0 {
		return err
	}
	// Clearing up after a failure can fail too. Then the project is there, with its files.
	if list, lost := a.parts.Projects.List(ctx); lost == nil && !list.Has(as) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.keys.remove(as, added...)
		a.note()
	}
	return err
}

func (a *PoolAccess) inherit(ctx context.Context, name, as string, isFromOutside bool) (added []string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	list, err := a.parts.Projects.List(ctx)
	if err != nil {
		return nil, err
	}
	if list.Has(as) { // it has nothing to do with this, and the copy may wait for a long time before it is refused
		return nil, badRequest("An instance with this name already exists")
	}
	if isFromOutside {
		a.suspect(ctx, name)
	}
	of := slices.Clone(a.keys.In[name])
	if a.keys.mayWork(name) {
		of = append(of, name)
	}
	added = slices.DeleteFunc(of, func(one string) bool { return slices.Contains(a.keys.In[as], one) })
	if len(added) == 0 {
		return nil, nil
	}
	a.keys.add(as, added...)
	return added, a.save()
}

// Erased follows Delete everything: all keys are gone, so the switches of the projects are of no use.
func (a *PoolAccess) Erased(ctx context.Context) {
	a.mu.Lock()
	for name := range a.keys.Of {
		a.keys.Of[name] = keyEnded
	}
	clear(a.keys.In)
	a.keys.CameBack, a.isUnsure = false, true
	a.note()
	a.mu.Unlock()
	a.Check(ctx)
}

// Restore runs work, which brings the files of Agent Pool back from a backup, and calls begins right before the first one
// changes. With them come keys that had ended, and people may have read those in the meantime. So no key is trusted, and
// the owner turns Agent Pool on again in the projects that need it. Only when work is sure that all files are still the old
// ones, it calls undo. What was turned off or deleted meanwhile, Check finds afterwards.
func (a *PoolAccess) Restore(ctx context.Context, work func(begins func() (undo func())) error) error {
	err := work(func() func() {
		list, _ := a.parts.Projects.List(ctx) // on a new VPS, the names of the keys may not be known
		a.mu.Lock()
		defer a.mu.Unlock()
		before, cameBack := maps.Clone(a.keys.Of), a.keys.CameBack
		for _, p := range list.Projects {
			before[p.Name] = a.keys.Of[p.Name]
		}
		for name := range before {
			a.keys.Of[name] = keyEnding
		}
		a.keys.CameBack, a.isRestoring, a.isUnsure = true, true, true
		a.note()
		return func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			for name, state := range before {
				if a.keys.Of[name] = state; state == "" {
					delete(a.keys.Of, name)
				}
			}
			a.keys.CameBack = cameBack
			a.note()
		}
	})
	a.mu.Lock()
	a.isRestoring = false
	a.mu.Unlock()
	a.Check(ctx)
	return err
}

// Import takes over which projects had keys on the VPS that a backup is from.
func (a *PoolAccess) Import(ctx context.Context, backup PoolAccessStore) error {
	var old poolKeys
	if err := backup.PoolAccess(&old); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for name := range old.Of {
		a.suspect(ctx, name)
	}
	for in, of := range old.In {
		a.keys.add(in, slices.DeleteFunc(of, func(name string) bool { return a.keys.Of[name] == keyWorks })...)
	}
	a.isUnsure = true // people came back too, and some may have rights on a project that uses Agent Pool now
	return a.save()
}

const (
	checkEvery = time.Minute
	// endEvery is for keys that have to end. Agent Pool may start at any moment, and they work from then on.
	endEvery = time.Second
	// tellEvery is for the events. Agent Pool itself writes the text of a failure, and could have another one each time.
	tellEvery = time.Hour
)

// Run does what could not be done at once, and notices what was changed without the dashboard.
func (a *PoolAccess) Run(ctx context.Context) {
	tick := time.NewTicker(endEvery)
	defer tick.Stop()
	var last time.Time
	for {
		if last.IsZero() || time.Since(last) >= checkEvery || a.canEnd() {
			last = time.Now()
			a.Check(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *PoolAccess) canEnd() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return (a.keys.CameBack || slices.Contains(slices.Collect(maps.Values(a.keys.Of)), keyEnding)) && a.parts.Pool.IsOn()
}

// Check makes true again what is said at PoolAccess.
func (a *PoolAccess) Check(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.isRestoring { // Agent Pool is off, and Restore looks at everything when it is done
		return
	}
	err := a.check(ctx)
	if err == nil {
		a.told = ""
	} else if text := err.Error(); text != a.told && time.Since(a.toldAt) >= tellEvery && ctx.Err() == nil {
		a.told, a.toldAt = text, time.Now()
		a.parts.Notice("A key for Agent Pool that has to end may still work. The VPS goes on trying: "+text, false)
	}
}

func (a *PoolAccess) check(ctx context.Context) (failed error) {
	end := func(name string) {
		if err := a.end(ctx, name); err != nil && !errors.Is(err, pool.ErrOff) {
			failed = errors.Join(failed, err)
		}
	}
	if a.keys.CameBack {
		if err := a.endAll(ctx); err != nil && !errors.Is(err, pool.ErrOff) {
			failed = err
		}
	} else {
		for name, state := range maps.Clone(a.keys.Of) { // needs no answer of Incus
			if state == keyEnding {
				end(name)
			}
		}
	}
	if !a.isUnsure && !slices.Contains(slices.Collect(maps.Values(a.keys.Of)), keyWorks) {
		return failed
	}
	list, err := a.parts.Projects.List(ctx)
	if err != nil { // it starts together with the dashboard, and other pages show when it does not
		return failed
	}
	a.isUnsure = false
	// People who came back with a backup may have rights on a project with a key of another one.
	for in, of := range maps.Clone(a.keys.In) {
		members := a.membersOf(in)
		if _, exists := find(list, in); !exists || len(members) == 0 {
			continue
		}
		for _, name := range of {
			if a.keys.Of[name] == keyWorks {
				a.parts.Notice("Ended the Agent Pool key of the instance "+name+": it may be in the files of "+in+", which "+strings.Join(members, ", ")+" can open", false)
				end(name)
			}
		}
	}
	for _, p := range list.Projects {
		why := ""
		switch members := strings.Join(a.membersOf(p.Name), ", "); {
		case p.Busy != nil: // it may be coming back from a snapshot, which has other settings for a moment
			a.isUnsure = true
			continue
		case p.Pool && members != "":
			why = members + " can open the instance"
		case p.Pool && a.keys.Of[p.Name] != keyWorks:
			why = "its key has ended"
		case p.Pool:
			continue
		}
		if why != "" {
			if err := a.parts.Projects.SetPool(ctx, p.Name, false); err != nil {
				a.isUnsure = true
				failed = errors.Join(failed, fmt.Errorf("Could not turn off Agent Pool in the instance %s: %w", p.Name, err))
			} else {
				a.parts.Notice("Turned off Agent Pool in the instance "+p.Name+", because "+why+". When you turn it on again, its programs need the new key", false)
			}
		}
		if a.keys.Of[p.Name] == keyWorks {
			end(p.Name)
		}
	}
	for name, state := range maps.Clone(a.keys.Of) {
		if _, exists := find(list, name); state == keyWorks && !exists { // deleted without the dashboard
			end(name)
		}
	}
	return failed
}
