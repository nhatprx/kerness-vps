package sites

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/project"
)

const (
	askWithin   = 30 * time.Second
	fetchWithin = 5 * time.Minute

	codePrefix = "code-" // of the folders that git writes to
)

func (m *Manager) atGitHub(c Config) deploykey.Repository {
	if c.Private {
		return deploykey.Private(c.Repository, m.keyFile(c.Name))
	}
	return deploykey.Public(c.Repository)
}

// head returns the newest commit of the branch.
func (m *Manager) head(ctx context.Context, c Config) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, askWithin)
	defer cancel()
	ref := "refs/heads/" + c.Branch
	refs, err := m.repository(c).Refs(ctx, ref)
	if err != nil {
		return "", err
	}
	if refs[ref] == "" {
		return "", project.InputError("The repository " + c.Repository + " has no branch " + c.Branch)
	}
	return refs[ref], nil
}

type code struct {
	commit, message string
	tar             *os.File // already deleted, so it is gone when it is closed
}

// fetch gets the newest commit as a tar file: all of it for a build, or only the folder to publish without one.
func (m *Manager) fetch(ctx context.Context, s site) (code, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchWithin)
	defer cancel()
	c := s.Config
	folder, err := os.MkdirTemp(m.private(c.Name), codePrefix)
	if err != nil {
		return code{}, err
	}
	defer os.RemoveAll(folder)
	repository := m.repository(c)
	if err := repository.Fetch(ctx, folder, "refs/heads/"+c.Branch); err != nil {
		return code{}, err
	}
	in := func(args ...string) (string, error) {
		return repository.Git(ctx, append([]string{"--git-dir=" + folder}, args...)...)
	}
	about, err := in("log", "-1", "--format=%H %s", "FETCH_HEAD")
	if err != nil {
		return code{}, err
	}
	commit, message, _ := strings.Cut(about, " ")
	tree := commit
	if s.Command == "" && s.Output != "." {
		tree += ":" + s.Output
		if kind, err := in("cat-file", "-t", tree); err != nil || kind != "tree" {
			return code{}, fmt.Errorf("The repository has no folder %s", s.Output)
		}
	}
	file := filepath.Join(folder, "code.tar")
	if _, err := in("archive", "--format=tar", "--output="+file, tree); err != nil {
		return code{}, err
	}
	tar, err := os.Open(file)
	return code{commit, deploykey.Printable(fmt.Sprintf("%.200s", message)), tar}, err
}
