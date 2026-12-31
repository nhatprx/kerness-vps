// Package detect finds out how the code in a repository is built, and what it is made with. It only reads: nothing of the
// code runs here, and what it says is not to be trusted.
package detect

import (
	"archive/tar"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	maxFile  = 256 << 10 // of the few files that are read
	maxNames = 20_000    // that are remembered
	maxName  = 1000      // bytes of each. Git takes any, so all together could fill the memory
	maxTexts = 8 << 20   // of all files that are read, because a small repository can have the same one thousands of times
)

var ErrNoFolder = errors.New("The repository has no such folder")

// Files are the names of what is in one folder and the folders right below it, and the text of the few that say something.
type Files struct {
	texts map[string]string // "" for one that is not read
}

// read are the files that say something, by their names in small letters.
var read = regexp.MustCompile(`^(package\.json|composer\.json|pom\.xml|build\.gradle(\.kts)?|go\.mod|cargo\.toml|gemfile|requirements\.txt|pyproject\.toml|pipfile|mix\.exs|` +
	`dockerfile|(docker-)?compose\.ya?ml|\.nvmrc|\.node-version|\.python-version|\.ruby-version|.*\.csproj|angular\.json|` +
	`(next|astro|vite|nuxt|svelte|react-router)\.config\.[a-z]+|` + examples + `)$`)

const examples = `\.env\.(example|sample|template|dist)|\.env\.local\.example|\.?env\.example|example\.env`

// Read looks through the code, which is a tar file. folder is the one of the app, "." for the whole repository.
func Read(code io.Reader, folder string) (Files, error) {
	f := Files{map[string]string{}}
	isThere, left := folder == ".", int64(maxTexts)
	in := tar.NewReader(code)
	for {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return f, err
		}
		if h.Typeflag == tar.TypeXGlobalHeader { // the commit, for git
			continue
		}
		name := path.Clean(h.Name)
		if folder != "." {
			if name == folder && h.Typeflag == tar.TypeSymlink {
				isThere = true // where it leads is seen in the machine of the build
			}
			inside, ok := strings.CutPrefix(name, folder+"/")
			isThere = isThere || ok || name == folder && h.Typeflag == tar.TypeDir
			if !ok {
				continue
			}
			name = inside
		}
		if h.Typeflag == tar.TypeDir || strings.Count(name, "/") > 1 || len(f.texts) >= maxNames || len(h.Name) > maxName {
			continue
		}
		name = strings.Clone(name) // or it keeps all that the tar file says about it
		f.texts[name] = ""
		if h.Typeflag == tar.TypeReg && h.Size <= min(maxFile, left) && !strings.Contains(name, "/") && read.MatchString(strings.ToLower(name)) {
			raw, err := io.ReadAll(io.LimitReader(in, maxFile))
			if err != nil {
				return f, err
			}
			left -= int64(len(raw))
			f.texts[name] = string(raw)
		}
	}
	if !isThere {
		return f, ErrNoFolder
	}
	return f, nil
}

func (f Files) has(names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool { _, ok := f.texts[name]; return ok })
}

// first returns the first of the files that is there, or "".
func (f Files) first(names ...string) string {
	for _, name := range names {
		if f.has(name) {
			return name
		}
	}
	return ""
}

// fits returns the names that a pattern of path.Match describes, in order.
func (f Files) fits(pattern string) (names []string) {
	for name := range f.texts {
		if ok, _ := path.Match(pattern, name); ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// ComposeFile is the name of the Compose file, or "". The order is that of app.sh.
func (f Files) ComposeFile() string {
	return f.first("compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml")
}

func (f Files) HasDockerfile() bool { return f.has("Dockerfile") }
