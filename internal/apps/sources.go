package apps

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"vps-control/internal/deploykey"
	"vps-control/internal/github"
	"vps-control/internal/project"
)

const (
	maxExtra = 5
	maxLinks = 100_000 // in the code of an app. Their names stay in memory while the code is put together
	maxName  = 4096    // of a file, which is the most that Linux can open
)

// maxCode is for the code of all repositories of an app together. Tests make it smaller.
var maxCode int64 = 1 << 30

// Source is one repository of an app.
type Source struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Private    bool   `json:"private"`
	Folder     string `json:"folder"` // where its files go in the code of the main repository
	Via        string `json:"via"`    // github.Via, or "" for a deploy key or a public one
}

// repository is what git can do with a deploykey.Repository.
type repository interface {
	Newest(ctx context.Context, branch string) (string, error)
	Code(ctx context.Context, dir, branch, folder string) (deploykey.Code, error)
}

// sources are all repositories, the main one first.
func (c Config) sources() []Source {
	if c.Repository == "" {
		return nil
	}
	return append([]Source{{Repository: c.Repository, Branch: c.Branch, Private: c.Private, Folder: ".", Via: c.Via}}, c.Extra...)
}

// checkVia knows the ways to a repository without a deploy key: the person chose it from the list of theirs.
func checkVia(via string) error {
	if via != "" && via != github.Via {
		return project.InputError("Choose how the VPS reads the repository")
	}
	return nil
}

// withoutKeys drops what a source cannot be at the same time: one that comes through the GitHub App has no deploy key.
func (c Config) withoutKeys() Config {
	c.Private, c.Extra = c.Private && c.Via == "", slices.Clone(c.Extra)
	for i := range c.Extra {
		c.Extra[i].Private = c.Extra[i].Private && c.Extra[i].Via == ""
	}
	return c
}

func grantName(repository string) string { return strings.ToLower(repository) }

// choose has a grant for each source that comes through the GitHub App, and none for others.
func (m *Manager) choose(ctx context.Context, before app, c Config) (map[string]github.Grant, error) {
	var grants map[string]github.Grant
	for _, s := range c.sources() {
		if s.Via == "" {
			continue
		}
		name := grantName(s.Repository)
		var old *github.Grant
		if g, ok := before.Grants[name]; ok {
			old = &g
		}
		m.mu.Lock()
		isWorking := m.checks[before.Project].err == nil
		m.mu.Unlock()
		g, err := m.GitHub.Choose(ctx, s.Repository, old, isWorking)
		if err != nil {
			return nil, c.about(s, err)
		}
		if grants == nil {
			grants = map[string]github.Grant{}
		}
		grants[name] = g
	}
	return grants, nil
}

// reader is how the code of a source comes to the VPS. grants are those of its app.
func (m *Manager) reader(s Source, keyFile string, grants map[string]github.Grant) repository {
	if s.Via == "" {
		return m.repository(s, keyFile)
	}
	if g, ok := grants[grantName(s.Repository)]; ok {
		return m.GitHub.Reader(&g, s.Repository)
	}
	return m.GitHub.Reader(nil, s.Repository)
}

func (c Config) equal(other Config) bool {
	isSame := slices.Equal(c.Extra, other.Extra)
	c.Extra, other.Extra = nil, nil
	return isSame && reflect.DeepEqual(c, other)
}

// about says which repository an error is about, when there is more than one.
func (c Config) about(s Source, err error) error {
	if err == nil || len(c.Extra) == 0 {
		return err
	}
	return fmt.Errorf("%s: %w", s.Repository, err)
}

// isFolder says whether a folder can only be one inside a repository, or the whole one.
func isFolder(name string) bool {
	return name != "" && len(name) <= 200 && !strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) && !strings.ContainsAny(name, `\:`) &&
		path.Clean(name) == name && filepath.IsLocal(name)
}

// isIn says whether a path is that of a folder, or of something in it.
func isIn(name, folder string) bool { return name == folder || strings.HasPrefix(name, folder+"/") }

func (c Config) checkExtra() error {
	if len(c.Extra) > maxExtra {
		return errManyExtra
	}
	for i, s := range c.Extra {
		about := func(text string) error {
			return project.InputError(fmt.Sprintf("%s: %s", deploykey.Printable(fmt.Sprintf("%.140s", s.Repository)), text))
		}
		isGit := func(part string) bool { return strings.EqualFold(part, ".git") }
		switch {
		case deploykey.Check(s.Repository) != nil:
			return about(deploykey.ErrBadRepository.Error())
		case deploykey.CheckBranch(s.Branch) != nil:
			return about(deploykey.ErrBadBranch.Error())
		case checkVia(s.Via) != nil:
			return about(checkVia(s.Via).Error())
		case !isFolder(s.Folder) || s.Folder == "." || slices.ContainsFunc(strings.Split(s.Folder, "/"), isGit):
			return about("The folder for its files must have a name, such as web or services/web")
		}
		if strings.EqualFold(s.Repository, c.Repository) {
			return about("This is the main repository of the app already")
		}
		for _, other := range c.Extra[:i] {
			switch {
			case strings.EqualFold(s.Repository, other.Repository): // GitHub would refuse a second key of the same name, and one is enough
				return about("This repository is in the list twice")
			case isIn(s.Folder, other.Folder) || isIn(other.Folder, s.Folder):
				return about(fmt.Sprintf("Its folder %s and the folder %s of %s must not be inside each other", s.Folder, other.Folder, other.Repository))
			}
		}
	}
	return nil
}

func (m *Manager) mainKey(name string) string { return filepath.Join(m.private(name), "key") }

// keyFiles are where the keys of all sources are, "" for a public one. That of the main repository has always been "key".
// The others are named by their repository, so that a change of the list mixes up nothing.
func (m *Manager) keyFiles(name string, c Config) (files []string) {
	for i, s := range c.sources() {
		file := m.mainKey(name)
		if i > 0 {
			file += "-" + strings.ToLower(strings.ReplaceAll(s.Repository, "/", "+")) + ".key"
		}
		if !s.Private {
			file = ""
		}
		files = append(files, file)
	}
	return files
}

// makeKeys has a key for each private repository, and returns the public halves in the order of the sources. GitHub accepts
// a key for one repository only, so each keeps its own, also when it changes its place. A new key of the main repository
// waits in a file of its own, because the old one stays in use when the app cannot be saved.
func (m *Manager) makeKeys(name string, before, c Config) (public []string, err error) {
	next := m.mainKey(name) + ".next"
	if err := errors.Join(os.MkdirAll(m.private(name), 0o700), os.RemoveAll(next), m.tidyKeys(name, before)); err != nil {
		return nil, err
	}
	old, oldFiles := before.sources(), m.keyFiles(name, before)
	for i, file := range m.keyFiles(name, c) {
		if file == "" {
			public = append(public, "")
			continue
		}
		s, from := c.sources()[i], ""
		if j := slices.IndexFunc(old, func(o Source) bool { return o.Private && strings.EqualFold(o.Repository, s.Repository) }); j >= 0 {
			from = oldFiles[j]
		}
		if from != file {
			if i == 0 {
				file = next
			}
			if from != "" {
				raw, err := os.ReadFile(from)
				if err == nil {
					err = os.WriteFile(file, raw, 0o600)
				}
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					return nil, err
				}
			}
		}
		key, err := deploykey.Open(file)
		if err != nil {
			return nil, err
		}
		public = append(public, key.Public)
	}
	return public, nil
}

// useKeys goes on with the keys of the app as it is saved now, whether the change that made new ones worked or not.
func (m *Manager) useKeys(name string, isSaved bool) error {
	file := m.mainKey(name)
	a, _ := m.get(name)
	var err error
	switch _, missing := os.Stat(file + ".next"); {
	case !isSaved:
		err = os.RemoveAll(file + ".next")
	case missing == nil:
		err = os.Rename(file+".next", file)
	case !a.Private:
		err = os.RemoveAll(file)
	}
	return errors.Join(err, m.tidyKeys(name, a.Config))
}

// tidyKeys deletes the keys of repositories that are not in c.
func (m *Manager) tidyKeys(name string, c Config) (failed error) {
	needed := m.keyFiles(name, c)
	files, _ := filepath.Glob(m.mainKey(name) + "-*")
	for _, file := range files {
		if !slices.ContainsFunc(needed, func(key string) bool {
			// Next to a key is what ssh needs, and only a key ends like one.
			return key != "" && (file == key || strings.HasPrefix(file, key+".") && !strings.HasSuffix(file, ".key"))
		}) {
			failed = errors.Join(failed, os.RemoveAll(file))
		}
	}
	return failed
}

// heads returns the newest commits of all sources, with a space between them.
func (m *Manager) heads(ctx context.Context, name string, c Config) (string, error) {
	a, _ := m.get(name)
	commits, files := []string{}, m.keyFiles(name, c)
	for i, s := range c.sources() {
		commit, err := m.head(ctx, s, files[i], a.Grants)
		if err != nil {
			return "", c.about(s, err)
		}
		commits = append(commits, commit)
	}
	return strings.Join(commits, " "), nil
}

// head returns the newest commit of one branch.
func (m *Manager) head(ctx context.Context, s Source, keyFile string, grants map[string]github.Grant) (string, error) {
	return newest(ctx, m.reader(s, keyFile, grants), s)
}

func newest(ctx context.Context, from repository, s Source) (string, error) {
	commit, err := from.Newest(ctx, s.Branch)
	if err == nil && commit == "" {
		return "", project.InputError(fmt.Sprintf("The repository %s has no branch %s", s.Repository, s.Branch))
	}
	return commit, err
}

// code is what one deployment builds.
type code struct {
	commits  string // as heads returns them
	messages []string
	tar      *os.File // of all sources together
}

func (c code) close() {
	c.tar.Close()
	_ = os.Remove(c.tar.Name()) // often gone already
}

// code gets the newest commits. With several repositories it makes one tar file of theirs, one after the other, so that
// the disk of the VPS never holds more than one of them besides the result.
func (m *Manager) code(ctx context.Context, name string, c Config, log io.Writer) (code, error) {
	all := code{}
	a, _ := m.get(name)
	get := func(i int, s Source) (deploykey.Code, error) {
		fmt.Fprintf(log, "Getting branch %s of %s\n", s.Branch, s.Repository)
		one, err := m.reader(s, m.keyFiles(name, c)[i], a.Grants).Code(ctx, m.private(name), s.Branch, ".")
		if err != nil {
			return one, c.about(s, err)
		}
		fmt.Fprintf(log, "Commit %.7s: %s\n", one.Commit, one.Message)
		all.commits = strings.TrimSpace(all.commits + " " + one.Commit)
		all.messages = append(all.messages, one.Message)
		return one, nil
	}
	if len(c.Extra) == 0 {
		one, err := get(0, c.sources()[0])
		all.tar = one.Tar
		return all, err
	}
	file, err := os.CreateTemp(m.private(name), deploykey.CodePrefix+"*.tar")
	if err != nil {
		return all, err
	}
	all.tar = file
	err = func() error {
		to := newMerged(file, c.Extra)
		for i, s := range c.sources() {
			one, err := get(i, s)
			if err != nil {
				return err
			}
			left, err := to.add(one.Tar, s)
			one.Tar.Close()
			if err != nil {
				if !errors.Is(err, errTooLarge) { // that is about all of them
					err = c.about(s, err)
				}
				return err
			}
			if left > 0 {
				fmt.Fprintf(log, "Files of %s that are left out, because another repository has their folder: %d\n", s.Repository, left)
			}
		}
		if err := to.out.Close(); err != nil {
			return err
		}
		_, err := file.Seek(0, io.SeekStart)
		return err
	}()
	if err != nil {
		all.close()
	}
	return all, err
}

// message is what the list of deployments says. When only other repositories than the main one changed since before, it is
// about them.
func (c code) message(sources []Source, before *Deployment) string {
	commits := strings.Fields(c.commits)
	if before == nil || len(commits) < 2 || before.Commit != commits[0] {
		return c.messages[0]
	}
	var changed []string
	for i, s := range sources[1:] {
		if !slices.Contains(strings.Fields(before.Commits), commits[i+1]) {
			changed = append(changed, s.Repository+": "+c.messages[i+1])
		}
	}
	if len(changed) == 0 {
		return c.messages[0]
	}
	return strings.Join(changed, ", ")
}

// merged is one tar file with the code of several repositories. Nobody checked what is in them, so only names that stay
// in their folder get in, and nothing goes through a link.
type merged struct {
	out   *tar.Writer
	extra []Source
	links map[string]bool
}

func newMerged(to io.Writer, extra []Source) *merged {
	return &merged{tar.NewWriter(&limited{to, maxCode, errTooLarge}), extra, map[string]bool{}}
}

// add puts the files of one repository into its folder. It returns how many are left out, because the folder of another
// one is there.
func (m *merged) add(from io.Reader, s Source) (left int, err error) {
	if s.Folder != "." { // also those above, which would get the rights of a private folder otherwise
		for i, r := range s.Folder + "/" {
			if r == '/' {
				if err := m.out.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: s.Folder[:i] + "/", Mode: 0o775}); err != nil {
					return 0, err
				}
			}
		}
	}
	in := tar.NewReader(from)
	for {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			return left, nil
		}
		if err != nil {
			return left, err
		}
		if h.Typeflag == tar.TypeXGlobalHeader { // the commit, for git
			continue
		}
		if len(h.Name) > maxName {
			return left, fmt.Errorf("It has a file with a name that is too long: %s…", deploykey.Printable(fmt.Sprintf("%.100s", h.Name)))
		}
		name := strings.TrimSuffix(h.Name, "/")
		if name != path.Clean(name) || name == "." || name == ".." || strings.HasPrefix(name, "../") || strings.HasPrefix(name, "/") {
			return left, fmt.Errorf("It has a file with a name that is not possible: %s", deploykey.Printable(fmt.Sprintf("%.100s", h.Name)))
		}
		if s.Folder == "." {
			isDir := h.Typeflag == tar.TypeDir
			if slices.ContainsFunc(m.extra, func(e Source) bool { return isIn(name, e.Folder) }) {
				if !isDir {
					left++
				}
				continue
			}
			if i := slices.IndexFunc(m.extra, func(e Source) bool { return isIn(e.Folder, name) }); i >= 0 && !isDir {
				return left, fmt.Errorf("It has a file or link %s, but the folder %s of %s needs a folder there", deploykey.Printable(name), m.extra[i].Folder, m.extra[i].Repository)
			}
		} else {
			name = s.Folder + "/" + name
		}
		for above := path.Dir(name); above != "."; above = path.Dir(above) {
			if m.links[above] {
				return left, fmt.Errorf("It has a file behind a link: %s", deploykey.Printable(fmt.Sprintf("%.100s", h.Name)))
			}
		}
		// Of what else the entry says, such as an owner, nothing is needed.
		next := &tar.Header{Typeflag: h.Typeflag, Name: name, Mode: h.Mode & 0o777, ModTime: h.ModTime}
		switch h.Typeflag {
		case tar.TypeDir:
			next.Name += "/"
		case tar.TypeReg:
			next.Size = h.Size
		case tar.TypeSymlink: // where it leads is no matter, because nothing is written through it
			next.Linkname = h.Linkname
			if m.links[name] = true; len(m.links) > maxLinks {
				return left, errTooLarge
			}
		default: // git has no others
			return left, fmt.Errorf("It has something that is no file, folder or link: %s", deploykey.Printable(fmt.Sprintf("%.100s", h.Name)))
		}
		if err := m.out.WriteHeader(next); err != nil {
			return left, err
		}
		if _, err := io.Copy(m.out, in); err != nil {
			return left, err
		}
	}
}

// limited keeps the code of an app, or what came of it, from filling a disk.
type limited struct {
	to   io.Writer
	left int64
	over error // what it says then
}

func (l *limited) Write(p []byte) (int, error) {
	if l.left -= int64(len(p)); l.left < 0 {
		return 0, l.over
	}
	return l.to.Write(p)
}
