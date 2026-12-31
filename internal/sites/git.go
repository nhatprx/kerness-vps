package sites

import (
	"context"
	"strings"

	"vps-control/internal/deploykey"
	"vps-control/internal/github"
	"vps-control/internal/project"
)

func (m *Manager) atGitHub(c Config) deploykey.Repository {
	if c.Private {
		return deploykey.Private(c.Repository, m.keyFile(c.Name))
	}
	return deploykey.Public(c.Repository)
}

type repository interface {
	Newest(ctx context.Context, branch string) (string, error)
	Code(ctx context.Context, dir, branch, folder string) (deploykey.Code, error)
}

func (m *Manager) reader(s site) repository {
	if s.Via == github.Via {
		return m.GitHub.Reader(s.Grant, s.Repository)
	}
	return m.repository(s.Config)
}

// choose returns the grant that a site needs with its new settings, or nil when it does not come through the GitHub App.
func (m *Manager) choose(ctx context.Context, before site, c Config) (*github.Grant, error) {
	if c.Via != github.Via {
		return nil, nil
	}
	old := before.Grant
	if !strings.EqualFold(before.Repository, c.Repository) {
		old = nil
	}
	m.mu.Lock()
	isWorking := m.checks[c.Name].err == nil
	m.mu.Unlock()
	g, err := m.GitHub.Choose(ctx, c.Repository, old, isWorking)
	return &g, err
}

// head returns the newest commit of the branch.
func (m *Manager) head(ctx context.Context, s site) (string, error) {
	commit, err := m.reader(s).Newest(ctx, s.Branch)
	if err == nil && commit == "" {
		return "", project.InputError("The repository " + s.Repository + " has no branch " + s.Branch)
	}
	return commit, err
}

// fetch gets the newest commit as a tar file: all of it for a build, or only the folder to publish without one.
func (m *Manager) fetch(ctx context.Context, s site) (deploykey.Code, error) {
	folder := "."
	if s.Command == "" {
		folder = s.Output
	}
	return m.reader(s).Code(ctx, m.private(s.Name), s.Branch, folder)
}
