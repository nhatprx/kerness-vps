package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"vps-control/internal/accounts"
	"vps-control/internal/backups"
	"vps-control/internal/domains"
	"vps-control/internal/project"
	"vps-control/internal/sites"
	"vps-control/internal/siteserver"
	"vps-control/internal/store"
	"vps-control/internal/traffic"
)

// Static sites belong to people as projects do. A site counts as one of their projects, and with its disk.

var errSiteWorking = failure{http.StatusConflict, "The instance is busy. Wait until it is done, then try again"}

func ownSite(p accounts.Person, r *http.Request) bool { return p.OwnsSite(r.PathValue("name")) }

func onSite(right accounts.Right) rule {
	return func(p accounts.Person, r *http.Request) bool { return p.MaySite(right, r.PathValue("name")) }
}

// siteManager is for what decides about the content of a site. Its logs can say more than the site does.
var siteManager = onSite(accounts.Manage)

func mayPublishSite(p accounts.Person, name string) bool {
	return p.OwnsSite(name) || p.IsDeveloper() && p.MaySite(accounts.Manage, name)
}

func sitePublisher(p accounts.Person, r *http.Request) bool {
	return mayPublishSite(p, r.PathValue("name"))
}

// holdSite is hold for a site.
func (s *server) holdSite(r *http.Request, allowed rule) (release func(), err error) {
	release, err = s.hold(r, r.PathValue("name"), allowed)
	if err == errWorking {
		err = errSiteWorking
	}
	return release, err
}

// changeSite keeps the site for one change, and asks the rule again.
func (s *server) changeSite(r *http.Request, label string, work func(ctx context.Context, name string) error) (any, error) {
	release, err := s.holdSite(r, siteManager)
	if err != nil {
		return nil, err
	}
	defer release()
	name := r.PathValue("name")
	return nil, appError(r, s.logged(r, label+" "+name, func(ctx context.Context) error { return work(ctx, name) }))
}

// makeSite adds a site that belongs to whoever asks for it. isRefused is as for reserveName.
func (s *server) makeSite(ctx context.Context, r *http.Request, in siteInput, isRefused bool) error {
	release, err := s.reserveSite(r, in.Name, isRefused)
	if err != nil {
		return err
	}
	defer release()
	if !s.StaticSites.Exists(in.Name) { // perhaps of one that a backup knew
		if err := errors.Join(s.Accounts.ForgetSite(in.Name), s.Stats.Forget(traffic.OfSite, in.Name), s.AgentKeys.ForgetProject(in.Name)); err != nil {
			return err
		}
	}
	if err := s.StaticSites.Create(asVisitor(ctx, r), in.Config, in.Env); err != nil {
		return err
	}
	p := visitor(r)
	if p.IsOwner() {
		return nil
	}
	if err := s.Accounts.GiveSite(p.ID, in.Name); err != nil {
		s.event(r, store.Alert, "The new static site "+in.Name+" belongs to you, because it could not be given to its developer: "+err.Error(), false)
		return failure{http.StatusBadGateway, "The instance was made, but it could not be given to you. Tell the owner of the VPS"}
	}
	s.requests.checkAgain()
	return nil
}

// reserveSite keeps the name of a new site. A developer also needs room for it.
func (s *server) reserveSite(r *http.Request, name string, isRefused bool) (release func(), err error) {
	s.changes.checking.Lock()
	defer s.changes.checking.Unlock()
	list, err := s.Projects.List(r.Context())
	if err != nil {
		return nil, err
	}
	p, ok := s.Accounts.Find(visitor(r).ID)
	switch {
	case !ok || !p.IsOwner() && !p.IsDeveloper():
		return nil, errNotAllowed
	case p.IsOwner():
		if isRefused {
			return nil, errNameTaken
		}
		if release, ok = s.changes.begin(name, change{}); !ok {
			return nil, errSiteWorking
		}
		return release, nil
	}
	if err := s.hasRoom(p, list, project.Limits{DiskGB: 1}); err != nil {
		return nil, err
	}
	return s.reserveName(r.Context(), name, list, change{person: p.ID, isSite: true, limits: project.Limits{DiskGB: 1}}, isRefused)
}

// hasRoom says why a person can have no other project or site of this size.
func (s *server) hasRoom(p accounts.Person, list project.List, size project.Limits) error {
	sum := s.used(p, list, thing{})
	if sum.Projects >= p.Limits.Projects {
		return badRequest(fmt.Sprintf("You can have %d instances together, and you have %d", p.Limits.Projects, sum.Projects))
	}
	return fits(p.Limits, sum, project.Limits{}, size)
}

// reserveName refuses a name that would bring a developer something of a former project, site or function. isRefused is for one
// that has another use, which is said only after the limits.
func (s *server) reserveName(ctx context.Context, name string, list project.List, one change, isRefused bool) (release func(), err error) {
	// The copies outside the VPS go by the name, and those of a new project would push out the old ones.
	saved, err := s.Backups.State(ctx)
	if err != nil {
		return nil, err
	}
	isTaken := func(name string) bool {
		return list.Has(name) || s.StaticSites.Exists(name) || s.Functions.Exists(name) || s.hasNames(name) || s.Apps.Exists(name) || s.PoolAccess.mayHaveKeys(name) ||
			slices.ContainsFunc(saved.Items, func(i backups.Item) bool { return i.Kind == "project" && i.Name == name })
	}
	if !isRefused && !isTaken(name) {
		if release, ok := s.changes.begin(name, one); ok {
			return release, nil
		}
	}
	return nil, s.nameTaken(name, isTaken)
}

// roomForSite is how many bytes a site may take, or a negative number for no limit. Like a project, it can always stay as
// large as it is. A project that is made while the files of a site come in is not seen here, so the two can go over the
// limit by one deployment.
func (s *server) roomForSite(ctx context.Context, name string) (int64, error) {
	p := s.Accounts.SiteOwner(name)
	if one := s.changes.get(name); one.isSite { // is being made, and given only after that
		if maker, ok := s.Accounts.Find(one.person); ok {
			p = maker
		}
	}
	if p.IsOwner() {
		return -1, nil
	}
	list, err := s.Projects.List(ctx)
	if err != nil {
		return 0, err
	}
	free := p.Limits.DiskGB - s.used(p, list, thing{name, true}).DiskGB
	for _, one := range s.StaticSites.List() {
		if one.Name == name {
			free = max(free, one.DiskGB)
		}
	}
	return int64(free) << 30, nil
}

// siteView is a site with its person and its automatic name.
type siteView struct {
	sites.View
	Owner    string `json:"owner"` // as of a project
	Address  string `json:"address"`
	IsPublic bool   `json:"isPublic"`
	// Progress is nil once the address works.
	Progress   *domains.Progress `json:"progress,omitempty"`
	CanManage  bool              `json:"canManage"`
	CanPublish bool              `json:"canPublish"`
}

// siteFor leaves out what p may not see of a site. ok is false when that is all of it.
func (s *server) siteFor(p accounts.Person, one sites.View) (v siteView, ok bool) {
	owner := s.Accounts.SiteOwner(one.Name)
	isTheirs := owner.ID == p.ID
	if making := s.changes.get(one.Name); making.isSite && making.person == p.ID { // before they have the right
		owner, isTheirs = p, true
	}
	if !isTheirs && !p.MaySite(accounts.View, one.Name) {
		return v, false
	}
	v = siteView{View: one, CanManage: isTheirs || p.MaySite(accounts.Manage, one.Name), CanPublish: isTheirs || mayPublishSite(p, one.Name)}
	if isTheirs || p.IsOwner() {
		v.Owner = owner.Name
	}
	if !v.CanManage { // as with the app of a project: only the state, and nothing about the code
		v.Config = sites.Config{Name: one.Name}
		v.Env, v.Key, v.Error = []string{}, "", ""
		v.Deployments = slices.Clone(one.Deployments)
		for i := range v.Deployments {
			d := &v.Deployments[i]
			d.Commit, d.Message, d.Error = "", "", ""
		}
	}
	return v, true
}

func (s *server) setSiteRights(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in map[string]accounts.Right
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	p, err := s.member(r)
	if err != nil {
		return nil, err
	}
	var given []string
	for name, right := range in {
		if _, had := p.SiteRights[name]; !had && !s.StaticSites.Exists(name) { // or a later one of that name would be shared by surprise
			return nil, badRequest("There is no static site named " + name)
		}
		given = append(given, fmt.Sprintf("%s (%s)", name, right))
	}
	if err := s.Accounts.SetSiteRights(p.ID, in); err != nil {
		return nil, err
	}
	s.requests.checkAgain()
	slices.Sort(given)
	text := strings.Join(given, ", ")
	if text == "" {
		text = "none"
	}
	s.event(r, store.Auth, "Set the permissions of "+p.Name+" on static sites: "+text, true)
	return nil, nil
}

// checkName comes before a new name gets into the events.
func checkName(name string, otherwise error) error {
	if !siteserver.ValidName.MatchString(name) { // projects have the same rule
		return otherwise
	}
	return nil
}
