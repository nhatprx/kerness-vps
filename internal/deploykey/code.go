package deploykey

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	askWithin   = 30 * time.Second
	fetchWithin = 5 * time.Minute

	// CodePrefix is what the folders begin with that git writes to. After a power cut, one can be left behind.
	CodePrefix = "code-"
)

var ErrBadBranch = errors.New("The branch name is not valid")

// Narrower than git, but wide enough for real branches. It never looks like an option.
var validBranch = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/@#+=-]{0,199}$`)

func CheckBranch(name string) error {
	if !validBranch.MatchString(name) || strings.Contains(name, "..") || strings.Contains(name, "//") || strings.HasSuffix(name, "/") {
		return ErrBadBranch
	}
	return nil
}

// Newest returns the newest commit of a branch, or "" when there is no such branch.
func (r Repository) Newest(ctx context.Context, branch string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, askWithin)
	defer cancel()
	ref := "refs/heads/" + branch
	refs, err := r.Refs(ctx, ref)
	return refs[ref], err
}

// Code is one commit.
type Code struct {
	Commit, Message string
	Tar             *os.File // already deleted, so it is gone when it is closed
}

// Code gets the newest commit of a branch as a tar file, with only one folder of it unless that is ".". It works in a
// new folder in dir, which is gone afterwards.
func (r Repository) Code(ctx context.Context, dir, branch, folder string) (Code, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchWithin)
	defer cancel()
	work, err := os.MkdirTemp(dir, CodePrefix)
	if err != nil {
		return Code{}, err
	}
	defer os.RemoveAll(work)
	if err := r.Fetch(ctx, work, "refs/heads/"+branch); err != nil {
		return Code{}, err
	}
	in := func(args ...string) (string, error) {
		return r.Git(ctx, append([]string{"--git-dir=" + work}, args...)...)
	}
	about, err := in("log", "-1", "--format=%H %s", "FETCH_HEAD")
	if err != nil {
		return Code{}, err
	}
	commit, message, _ := strings.Cut(about, " ")
	tree := commit
	if folder != "." {
		tree += ":" + folder
		if kind, err := in("cat-file", "-t", tree); err != nil || kind != "tree" {
			return Code{}, fmt.Errorf("The repository has no folder %s", folder)
		}
	}
	file := filepath.Join(work, "code.tar")
	if _, err := in("archive", "--format=tar", "--output="+file, tree); err != nil {
		return Code{}, err
	}
	tar, err := os.Open(file)
	return Code{commit, Printable(fmt.Sprintf("%.200s", message)), tar}, err
}
