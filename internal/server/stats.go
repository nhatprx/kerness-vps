package server

import (
	"context"
	"net/http"

	"vps-control/internal/accounts"
	"vps-control/internal/project"
	"vps-control/internal/stats"
	"vps-control/internal/traffic"
)

// Stats is what the VPS and each project, site and function have used, and who came.
type Stats interface {
	Report(kind, name, rangeName string) (stats.Report, error)
	VPSReport(rangeName string) (stats.VPSReport, error)
	Instances() []stats.Summary
	Containers(ctx context.Context, name string) ([]project.Inner, error)
	Forget(kind, name string) error
}

// projectStats gives a person only what is about the project itself. How others and the VPS are is not in it.
func (s *server) projectStats(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Stats.Report(traffic.OfProject, r.PathValue("project"), r.URL.Query().Get("range"))
}

func (s *server) projectContainers(_ http.ResponseWriter, r *http.Request) (any, error) {
	list, err := s.Stats.Containers(r.Context(), r.PathValue("project"))
	if err == nil { // asking takes a while, in which a right can end
		err = s.mayStill(r, onProject(accounts.View))
	}
	return list, err
}

func (s *server) siteStats(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Stats.Report(traffic.OfSite, r.PathValue("name"), r.URL.Query().Get("range"))
}

func (s *server) vpsStats(_ http.ResponseWriter, r *http.Request) (any, error) {
	report, err := s.Stats.VPSReport(r.URL.Query().Get("range"))
	if err != nil {
		return nil, err
	}
	type owned struct {
		stats.Summary
		Owner string `json:"owner"` // the name of a person
	}
	var projects project.List
	for _, i := range report.Instances {
		if i.Kind == traffic.OfProject {
			projects.Projects = append(projects.Projects, project.Project{Name: i.Name})
		}
	}
	owners := s.ownersOf(projects)
	list := []owned{}
	for _, i := range report.Instances {
		one := owned{i, s.Accounts.SiteOwner(i.Name).Name}
		switch i.Kind {
		case traffic.OfProject:
			one.Owner = owners[i.Name].Name
		case stats.OfFunction:
			one.Owner = s.Accounts.FunctionOwner(s.Functions.PersonOf(i.Name)).Name
		}
		list = append(list, one)
	}
	return struct {
		stats.VPSReport
		Instances []owned `json:"instances"`
	}{report, list}, nil
}
