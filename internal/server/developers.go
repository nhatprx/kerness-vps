package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"vps-control/internal/accounts"
	"vps-control/internal/backups"
	"vps-control/internal/domains"
	"vps-control/internal/project"
	"vps-control/internal/store"
)

// Developers are members who make projects of their own, up to their limits. What counts is what their projects may use,
// not what they do use, and also that of a project which is off.

var (
	errWorking = failure{http.StatusConflict, project.ErrBusy.Error()}
)

// changes are the projects that are being made, changed, published or deleted right now. What a new one shall have counts
// from the start, so that two requests at once cannot get more than one could.
type changes struct {
	checking sync.Mutex // held from reading the projects until the change is in of

	mu sync.Mutex
	of map[string]change // by project
}

type change struct {
	person string         // whose new project it is, or ""
	limits project.Limits // that it shall have, zero for other changes
}

// begin fails when there is something going on with the project already.
func (c *changes) begin(name string, one change) (release func(), ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, isBusy := c.of[name]; isBusy {
		return nil, false
	}
	if c.of == nil {
		c.of = map[string]change{}
	}
	c.of[name] = one
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.of, name)
	}, true
}

func (c *changes) get(name string) change {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.of[name]
}

func (c *changes) has(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, isBusy := c.of[name]
	return isBusy
}

func developer(p accounts.Person, _ *http.Request) bool { return p.IsOwner() || p.IsDeveloper() }
func ownProject(p accounts.Person, r *http.Request) bool {
	return p.Owns(r.PathValue("project"))
}

// hold keeps a project for one change, and asks the rule again. Since the first time, the project may have been deleted
// and made again by somebody else: the rest of a request can come slowly.
func (s *server) hold(r *http.Request, name string, allowed rule) (release func(), err error) {
	release, ok := s.changes.begin(name, change{})
	if !ok {
		return nil, errWorking
	}
	if err := s.mayStill(r, allowed); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (s *server) mayStill(r *http.Request, allowed rule) error {
	if now, ok := s.Accounts.Find(visitor(r).ID); !ok || !allowed(now, r) {
		return errNotAllowed
	}
	return s.keyMayStill(r)
}

// ownersOf names the person of each project. Without another one, it is the owner of the VPS.
func (s *server) ownersOf(list project.List) map[string]accounts.Person {
	people := s.Accounts.People()
	of := map[string]accounts.Person{}
	for _, one := range list.Projects {
		of[one.Name] = people[0]
		creating := s.changes.get(one.Name).person
		for _, p := range people[1:] {
			if slices.Contains(p.Own, one.Name) || p.ID == creating {
				of[one.Name] = p
			}
		}
	}
	return of
}

// used is what the projects of a person have together, except for one of them.
func (s *server) used(p accounts.Person, list project.List, except string) (sum accounts.Limits) {
	sizes := map[string]project.Limits{}
	for _, one := range list.Projects {
		if slices.Contains(p.Own, one.Name) {
			sizes[one.Name] = one.Limits
		}
	}
	s.changes.mu.Lock()
	for name, one := range s.changes.of {
		if now, isOwn := sizes[name]; isOwn || one.person == p.ID {
			sizes[name] = project.Limits{CPU: max(now.CPU, one.limits.CPU), MemoryGB: max(now.MemoryGB, one.limits.MemoryGB), DiskGB: max(now.DiskGB, one.limits.DiskGB)}
		}
	}
	s.changes.mu.Unlock()
	delete(sizes, except)
	for _, size := range sizes {
		sum.Projects++
		sum.CPU += size.CPU
		sum.MemoryGB += size.MemoryGB
		sum.DiskGB += size.DiskGB
	}
	return sum
}

// fits says why the limits of a person do not allow a project of this size. now is what the project has already: less
// than that, or the same, is always allowed, also when the owner has lowered the limits below it.
func fits(most, others accounts.Limits, now, next project.Limits) error {
	for _, one := range []struct {
		what                    string
		most, others, now, next int
	}{
		{"CPU cores", most.CPU, others.CPU, now.CPU, next.CPU},
		{"GB of RAM", most.MemoryGB, others.MemoryGB, now.MemoryGB, next.MemoryGB},
		{"GB of disk", most.DiskGB, others.DiskGB, now.DiskGB, next.DiskGB},
	} {
		if one.next > one.now && one.next > one.most-one.others { // a difference, because a request can name any number
			return badRequest(fmt.Sprintf("Your projects can have %d %s together, and %d are free for this one", one.most, one.what, max(0, one.most-one.others)))
		}
	}
	return nil
}

// createOwn makes a project that belongs to the member who asks for it.
func (s *server) createOwn(r *http.Request, name, image string, limits project.Limits) (note string, err error) {
	note, releaseName, err := s.newName(r, name)
	isTaken := errors.Is(err, errNameTaken)
	if err != nil && !isTaken {
		return "", err
	}
	defer releaseName()
	release, err := s.reserveNew(r, name, limits, isTaken)
	if err != nil {
		return "", err
	}
	defer release()
	ctx, person := context.WithoutCancel(r.Context()), visitor(r).ID
	if err := s.forgetMissing(ctx, name); err != nil {
		return "", err
	}
	if err := s.Projects.Create(ctx, name, image, limits); err != nil {
		return "", err
	}
	// Only now, so that nobody gets a right on a project that they did not make.
	if err := s.PoolAccess.Share(ctx, []string{name}, func() error { return s.Accounts.Give(person, name) }); err != nil {
		s.event(r, store.Alert, "The new project "+name+" belongs to you, because it could not be given to its developer: "+err.Error(), false)
		return "", fmt.Errorf("The project was made, but it could not be given to you. Tell the owner of the VPS: %w", err)
	}
	return note, nil
}

// reserveNew refuses a name that would bring something of a former project with it. isRefused is for one that has another
// use, which is said only after the limits.
func (s *server) reserveNew(r *http.Request, name string, limits project.Limits, isRefused bool) (release func(), err error) {
	s.changes.checking.Lock()
	defer s.changes.checking.Unlock()
	list, err := s.Projects.List(r.Context())
	if err != nil {
		return nil, err
	}
	p, ok := s.Accounts.Find(visitor(r).ID)
	if !ok || !p.IsDeveloper() {
		return nil, errNotAllowed
	}
	sum := s.used(p, list, "")
	if sum.Projects >= p.Limits.Projects {
		return nil, badRequest(fmt.Sprintf("You can have %d projects, and you have %d", p.Limits.Projects, sum.Projects))
	}
	if limits.CPU < 1 || limits.MemoryGB < 1 || limits.DiskGB < 1 { // a negative number would make room for others
		return nil, badRequest("Choose CPU, RAM and disk")
	}
	if err := fits(p.Limits, sum, project.Limits{}, limits); err != nil {
		return nil, err
	}
	// The copies outside the VPS go by the name, and those of a new project would push out the old ones.
	saved, err := s.Backups.State(r.Context())
	if err != nil {
		return nil, err
	}
	isTaken := func(name string) bool {
		return list.Has(name) || s.hasNames(name) || s.Apps.Exists(name) || s.PoolAccess.mayHaveKeys(name) ||
			slices.ContainsFunc(saved.Items, func(i backups.Item) bool { return i.Kind == "project" && i.Name == name })
	}
	if !isRefused && !isTaken(name) {
		if release, ok := s.changes.begin(name, change{p.ID, limits}); ok {
			return release, nil
		}
	}
	return nil, s.nameTaken(name, isTaken)
}

// nameTaken suggests a name whose address is free too, as far as the VPS knows. It does not say why the first one is
// taken: that may be about somebody else.
func (s *server) nameTaken(name string, isTaken func(string) bool) error {
	base, names := s.Domains.Base(), s.Domains.Taken()
	for i := 2; i < 100; i++ {
		end := fmt.Sprintf("-%d", i)
		next := strings.TrimRight(name[:min(len(name), project.MaxName-len(end))], "-") + end
		if isTaken(next) || s.changes.has(next) || domains.IsReserved(next) || s.StaticSites.Exists(next) || slices.Contains(names, next+"."+base) {
			continue
		}
		return conflict("The name %s is taken. %s is free", name, next)
	}
	return conflict("The name %s is taken. Choose another one", name)
}

// configureOwn changes a project within the limits of the member whose it is.
func (s *server) configureOwn(r *http.Request, name string, limits project.Limits) error {
	release, err := s.reserveSize(r, name, limits)
	if err != nil {
		return err
	}
	defer release()
	return s.Projects.Configure(context.WithoutCancel(r.Context()), name, limits)
}

func (s *server) reserveSize(r *http.Request, name string, limits project.Limits) (release func(), err error) {
	s.changes.checking.Lock()
	defer s.changes.checking.Unlock()
	list, err := s.Projects.List(r.Context())
	if err != nil {
		return nil, err
	}
	p, ok := s.Accounts.Find(visitor(r).ID)
	if !ok || !p.Owns(name) {
		return nil, errNotAllowed
	}
	now, ok := find(list, name)
	if !ok {
		return nil, project.ErrMissing
	}
	if err := fits(p.Limits, s.used(p, list, name), now.Limits, limits); err != nil {
		return nil, err
	}
	release, ok = s.changes.begin(name, change{limits: limits})
	if !ok {
		return nil, errWorking
	}
	return release, nil
}

// myLimits tells a member what they can have and what they use, which is nil while Incus does not answer.
func (s *server) myLimits(ctx context.Context, p accounts.Person) (most, used *accounts.Limits) {
	if p.IsOwner() {
		return nil, nil
	}
	if p.MustChoosePassword() {
		return &p.Limits, nil
	}
	if !p.IsDeveloper() && len(p.Own) == 0 {
		return &p.Limits, &accounts.Limits{}
	}
	list, err := s.Projects.List(ctx)
	if err != nil {
		return &p.Limits, nil
	}
	sum := s.used(p, list, "")
	return &p.Limits, &sum
}

func (s *server) setLimits(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in accounts.Limits
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p, err := s.member(r)
	if err != nil {
		return nil, err
	}
	if err := s.Accounts.SetLimits(p.ID, in); err != nil {
		return nil, err
	}
	s.requests.checkAgain()
	s.event(r, store.Auth, fmt.Sprintf("Set the limits of %s: %d projects, %d CPU cores, %d GB of RAM, %d GB of disk", p.Name, in.Projects, in.CPU, in.MemoryGB, in.DiskGB), true)
	return nil, nil
}
