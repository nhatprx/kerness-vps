package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"vps-control/internal/accounts"
	"vps-control/internal/domains"
	"vps-control/internal/project"
	"vps-control/internal/sites"
)

// taken are the names of all projects and sites. Each is kept for its own address.
func (s *server) taken(list project.List) (names []string) {
	for _, p := range list.Projects {
		names = append(names, p.Name)
	}
	for _, one := range s.StaticSites.List() {
		names = append(names, one.Name)
	}
	return names
}

type publicPort struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
}

// projectView is a project with its person and its automatic names.
type projectView struct {
	project.Project
	Owner       string       `json:"owner"`
	Address     string       `json:"address"`
	IsPublic    bool         `json:"isPublic"`
	PublicPorts []publicPort `json:"publicPorts"`
	CanPublish  bool         `json:"canPublish"`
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
	base, names, others := s.Domains.Base(), s.Domains.Taken(), s.taken(list)
	owners := s.ownersOf(list)
	for _, one := range list.Projects {
		owner := owners[one.Name]
		if !p.May(accounts.View, one.Name) && owner.ID != p.ID { // a new project is theirs before they have the right
			continue
		}
		v := projectView{Project: one, PublicPorts: []publicPort{}, CanPublish: mayPublish(p, one.Name)}
		if p.IsOwner() || owner.ID == p.ID {
			v.Owner = owner.Name
		}
		v.Address, v.IsPublic = domains.AddressOf(names, domains.Domain{Project: one.Name}, base, others)
		for _, d := range names {
			if d.Project == one.Name && d.Automatic != "" {
				v.PublicPorts = append(v.PublicPorts, publicPort{d.Port, d.Name})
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
	Wanted  string `json:"wanted"` // the same, unless that was reserved or taken
}

func (s *server) publishProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	d, release, err := s.publicPort(r)
	if err != nil {
		return nil, err
	}
	defer release()
	var out published
	err = s.logged(r, fmt.Sprintf("Publish port %d of project %s", d.Port, d.Project), func(ctx context.Context) error {
		list, err := s.Projects.List(ctx)
		if err != nil {
			return err
		}
		if !list.Has(d.Project) {
			return project.ErrMissing
		}
		out.Address, out.Wanted, err = s.Domains.Publish(ctx, s.Domains.Base(), d, s.taken(list))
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
	return nil, forVisitor(r, s.logged(r, fmt.Sprintf("Take port %d of project %s off the internet", d.Port, d.Project), func(ctx context.Context) error {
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
	if err == nil || visitor(r).IsOwner() {
		return err
	}
	for _, known := range []error{domains.ErrNoBase, domains.ErrManyNames, domains.ErrNoFreeName, domains.ErrNotPublished, project.ErrMissing, project.ErrBusy} {
		if errors.Is(err, known) {
			return err
		}
	}
	return errors.New("This did not work completely. Tell the owner of the VPS, who sees why in the events")
}

// viewSites leaves out what p may not see.
func (s *server) viewSites(ctx context.Context, p accounts.Person) []siteView {
	out := []siteView{}
	base, names := s.Domains.Base(), s.Domains.Taken()
	var others []string
	if base != "" { // the page Sites also works while Incus does not answer
		list, _ := s.Projects.List(ctx)
		others = s.taken(list)
	}
	for _, one := range s.StaticSites.List() {
		v, ok := s.siteFor(p, one)
		if !ok {
			continue
		}
		v.Address, v.IsPublic = domains.AddressOf(names, domains.Domain{Site: one.Name}, base, others)
		out = append(out, v)
	}
	return out
}

func (s *server) publish(r *http.Request, site string) (out published, err error) {
	err = s.logged(r, "Publish site "+site, func(ctx context.Context) error {
		list, err := s.Projects.List(ctx)
		if err != nil {
			return err
		}
		out.Address, out.Wanted, err = s.Domains.Publish(ctx, s.Domains.Base(), domains.Domain{Site: site}, s.taken(list))
		return err
	})
	return out, forVisitor(r, err)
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
	return s.publish(r, name)
}

func (s *server) unpublishSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("name")
	release, err := s.holdSite(r, sitePublisher)
	if err != nil {
		return nil, err
	}
	defer release()
	return nil, forVisitor(r, s.logged(r, "Take the automatic address of site "+name+" off the internet", func(ctx context.Context) error {
		return s.Domains.Unpublish(ctx, domains.Domain{Site: name})
	}))
}

// newSite publishes a site that was just made. The site is there either way, so a problem is no failure.
func (s *server) newSite(r *http.Request, name string) any {
	out := struct {
		OK bool `json:"ok"`
		published
		Problem string `json:"problem"`
	}{OK: true}
	if s.Domains.Base() == "" {
		return out
	}
	var err error
	if out.published, err = s.publish(r, name); err != nil {
		out.published, out.Problem = published{}, err.Error()
	}
	return out
}

// moveAddresses has to follow every change of the main domain.
func (s *server) moveAddresses(ctx context.Context) error {
	if s.Domains.Base() == "" { // taking them off the internet has to work also while Incus does not answer
		return s.Domains.MoveAutomatic(ctx, "", nil)
	}
	// Without any, a new VPS gets its address also while Incus is not ready yet.
	if !slices.ContainsFunc(s.Domains.State().Domains, func(d domains.Domain) bool { return d.Automatic != "" }) {
		return nil
	}
	list, err := s.Projects.List(ctx)
	if err != nil {
		return err
	}
	return s.Domains.MoveAutomatic(ctx, s.Domains.Base(), s.taken(list))
}

// hasNames says whether a project or a site of this name would get names of somebody else, such as one that was deleted without
// the dashboard.
func (s *server) hasNames(name string) bool {
	return slices.ContainsFunc(s.Domains.State().Domains, func(d domains.Domain) bool { return d.Project == name || d.Site == name })
}
