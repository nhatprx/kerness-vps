package project

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// The names are longer than a project's may be, so that the two never meet.
	buildPrefix         = "vps-control-website-build-run-"
	functionBuildPrefix = "vps-control-function-build-run-"
	templatePrefix      = "vps-control-website-build-template-"
	buildNetwork        = "vps-control-website-builds"
	buildImage          = "debian/13"

	buildDiskGB   = 10
	prepareWithin = 30 * time.Minute // mostly downloads
	buildWithin   = 15 * time.Minute
	cleanWithin   = 2 * time.Minute

	noFolder = 97 // the exit code for an output folder that is not there
	// The exit codes of build.sh when it cannot begin.
	noAddress  = 96
	noInternet = 95
	mostDenied = 8 // lines of the kernel that a log gets
)

// Build is one run of somebody else's code, in a container of its own that is deleted afterwards.
type Build struct {
	Person     string    // for whom it is, see Turns
	IsFunction bool      // and not a website
	Source     io.Reader // a tar file with the code
	Script     string    // for sh. It may contain secrets
	Output     string    // the folder with the result, inside the code
	Log        io.Writer
	Receive    func(tar io.Reader) error // reads the result, which is not to be trusted
}

// runBuild gives the network a moment, because a container starts faster than it gets its address.
const runBuild = `cd /build/code && script=$(cat) && exec </dev/null || exit
tries=0; until getent hosts registry.npmjs.org >/dev/null || [ $tries = 30 ]; do tries=$((tries + 1)); sleep 1; done
if [ $tries != 30 ]; then :
elif [ -n "$(hostname -I | xargs)" ]; then echo "The internet does not answer. The build goes on without it."
else echo "This container got no network address. The build goes on without internet."; fi
eval "$script"`

// begin is the first part of what makes a machine for builds.
//
//go:embed machine.sh
var begin string

// installNode is the next part for all machines that need Node.js or Python.
//
//go:embed node.sh
var installNode string

// prepareBuilds makes the machine that every build starts from.
//
//go:embed build.sh
var prepareBuilds string

// purpose is a kind of build with a machine of its own.
type purpose struct {
	prefix, template string // of the names of its containers
	recipe           string
	processes        string // the most at a time, also threads
	diskGB           int
}

var (
	websites  = purpose{buildPrefix, templatePrefix, begin + installNode + prepareBuilds, "2048", buildDiskGB}
	appBuilds = purpose{appBuildPrefix, appTemplatePrefix, begin + prepareAppBuilds, "4096", buildDiskGB}
	// functionBuilds start from the same machine as those of websites. They have a name of their own, because CleanBuilds
	// deletes what has that of the others.
	functionBuilds = purpose{functionBuildPrefix, templatePrefix, websites.recipe, "2048", buildDiskGB}
)

// isHidden says whether an instance is one of those that nobody sees.
func isHidden(name string) bool {
	return slices.ContainsFunc([]string{buildPrefix, functionBuildPrefix, templatePrefix, appBuildPrefix, appTemplatePrefix, functionPreparePrefix, functionTemplatePrefix, functionsPrefix}, func(prefix string) bool {
		return strings.HasPrefix(name, prefix)
	})
}

// Build runs b with the network rules of a project. The code sees neither the VPS nor any project.
func (m *Manager) Build(ctx context.Context, b Build) error {
	done, err := m.Turn(ctx, b.Person, func() { fmt.Fprintln(b.Log, "Another build is running on the VPS. This one waits for its turn") })
	if err != nil {
		return err
	}
	defer done()
	kind := websites
	if b.IsFunction {
		kind = functionBuilds
	}
	template, err := m.buildTemplate(ctx, kind, b.Log)
	if err != nil {
		return fmt.Errorf("Could not prepare the machine for builds: %w", err)
	}
	ctx, cancel := context.WithTimeoutCause(ctx, buildWithin, fmt.Errorf("The build took longer than %.0f minutes", buildWithin.Minutes()))
	defer cancel()
	free, _, err := m.Space(ctx)
	if err != nil {
		return fmt.Errorf("Could not find out how much disk is free: %w", err)
	}
	if kind.diskGB, _, err = buildDisks(free); err != nil {
		return err
	}
	return m.throwaway(ctx, kind, object{"type": "copy", "source": template, "instance_only": true}, nil, func(name string) error {
		if err := m.exec(ctx, name, builder, b.Source, b.Log, "tar", "-x", "-f", "-", "-C", "/build/code"); err != nil {
			return fmt.Errorf("Could not copy the code into the build: %w", err)
		}
		// The script comes in through a pipe, because everybody on the VPS can read the arguments of a program.
		err := m.exec(ctx, name, builder, strings.NewReader(b.Script), b.Log, "sh", "-c", runBuild)
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("The build ended with exit code %d. See its log", exit.ExitCode())
		}
		if err != nil {
			return err
		}
		return m.receive(ctx, name, b)
	})
}

// CleanBuilds deletes what builds of websites left behind when the VPS stopped in the middle. None may be running.
func (m *Manager) CleanBuilds(ctx context.Context) error {
	return m.discard(ctx, func(name string) bool { return strings.HasPrefix(name, buildPrefix) })
}

func (m *Manager) discard(ctx context.Context, isOld func(name string) bool) error {
	var found []instance
	if err := m.incus.call(ctx, http.MethodGet, "/1.0/instances?recursion=1", nil, &found); err != nil {
		return err
	}
	var failed error
	for _, i := range found {
		if isOld(i.Name) {
			failed = errors.Join(failed, m.remove(ctx, i.Name))
		}
	}
	return failed
}

// buildTemplate returns the name of the machine that builds are copied from. It is made again when its recipe
// changes, and once a month for the security updates.
func (m *Manager) buildTemplate(ctx context.Context, of purpose, log io.Writer) (string, error) {
	recipe := sha256.Sum256([]byte(buildImage + of.recipe + time.Now().UTC().Format("2006-01")))
	template := of.template + hex.EncodeToString(recipe[:6])
	err := m.incus.call(ctx, http.MethodGet, instancePath(template), nil, nil)
	if err == nil || !isStatus(err, http.StatusNotFound) {
		return template, err
	}
	fmt.Fprintln(log, "Preparing the machine for builds. This happens once a month and takes a few minutes.")
	ctx, cancel := context.WithTimeoutCause(ctx, prepareWithin, errors.New("The downloads took too long"))
	defer cancel()
	if err := m.ensureACL(ctx); err != nil {
		return "", err
	}
	if err := m.incus.call(ctx, http.MethodGet, networkPath(bridge(buildNetwork)), nil, nil); isStatus(err, http.StatusNotFound) {
		err = m.createNetwork(ctx, buildNetwork, "Builds of websites")
		if err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	err = m.throwaway(ctx, of, object{"type": "image", "protocol": "simplestreams", "server": imageServer, "alias": buildImage}, nil, func(name string) error {
		if err := m.exec(ctx, name, root, strings.NewReader(of.recipe), log, "sh", "-s"); err != nil {
			return m.whyNoNetwork(ctx, name, log, err)
		}
		if err := m.shutDown(ctx, name); err != nil {
			return err
		}
		// Under its final name only now, so that a half-made one is never used.
		return m.incus.call(ctx, http.MethodPost, instancePath(name), object{"name": template}, nil)
	})
	if err != nil {
		return "", err
	}
	return template, m.discard(ctx, func(name string) bool { return strings.HasPrefix(name, of.template) && name != template })
}

// whyNoNetwork says more about a container that build.sh found without internet.
func (m *Manager) whyNoNetwork(ctx context.Context, name string, log io.Writer, err error) error {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	switch exit.ExitCode() {
	case noInternet:
		return errors.New("The container for builds has an address, but the internet does not answer. Check the connection of the VPS")
	case noAddress:
	default:
		return err
	}
	raw, _ := m.kernelLog(ctx)
	var denied []string
	for line := range strings.Lines(string(raw)) {
		if strings.Contains(line, `apparmor="DENIED"`) && strings.Contains(line, name) {
			denied = append(denied, strings.TrimSpace(line))
		}
	}
	if len(denied) == 0 {
		return errors.New("The container for builds got no network address. The log shows the state of its network services")
	}
	fmt.Fprintf(log, "AppArmor on the VPS refused things to this container, %d in all:\n%s\n", len(denied), strings.Join(denied[:min(len(denied), mostDenied)], "\n"))
	return errors.New("The network of the container for builds did not start, because AppArmor on the VPS stopped programs in it. The log shows which ones")
}

// readKernelLog goes back as far as the preparation of a container may take.
func readKernelLog(ctx context.Context) ([]byte, error) {
	return exec.CommandContext(ctx, "journalctl", "-q", "-o", "cat", fmt.Sprintf("--since=-%dmin", int(prepareWithin.Minutes())), "_TRANSPORT=kernel", "+", "_TRANSPORT=audit").Output()
}

// throwaway starts a container, and deletes it after its use. cache is a disk that it gets on top of its own, or nil.
func (m *Manager) throwaway(ctx context.Context, of purpose, source object, cache map[string]string, use func(name string) error) (err error) {
	suffix := make([]byte, 4)
	rand.Read(suffix)
	name := of.prefix + hex.EncodeToString(suffix)
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanWithin)
		defer cancel()
		if cause := context.Cause(ctx); err != nil && cause != nil {
			err = cause // says more than "killed"
		}
		err = cmp.Or(err, m.remove(clean, name))
	}()
	limits := Limits{CPU: max(1, runtime.NumCPU()/2), MemoryGB: min(4, max(1, int(m.memoryBytes()/gib/2))), DiskGB: of.diskGB}
	config := limits.config()
	config["limits.cpu.priority"] = "1" // projects go first
	config["limits.processes"] = of.processes
	// As a project has it. Without it, AppArmor keeps the systemd of Debian 13 from starting the network on newer kernels.
	config["security.nesting"] = "true"
	config["security.idmap.isolated"] = "true"
	config[guestAPIKey] = "false"
	devices := object{
		"root": limits.root(),
		"eth0": map[string]string{"type": "nic", "name": "eth0", "network": bridge(buildNetwork)},
	}
	if cache != nil {
		devices["cache"] = cache
	}
	err = m.incus.call(ctx, http.MethodPost, "/1.0/instances", object{
		"name": name, "type": "container", "profiles": []string{}, "config": config, "source": source, "devices": devices,
	}, nil)
	if err != nil {
		return err
	}
	if err := m.setState(ctx, name, "start", false); err != nil {
		return err
	}
	return use(name)
}

// Users inside the container. build.sh makes the builder.
const (
	root    = 0
	builder = 1000
)

func (m *Manager) command(ctx context.Context, name string, user int, command ...string) *exec.Cmd {
	id, home := strconv.Itoa(user), "/build"
	if user == root {
		home = "/root"
	}
	cmd := exec.CommandContext(ctx, m.program, append([]string{"exec", name, "-T", "--user", id, "--group", id, "--env", "HOME=" + home, "--"}, command...)...)
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func (m *Manager) exec(ctx context.Context, name string, user int, in io.Reader, log io.Writer, command ...string) error {
	cmd := m.command(ctx, name, user, command...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, log, log
	return cmd.Run()
}

func (m *Manager) receive(ctx context.Context, name string, b Build) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := m.command(ctx, name, builder, "sh", "-c",
		fmt.Sprintf(`cd "/build/code/$1" 2>/dev/null || exit %d; exec tar -c -f - --hard-dereference .`, noFolder), "sh", b.Output)
	cmd.Stderr = b.Log
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	received := b.Receive(out)
	if received != nil {
		cancel() // it may want to go on for ever
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == noFolder {
		return fmt.Errorf("The build did not make the output folder %s", b.Output)
	}
	return cmp.Or(received, err)
}
