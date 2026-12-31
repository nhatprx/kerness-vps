package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"vps-control/internal/detect"
	"vps-control/internal/project"
)

const (
	keptCacheGB = "4" // of a project between two builds
)

// maxImages is for the images of one version together. Tests make it smaller.
var maxImages int64 = 8 << 30

// Builder has the machines in which apps are built, one build at a time for the whole VPS. What comes out of them is no
// more to be trusted than the code that went in.
type Builder interface {
	Turn(ctx context.Context, person string, waits func()) (done func(), err error)
	BuildApp(ctx context.Context, project string, log io.Writer, use func(project.Runner) error) error
	ForgetCache(ctx context.Context, project string) error
	CleanAppBuilds(ctx context.Context, isThere func(project string) bool) error
}

// builds is the machine of one build.
type builds struct{ run project.Runner }

func (builds) IsRunning(context.Context, string) (bool, error) { return true, nil }
func (b builds) Run(ctx context.Context, _ string, in io.Reader, out, log io.Writer, command ...string) error {
	return b.run(ctx, in, out, log, command...)
}

// source is the code of a deployment, and what is known about it.
type source struct {
	code
	kind  Kind
	model object   // of a Compose app
	built []string // the images that have to be built
}

// build gets the newest commit and makes its images. Nothing of it changes what visitors see.
func (m *Manager) build(ctx context.Context, s steps, a app, d *Deployment, env map[string]string, set func(func(*app, *Deployment)) error, fetches *project.Turns) error {
	src, err := m.fetch(ctx, s, a, d, env, set, fetches)
	if err != nil {
		return err
	}
	defer func() { src.close() }()
	if len(src.built) > 0 {
		hasWaited := false
		done, err := m.builder.Turn(ctx, m.personOf(a.Project), func() {
			// The code would fill the disk of the VPS meanwhile, and there may be newer one afterwards.
			src.close()
			hasWaited = true
			fmt.Fprintln(s.log, "Another build is running on the VPS. This one waits for its turn")
		})
		if err != nil {
			return err
		}
		defer done()
		if hasWaited {
			again, err := m.fetch(ctx, s, a, d, env, set, fetches)
			if err != nil {
				return err
			}
			src = again
		}
	}
	if len(src.built) > 0 {
		err := m.builder.BuildApp(ctx, a.Project, s.log, func(run project.Runner) error {
			return m.buildImages(ctx, steps{builds{run}, a.Project, s.log, imageScript}, s, a, *d, src, env)
		})
		if err != nil {
			return buildFailed(err)
		}
	}
	if src.kind == Compose {
		_, err = s.send(ctx, buildWithin, src.model, "images")
	}
	return buildFailed(err)
}

func buildFailed(err error) error {
	if err != nil && strings.HasPrefix(err.Error(), "The step ") {
		return errors.New("The build failed. See the log")
	}
	return err
}

// fetch gets the code, and finds out how it is built. Only a Compose app needs its code in the project, because its
// containers can use files of it.
func (m *Manager) fetch(ctx context.Context, s steps, a app, d *Deployment, env map[string]string, set func(func(*app, *Deployment)) error, places *project.Turns) (src source, err error) {
	// The place is also held during the steps in the project. Whoever is root there can make them last as long as they may.
	done, err := places.Take(ctx, m.personOf(a.Project), nil)
	if err != nil {
		return src, err
	}
	defer done()
	if src.code, err = m.code(ctx, a.Project, a.Config, s.log); err != nil {
		return src, err
	}
	defer func() {
		if err != nil {
			src.close()
		}
	}()
	err = set(func(now *app, d *Deployment) {
		d.Message = src.message(a.sources(), now.builtBefore(d.Number))
		d.Commit, _, _ = strings.Cut(src.commits, " ")
		d.Commits, now.Seen = src.commits, src.commits
	})
	if err != nil {
		return src, err
	}
	if src.kind, err = choose(a.Config, src.tar, s.log); err != nil {
		return src, err
	}
	if err := set(func(_ *app, d *Deployment) { d.Kind, d.Folder = src.kind, a.Folder }); err != nil {
		return src, err
	}
	if src.kind != Compose {
		src.built = []string{imageOf(d.Version)}
		return src, src.again()
	}
	if err := src.again(); err != nil {
		return src, err
	}
	if _, err := s.run(ctx, codeWithin, src.tar, "code", strconv.Itoa(d.Version), a.Folder); err != nil {
		return src, err
	}
	src.model, src.built, err = s.model(ctx, "build", *d, a.Port, env, true)
	return src, errors.Join(err, src.again())
}

// again goes back to the beginning of the code.
func (c code) again() error {
	_, err := c.tar.Seek(0, io.SeekStart)
	return err
}

// choose says how an app is built. What is in the repository for this comes first, and Railpack finds out the rest.
func choose(c Config, code io.Reader, log io.Writer) (Kind, error) {
	files, err := detect.Read(code, c.Folder)
	if errors.Is(err, detect.ErrNoFolder) {
		return "", errors.New("The repository has no folder " + c.Folder)
	}
	if err != nil {
		return "", fmt.Errorf("The code cannot be read: %w", err)
	}
	compose := files.ComposeFile()
	switch {
	case compose != "" && (c.Kind == Automatic || c.Kind == Compose):
		fmt.Fprintln(log, "Found", compose)
		return Compose, nil
	case files.HasDockerfile() && (c.Kind == Automatic || c.Kind == Docker):
		fmt.Fprintln(log, "Found Dockerfile")
		return Docker, nil
	case c.Kind == Docker:
		return "", errors.New("There is no Dockerfile in the folder")
	case c.Kind == Compose:
		return "", errors.New("There is no compose.yaml in the folder")
	}
	if about := files.Look().Technology; about != "" && c.Kind == Automatic && compose == "" && !files.HasDockerfile() {
		fmt.Fprintln(log, "Found", about)
	}
	return Railpack, nil
}

// buildImages does the work in the machine of a build, and brings the result into the project.
func (m *Manager) buildImages(ctx context.Context, in, to steps, a app, d Deployment, src source, env map[string]string) error {
	if _, err := in.run(ctx, buildWithin, src.tar, "code", a.Folder); err != nil {
		return err
	}
	var err error
	switch image := imageOf(d.Version); src.kind {
	case Compose:
		// Once more, because the folders have other names here.
		text, failed := in.run(ctx, quickly, strings.NewReader(envFile(env)), "model", a.Folder)
		if failed != nil {
			return failed
		}
		model, built, failed := composed(text, d.Version, a.Port, env, true)
		if failed != nil {
			return failed
		}
		if !slices.Equal(built, src.built) {
			return errors.New("Compose did not read the same in the Compose file twice")
		}
		_, err = in.send(ctx, buildWithin, model, "compose")
	case Docker:
		_, err = in.run(ctx, buildWithin, strings.NewReader(shellVariables(env)), "docker", image, a.Folder)
	default:
		_, err = in.run(ctx, buildWithin, strings.NewReader(shellVariables(a.forRailpack(env))), "railpack", image, a.Folder, a.Version)
	}
	if err != nil {
		return err
	}
	if err := carry(ctx, in, to, src.built); err != nil {
		return err
	}
	if _, err := in.run(ctx, stopWithin, nil, "tidy", keptCacheGB); err != nil {
		fmt.Fprintf(to.log, "The cache of the build could not be made smaller: %v\n", err)
	}
	return nil
}

var errImages = fmt.Errorf("What the build made is too large. At most %d GB is possible", maxImages>>30)

// carry brings images from the machine of a build into a project. On the VPS they are only a stream that nothing reads.
func carry(ctx context.Context, from, to steps, images []string) error {
	fmt.Fprintln(to.log, "Bringing the result into the instance")
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	r, w := io.Pipe()
	saved := make(chan error, 1)
	go func() {
		out := &limited{w, maxImages, errImages}
		err := from.pour(ctx, bringWithin, nil, out, "save", images...)
		if out.left < 0 { // the program that was cut off says something else
			err = errImages
		}
		w.CloseWithError(err) // nil is the usual end
		saved <- err
	}()
	_, err := to.run(ctx, bringWithin, r, "load", images...)
	r.CloseWithError(errors.New("nobody reads this any more")) // or saving would wait for ever
	if err != nil {
		stop()
	}
	failed := <-saved
	if errors.Is(failed, errImages) || err == nil {
		return failed
	}
	return err
}

// notForBuilds are variables that would change how the programs for the build itself run. The app still gets them.
var notForBuilds = regexp.MustCompile(`^(PATH|HOME|IFS|ENV|TMPDIR|SHELL|PWD|(LD|DOCKER|BUILDX|BUILDKIT|COMPOSE)_.*)$`)

// shellVariables is what the step variables of image.sh reads.
func shellVariables(env map[string]string) string {
	var b strings.Builder
	var names []string
	for _, name := range slices.Sorted(maps.Keys(env)) {
		if env[name] == "" || notForBuilds.MatchString(name) {
			continue
		}
		names = append(names, name)
		fmt.Fprintf(&b, "export %s='%s'\n", name, strings.ReplaceAll(env[name], "'", `'\''`))
	}
	fmt.Fprintf(&b, "names='%s'\n", strings.Join(names, " "))
	return b.String()
}

// forRailpack adds what the person has chosen to the variables.
func (c Config) forRailpack(env map[string]string) map[string]string {
	all := maps.Clone(env)
	for name, value := range map[string]string{"RAILPACK_BUILD_CMD": c.BuildCommand, "RAILPACK_START_CMD": c.StartCommand} {
		if value != "" {
			all[name] = value
		}
	}
	return all
}
