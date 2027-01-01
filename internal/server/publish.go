package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"vps-control/internal/accounts"
	"vps-control/internal/apps"
	"vps-control/internal/domains"
	"vps-control/internal/project"
	"vps-control/internal/sites"
)

type publicPort struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
	// Progress is nil once the address works.
	Progress *domains.Progress `json:"progress,omitempty"`
}

// projectView is a project with its person and its automatic names.
type projectView struct {
	project.Project
	Owner       string       `json:"owner"`
	Address     string       `json:"address"`
	IsPublic    bool         `json:"isPublic"`
	PublicPorts []publicPort `json:"publicPorts"`
	CanPublish  bool         `json:"canPublish"`
	App         *appSummary  `json:"app"` // nil for an empty machine
}

// appSummary is what a list says about an app. Nothing in it is a secret: people who may only look see it too.
type appSummary struct {
	State   apps.State `json:"state"` // of the newest deployment, "" if there is none
	IsLive  bool       `json:"isLive"`
	IsDraft bool       `json:"isDraft"`
	Port    int        `json:"port"`
	Error   string     `json:"error"` // what went wrong in general. The rest is for those who manage the app
}

func (s *server) summaryOf(name string) *appSummary {
	a := s.Apps.Get(name)
	if a.Repository == "" {
		return nil
	}
	sum := &appSummary{IsLive: a.Live > 0, IsDraft: a.Draft, Port: a.Port}
	if len(a.Deployments) > 0 {
		sum.State = a.Deployments[0].State
	}
	if a.Error != "" {
		sum.Error = "The VPS cannot look for new commits"
	}
	return sum
}

type projectList struct {
	Projects []projectView    `json:"projects"`
	Capacity project.Capacity `json:"capacity"`
	Images   []project.Image  `json:"images"`
}

// viewProjects leaves out what p may not see: also whose the other projects are.
func (s *server) viewProjects(p accounts.Person, list project.List) projectList {
	out := projectList{Projects: []projectView{}, Images: list.Images}
	if p.IsOwner() {
		out.Capacity = list.Capacity // is about the VPS
	}
	names := s.Domains.State()
	owners := s.ownersOf(list)
	for _, one := range list.Projects {
		owner := owners[one.Name]
		if !p.May(accounts.View, one.Name) && owner.ID != p.ID { // a new project is theirs before they have the right
			continue
		}
		v := projectView{Project: one, PublicPorts: []publicPort{}, CanPublish: mayPublish(p, one.Name), App: s.summaryOf(one.Name)}
		if p.IsOwner() || owner.ID == p.ID {
			v.Owner = owner.Name
		}
		v.Address, v.IsPublic = s.Domains.AddressOf(domains.Domain{Project: one.Name})
		for _, d := range names.Domains {
			if d.Project == one.Name && d.Automatic != "" {
				v.PublicPorts = append(v.PublicPorts, publicPort{d.Port, d.Name, progressOf(names, d.Name)})
			}
		}
		out.Projects = append(out.Projects, v)
	}
	return out
}

// mayPublish leaves out members without limits, who never could put anything on the internet.
func mayPublish(p accounts.Person, name string) bool {
	return p.Owns(name) || p.IsDeveloper() && p.May(accounts.Manage, name)
}

func publisher(p accounts.Person, r *http.Request) bool { return mayPublish(p, r.PathValue("project")) }

type published struct {
	Address string `json:"address"`
}

func (s *server) publishProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	d, release, err := s.publicPort(r)
	if err != nil {
		return nil, err
	}
	defer release()
	var out published
	err = s.logged(r, fmt.Sprintf("Publish port %d of instance %s", d.Port, d.Project), func(ctx context.Context) error {
		list, err := s.Projects.List(ctx)
		if err != nil {
			return err
		}
		if !list.Has(d.Project) {
			return project.ErrMissing
		}
		out.Address, err = s.Domains.Publish(ctx, s.Domains.Base(), d)
		return err
	})
	return out, forVisitor(r, err)
}

func (s *server) unpublishProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	d, release, err := s.publicPort(r)
	if err != nil {
		return nil, err
	}
	defer release()
	return nil, forVisitor(r, s.logged(r, fmt.Sprintf("Take port %d of instance %s off the internet", d.Port, d.Project), func(ctx context.Context) error {
		return s.Domains.Unpublish(ctx, d)
	}))
}

// publicPort reads what a request is about, and keeps the project from being deleted and made again by somebody else.
func (s *server) publicPort(r *http.Request) (d domains.Domain, release func(), err error) {
	d.Project = r.PathValue("project")
	if d.Port, err = strconv.Atoi(r.PathValue("port")); err != nil || d.Port < 1 || d.Port > 65535 {
		return d, nil, domains.ErrBadPort
	}
	release, err = s.hold(r, d.Project, publisher)
	return d, release, err
}

// forVisitor keeps what an error says about Cloudflare and the VPS away from members. The owner finds it in the events.
func forVisitor(r *http.Request, err error) error {
	if err == nil || seesVPS(r) {
		return err
	}
	if errors.As(err, new(domains.TakenError)) { // by what is not for everybody
		return conflict("This address is reserved or taken, so it cannot be published there. Tell the owner of the VPS")
	}
	for _, known := range []error{domains.ErrNoBase, domains.ErrManyNames, domains.ErrNotPublished, project.ErrMissing, project.ErrBusy} {
		if errors.Is(err, known) {
			return err
		}
	}
	return errors.New("This did not work completely. Tell the owner of the VPS, who sees why in the events")
}

// viewSites leaves out what p may not see.
func (s *server) viewSites(p accounts.Person) []siteView {
	out := []siteView{}
	names := s.Domains.State()
	for _, one := range s.StaticSites.List() {
		v, ok := s.siteFor(p, one)
		if !ok {
			continue
		}
		v.Address, v.IsPublic = s.Domains.AddressOf(domains.Domain{Site: one.Name})
		if v.IsPublic {
			v.Progress = progressOf(names, v.Address)
		}
		out = append(out, v)
	}
	return out
}

func (s *server) publishSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("name")
	if !s.StaticSites.Exists(name) {
		return nil, sites.ErrMissing
	}
	release, err := s.holdSite(r, sitePublisher)
	if err != nil {
		return nil, err
	}
	defer release()
	var out published
	err = s.logged(r, "Publish static site "+name, func(ctx context.Context) (err error) {
		out.Address, err = s.Domains.Publish(ctx, s.Domains.Base(), domains.Domain{Site: name})
		return err
	})
	return out, forVisitor(r, err)
}

func (s *server) unpublishSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("name")
	release, err := s.holdSite(r, sitePublisher)
	if err != nil {
		return nil, err
	}
	defer release()
	return nil, forVisitor(r, s.logged(r, "Take the automatic address of static site "+name+" off the internet", func(ctx context.Context) error {
		return s.Domains.Unpublish(ctx, domains.Domain{Site: name})
	}))
}

// moveAddresses has to follow every change of the main domain.
func (s *server) moveAddresses(ctx context.Context) error {
	return s.Domains.MoveAutomatic(ctx, s.Domains.Base())
}

// hasNames says whether a project, a site or a function of this name would get names of somebody else, such as one that was deleted without
// the dashboard.
func (s *server) hasNames(name string) bool {
	return s.OwnDomains.Has(name) || slices.ContainsFunc(s.Domains.State().Domains, func(d domains.Domain) bool { return d.Project == name || d.Site == name || d.Function == name })
}
