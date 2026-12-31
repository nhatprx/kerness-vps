package project

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	appBuildPrefix    = "vps-control-app-build-run-"
	appTemplatePrefix = "vps-control-app-build-template-"
	cachePrefix       = "vps-control-app-cache-"

	// cacheDiskGB is what a build can use while it runs, if there is room, see buildDisks. Afterwards internal/apps makes
	// its cache smaller.
	cacheDiskGB = 20
	// With less free space than this, a build takes the caches of all other projects away.
	scarceDiskGB = 40
	// spareDiskGB stays free for the projects, whatever a build writes.
	spareDiskGB  = 1
	leastBuildGB = 2 // for the machine, which has the programs of its template already
	dockerWithin = 3 * time.Minute

	volumes = "/1.0/storage-pools/" + pool + "/volumes/custom"
)

// prepareAppBuilds makes the machine that every build of an app starts from.
//
//go:embed appbuild.sh
var prepareAppBuilds string

// startDocker also waits for systemd and for the network, because the first program can run before either is there.
const startDocker = `tries=0; until systemctl is-active --quiet dbus.socket || [ $tries = 60 ]; do tries=$((tries + 1)); sleep 1; done
systemctl start containerd docker && docker info >/dev/null || exit
tries=0; until getent hosts registry-1.docker.io >/dev/null || [ $tries = 30 ]; do tries=$((tries + 1)); sleep 1; done
[ $tries != 30 ] || echo "The internet does not answer. The build goes on without it." >&2`

// Runner runs a program as root in the machine of a build, see Manager.Run.
type Runner func(ctx context.Context, in io.Reader, out, log io.Writer, command ...string) error

// Turn waits until no other build runs on the VPS, because two at once could need more memory than there is. It calls
// waits first if there is one. person is for whom it is, see Turns.
func (m *Manager) Turn(ctx context.Context, person string, waits func()) (done func(), err error) {
	return m.turns.Take(ctx, person, waits)
}

// BuildApp gives use a new machine with Docker and Railpack, and deletes it afterwards. It has the network rules of a
// project and sees none. What earlier builds of the same project have stored is there. Only one project ever gets it,
// because a build can store anything for the next one. The caller has the turn.
func (m *Manager) BuildApp(ctx context.Context, name string, log io.Writer, use func(run Runner) error) error {
	template, err := m.buildTemplate(ctx, appBuilds, log)
	if err != nil {
		return fmt.Errorf("Could not prepare the machine for builds: %w", err)
	}
	free, _, err := m.Space(ctx)
	if err == nil && free < scarceDiskGB*gib {
		_ = m.dropCaches(ctx, func(one string) bool { return one == name })
		free, _, err = m.Space(ctx)
	}
	if err != nil {
		return fmt.Errorf("Could not find out how much disk is free: %w", err)
	}
	kind := appBuilds
	var cacheGB int
	if kind.diskGB, cacheGB, err = buildDisks(free); err != nil {
		return err
	}
	errCache := errors.New("Docker does not start in the machine for builds")
	try := func() error {
		if err := m.ensureCache(ctx, name, cacheGB); err != nil {
			return fmt.Errorf("Could not make the cache for builds: %w", err)
		}
		cache := map[string]string{"type": "disk", "pool": pool, "source": cachePrefix + name, "path": "/var/lib/docker"}
		source := object{"type": "copy", "source": template, "instance_only": true}
		return m.throwaway(ctx, kind, source, cache, func(machine string) error {
			run := func(ctx context.Context, in io.Reader, out, log io.Writer, command ...string) error {
				cmd := m.command(ctx, machine, root, command...)
				cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, log
				return cmd.Run()
			}
			starting, cancel := context.WithTimeout(ctx, dockerWithin)
			defer cancel()
			if err := run(starting, nil, io.Discard, log, "sh", "-c", startDocker); err != nil {
				return cmp.Or(context.Cause(ctx), errCache)
			}
			err := use(run)
			// Or what it was just writing would be missing in the cache.
			ending, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanWithin)
			defer cancel()
			_ = run(ending, nil, io.Discard, io.Discard, "systemctl", "stop", "docker.socket", "docker", "containerd")
			return err
		})
	}
	err = try()
	if errors.Is(err, errCache) { // a power cut can leave a cache behind that nothing can read
		fmt.Fprintln(log, "Starting again with an empty cache")
		if err := m.ForgetCache(ctx, name); err != nil {
			return err
		}
		err = try()
	}
	return err
}

func volumePath(project string) string { return volumes + "/" + url.PathEscape(cachePrefix+project) }

const errNoDisk = InputError("The disk of the VPS is nearly full, so nothing can be built")

// buildDisks shares out what is free. A build is no part of the limits of its project, so without this it could take the
// disk that others need for their data.
func buildDisks(free uint64) (machineGB, cacheGB int, err error) {
	left := int(free/gib) - spareDiskGB
	if left < 2*leastBuildGB {
		return 0, 0, errNoDisk
	}
	machineGB = min(buildDiskGB, max(leastBuildGB, left/3))
	return machineGB, min(cacheDiskGB, left-machineGB), nil
}

// ensureCache makes the cache, or lets the one that is there grow by moreGB.
func (m *Manager) ensureCache(ctx context.Context, name string, moreGB int) error {
	var now struct {
		Config map[string]string `json:"config"`
	}
	var state struct {
		Usage struct {
			Used uint64 `json:"used"`
		} `json:"usage"`
	}
	err := m.incus.call(ctx, http.MethodGet, volumePath(name), nil, &now)
	if err == nil { // without an answer it can grow less, which is no reason not to build
		_ = m.incus.call(ctx, http.MethodGet, volumePath(name)+"/state", nil, &state)
	}
	sizeGB := min(cacheDiskGB, moreGB+int(state.Usage.Used/gib)) // what it holds is no longer free
	if err == nil && now.Config["size"] == gibibytes(sizeGB) {
		return nil
	}
	if err == nil {
		if m.incus.call(ctx, http.MethodPatch, volumePath(name), object{"config": map[string]string{"size": gibibytes(sizeGB)}}, nil) == nil {
			return nil
		}
		err = m.ForgetCache(ctx, name) // it holds more than that
	} else if isStatus(err, http.StatusNotFound) {
		err = nil
	}
	if err != nil {
		return err
	}
	return m.incus.call(ctx, http.MethodPost, volumes, object{
		"name": cachePrefix + name, "content_type": "filesystem", "description": "What builds of project " + name + " have stored",
		// Each machine has other user numbers. Without this, Incus would change the owner of each file for each build.
		"config": map[string]string{"size": gibibytes(sizeGB), "security.shifted": "true"},
	}, nil)
}

// ForgetCache deletes what the builds of a project have stored. None of them may be running.
func (m *Manager) ForgetCache(ctx context.Context, name string) error {
	err := m.incus.call(ctx, http.MethodDelete, volumePath(name), nil, nil)
	if isStatus(err, http.StatusNotFound) {
		return nil
	}
	return err
}

// CleanAppBuilds deletes what builds left behind when the VPS stopped in the middle, and the caches of projects that are
// gone. No build of an app may be running.
func (m *Manager) CleanAppBuilds(ctx context.Context, isThere func(project string) bool) error {
	return errors.Join(
		m.discard(ctx, func(name string) bool { return strings.HasPrefix(name, appBuildPrefix) }),
		m.dropCaches(ctx, isThere),
	)
}

func (m *Manager) dropCaches(ctx context.Context, isKept func(project string) bool) error {
	names, err := m.caches(ctx)
	for _, name := range names {
		if !isKept(name) {
			err = errors.Join(err, m.ForgetCache(ctx, name))
		}
	}
	return err
}

// caches are the projects that have one.
func (m *Manager) caches(ctx context.Context) (projects []string, err error) {
	var found []struct {
		Name string `json:"name"`
	}
	err = m.incus.call(ctx, http.MethodGet, volumes+"?recursion=1", nil, &found)
	for _, v := range found {
		if name, isOurs := strings.CutPrefix(v.Name, cachePrefix); isOurs {
			projects = append(projects, name)
		}
	}
	return projects, err
}
