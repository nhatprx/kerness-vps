package sites

import (
	"context"

	"vps-control/internal/deploykey"
	"vps-control/internal/project"
)

func (m *Manager) atGitHub(c Config) deploykey.Repository {
	if c.Private {
		return deploykey.Private(c.Repository, m.keyFile(c.Name))
	}
	return deploykey.Public(c.Repository)
}

// head returns the newest commit of the branch.
func (m *Manager) head(ctx context.Context, c Config) (string, error) {
	commit, err := m.repository(c).Newest(ctx, c.Branch)
	if err == nil && commit == "" {
		return "", project.InputError("The repository " + c.Repository + " has no branch " + c.Branch)
	}
	return commit, err
}

// fetch gets the newest commit as a tar file: all of it for a build, or only the folder to publish without one.
func (m *Manager) fetch(ctx context.Context, s site) (deploykey.Code, error) {
	folder := "."
	if s.Command == "" {
		folder = s.Output
	}
	return m.repository(s.Config).Code(ctx, m.private(s.Name), s.Branch, folder)
}
