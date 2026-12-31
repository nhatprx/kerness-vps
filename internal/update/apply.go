package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/disk"
	"vps-control/internal/release"
)

// An update can end at any moment, also in a power cut, and still leaves a VPS that works:
//
// The folder "previous" holds what the update replaces, and exists only while the update is not finished. It gets its
// name when it is complete, and loses it when the new version has proved itself. Whoever finds it, puts it back:
// this program after a failure, or vps-control-recover.service after a crash and at the start of the VPS, before the
// dashboard. The old program does that, out of "previous" itself. Doing it twice does no harm.
//
// The copy of the dashboard's data is made while no dashboard runs, and gets its name in the same way. From then on
// the new version may have changed the data, so going back also puts the data back, all of it and before the program:
// an old program could misread new data, and give somebody more rights than the owner did.
//
// The copy is used only once. As soon as the data is back it is called "data.done", because the dashboard may run again
// even when something else could not be put back. A later try then repairs the rest, and leaves the data alone.
// While the copy still waits, nothing is put back under a dashboard that runs: it would go on writing, and a later try
// would leave that to the old program.

const (
	dataFolder    = "/var/lib/vps-control"
	program       = "/usr/local/bin/vps-control"
	dashboardUnit = "vps-control.service"
	sitesUnit     = "vps-control-sites.service"
	recoverUnit   = "vps-control-recover.service"
	unitFolder    = "/etc/systemd/system/"

	worksWithin = time.Minute
	steadyFor   = 10 * time.Second
	stopsWithin = 5 * time.Minute
)

// systemFiles are all files that deploy/install.sh may change. What it installs from now on has to fit in here.
var systemFiles = []string{
	unitFolder + "vps-control*",
	unitFolder + "incus.service.d/vps-control.conf",
	program,
	"/usr/local/lib/vps-control/*",
	"/etc/sudoers.d/vps-control",
	"/etc/modprobe.d/vps-control.conf",
	"/etc/ssh/sshd_config.d/vps-control.conf",
}

// root does the work. The fields are what tests replace.
type root struct {
	top       string // of the file system
	installed string // version
	fetch     func(user string) fetcher
	run       func(ctx context.Context, name string, args ...string) (string, error)
	sync      func() // until everything written is safe from a power cut
	works     func(ctx context.Context, version string) error
	patience  time.Duration // with a dashboard that does not stop
}

func newRoot() (root, error) {
	if os.Getuid() != 0 {
		return root{}, errors.New("This needs root")
	}
	r := root{top: "/", installed: release.Version, fetch: fetchAs, run: run, sync: func() { _ = disk.Sync() }, patience: stopsWithin}
	r.works = r.watch
	return r, nil
}

func (r root) path(name string) string { return filepath.Join(r.top, name) }
func (r root) folder(names ...string) string {
	return filepath.Join(append([]string{r.top, folder}, names...)...)
}
func (r root) previous(names ...string) string {
	return r.folder(append([]string{"previous"}, names...)...)
}

// Apply updates the VPS to version, which has to be the newest one.
func Apply(ctx context.Context, version string) error {
	r, err := newRoot()
	if err != nil {
		return err
	}
	return r.apply(ctx, version)
}

// Recover undoes an update that was cut off.
func Recover(ctx context.Context) error {
	r, err := newRoot()
	if err != nil {
		return err
	}
	return r.recover(ctx)
}

// lock is also taken by deploy/install.sh.
func (r root) lock(wait bool) (unlock func(), err error) {
	file, err := os.OpenFile(r.folder("lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(file, wait); err != nil {
		file.Close()
		return nil, err
	}
	return func() { file.Close() }, nil
}

func (r root) apply(ctx context.Context, version string) error {
	unlock, err := r.lock(false)
	if err != nil {
		return err
	}
	defer unlock()
	if !release.Valid(version) { // the dashboard's user has chosen it
		return errBadVersion
	}
	if exists(r.previous()) {
		return errors.Join(errors.New("An earlier update was cut off, so the VPS goes back first. Please try again"), r.undo(ctx, r.interrupted()))
	}
	s := Status{Version: version, From: r.installed}
	enter := func(stage Stage) error {
		log.Printf("Update to %s: %s", version, stage)
		s.Stage = stage
		return writeStatus(r.folder(), s)
	}

	if err := enter(Downloading); err != nil {
		return err
	}
	user, err := r.prepare(ctx, version)
	if err == nil {
		err = r.keepFiles()
	}
	if err != nil {
		log.Print(err)
		s.Error = err.Error()
		return errors.Join(enter(Refused), r.clean())
	}

	if err := r.replaceDashboard(ctx, version, user, enter); err != nil {
		log.Printf("Going back to %s: %v", r.installed, err)
		s.Error = err.Error()
		return r.undo(ctx, s)
	}
	if err := r.finish(); err != nil {
		return err
	}
	return errors.Join(enter(Done), r.clean())
}

func (r root) replaceDashboard(ctx context.Context, version, user string, enter func(Stage) error) error {
	install := func(what string) error {
		if _, err := r.run(ctx, "sh", r.folder("work", "install.sh"), user, what); err != nil {
			return fmt.Errorf("The installation failed: %w", err)
		}
		return nil
	}
	for _, step := range []func() error{
		func() error { return enter(Installing) },
		func() error { return install("parts") },
		func() error { return enter(Switching) },
		func() error { return r.systemctl(ctx, "stop", dashboardUnit) },
		r.keepData,
		func() error { return install("dashboard") },
		func() error { return enter(Checking) },
		func() error { return r.systemctl(ctx, "start", dashboardUnit) },
		func() error { return r.works(ctx, version) },
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// prepare leaves the files of the new version in "work", and returns the user that runs the dashboard.
func (r root) prepare(ctx context.Context, version string) (user string, err error) {
	if err := r.clean(); err != nil {
		return "", err
	}
	out, err := r.run(ctx, "systemctl", "show", "-P", "User", dashboardUnit)
	if user = strings.TrimSpace(out); err == nil && (user == "" || user == "root") {
		err = errors.New("The user that runs the dashboard is not known")
	}
	if err != nil {
		return "", err
	}
	fetch := r.fetch(user)
	newest, err := fetch.latest(ctx)
	if err != nil {
		return "", err
	}
	if !release.IsNewer(newest.Version, r.installed) {
		return "", fmt.Errorf("Version %s is not newer than version %s on the VPS, so it is refused", newest.Version, r.installed)
	}
	if !isNews(newest, r.installed) {
		return "", release.ErrNoFile
	}
	if newest.Version != version {
		return "", fmt.Errorf("The newest version is now %s. Look at what it changes, and update again", newest.Version)
	}
	files, err := r.files()
	if err != nil {
		return "", err
	}
	data, err := filepath.Glob(filepath.Join(r.path(dataFolder), "*"))
	if err != nil {
		return "", err
	}
	free, err := freeSpace(r.folder())
	if err != nil {
		return "", err
	}
	// The copies need room twice: when they are made, and while they are put back.
	if need := 8*newest.Files[forThis].Size + 2*sizeOf(files) + 2*sizeOf(data); free < need {
		return "", fmt.Errorf("The disk of the VPS is too full. An update needs %d MB of free space", need>>20+1)
	}
	if err := os.Mkdir(r.folder("work"), 0o700); err != nil {
		return "", err
	}
	archive := r.folder("work", archiveFile)
	if err := fetch.download(ctx, newest, archive); err != nil {
		return "", err
	}
	return user, errors.Join(unpack(archive, r.folder("work")), os.Remove(archive))
}

// fetchAs downloads with the rights of the dashboard's user. What talks to servers outside does not run as root, and root
// does not open a file that this user could exchange.
func fetchAs(name string) fetcher {
	return func(ctx context.Context, version string, out io.Writer) error {
		who, err := user.Lookup(name)
		if err != nil {
			return err
		}
		uid, err1 := strconv.ParseUint(who.Uid, 10, 32)
		gid, err2 := strconv.ParseUint(who.Gid, 10, 32)
		if err := errors.Join(err1, err2); err != nil {
			return err
		}
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, program, "fetch-release", version)
		cmd.Dir, cmd.Env = "/", []string{"PATH=" + os.Getenv("PATH")}
		if err := runAs(cmd, uint32(uid), uint32(gid)); err != nil {
			return err
		}
		cmd.Stdout, cmd.Stderr, cmd.WaitDelay = out, &stderr, 2*time.Second
		if err := cmd.Run(); err != nil {
			return reason(stderr.String(), err)
		}
		return nil
	}
}

// files are the system files that are there now.
func (r root) files() ([]string, error) {
	var list []string
	for _, pattern := range systemFiles {
		found, err := filepath.Glob(r.path(pattern))
		if err != nil {
			return nil, err
		}
		for _, path := range found {
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
				list = append(list, path)
			}
		}
	}
	return list, nil
}

func (r root) keepFiles() error {
	files, err := r.files()
	if err != nil {
		return err
	}
	making := r.folder("previous.new")
	for _, path := range files {
		to := filepath.Join(making, "files", strings.TrimPrefix(path, r.top))
		if err := errors.Join(os.MkdirAll(filepath.Dir(to), 0o700), replace(path, to)); err != nil {
			return err
		}
	}
	r.sync()
	return r.rename(making, r.previous())
}

func (r root) keepData() error {
	making := r.previous("data.new")
	if err := os.Mkdir(making, 0o700); err != nil {
		return err
	}
	if err := copyFolder(r.path(dataFolder), making); err != nil {
		return err
	}
	r.sync()
	return r.rename(making, r.previous("data"))
}

func (r root) rename(from, to string) error {
	err := os.Rename(from, to)
	r.sync()
	return err
}

// finish is the moment from which the VPS stays as it is.
func (r root) finish() error {
	r.sync()
	return r.rename(r.previous(), r.folder("finished"))
}

func (r root) clean() error {
	return errors.Join(os.RemoveAll(r.folder("work")), os.RemoveAll(r.folder("previous.new")), os.RemoveAll(r.folder("finished")))
}

func (r root) recover(ctx context.Context) error {
	unlock, err := r.lock(true)
	if err != nil {
		return err
	}
	defer unlock()
	if exists(r.previous()) {
		log.Print("An update was cut off. Going back to the version before it")
		return r.undo(ctx, r.interrupted())
	}
	s, err := readStatus(r.folder())
	if err == nil && s != nil && !s.ended() {
		if s.Stage = Done; r.installed != s.Version {
			s.Stage, s.Error = Refused, "The update was interrupted before it changed anything"
		}
		err = writeStatus(r.folder(), *s)
	}
	return errors.Join(err, r.clean())
}

func (r root) interrupted() Status {
	s, err := readStatus(r.folder())
	if err != nil || s == nil {
		s = &Status{From: r.installed}
	}
	if s.Stage != Undone { // otherwise it was cut off while it went back, and the reason is known
		s.Error = "The update was interrupted"
	}
	return *s
}

// undo puts everything in "previous" back. It goes on after an error, because half of it is better than nothing.
func (r root) undo(ctx context.Context, s Status) error {
	hasData := exists(r.previous("data"))
	if hasData {
		// First of all, and at the start of the VPS too: what somebody changes before the old data is back would be lost.
		const why = ". Going back did not work, because the dashboard could not be stopped. What you change before the next start of the VPS will be lost: "
		s.Error, _, _ = strings.Cut(s.Error, why) // from an earlier try
		if err := r.stopDashboard(ctx); err != nil {
			s.Stage, s.Error = Undone, s.Error+why+err.Error()
			return errors.Join(err, writeStatus(r.folder(), s))
		}
	}
	now, err := r.files()
	if err != nil {
		return err
	}
	kept, before := r.previous("files"), []string{}
	err = filepath.WalkDir(kept, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			before = append(before, r.path(strings.TrimPrefix(path, kept)))
		}
		return err
	})
	if err != nil {
		return err
	}
	copyOf := func(path string) string { return filepath.Join(kept, strings.TrimPrefix(path, r.top)) }
	var changed []string
	for _, path := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(now, before)))) {
		if !same(path, copyOf(path)) {
			changed = append(changed, path)
		}
	}

	// The new units stop before they are replaced: only they know what they have set up. A unit that stays as it is, with
	// another program, only restarts at the end, so that sites and domains are away for a moment and not for all of this.
	var restart []string
	for _, path := range now {
		unit, ok := r.unit(path)
		switch {
		case !ok:
		case !slices.Contains(before, path):
			_ = r.systemctl(ctx, "disable", "--now", unit)
		case unit == dashboardUnit && hasData: // stopped already
		case unit == dashboardUnit && slices.Contains(changed, r.path(program)), slices.Contains(changed, path):
			_ = r.systemctl(ctx, "stop", unit)
		case r.isAffected(path, changed):
			restart = append(restart, unit)
		}
	}
	var errs []error
	if hasData {
		err := copyFolder(r.previous("data"), r.path(dataFolder))
		if err == nil {
			r.sync()
			err = r.rename(r.previous("data"), r.previous("data.done"))
		}
		if err != nil {
			// Without the old data the old program must not run. The next start of the VPS tries again.
			s.Stage, s.Error = Undone, s.Error+". Going back did not work: "+err.Error()
			return errors.Join(err, writeStatus(r.folder(), s))
		}
	}
	for _, path := range changed {
		if slices.Contains(before, path) {
			errs = append(errs, replace(copyOf(path), path))
		} else {
			errs = append(errs, os.Remove(path))
		}
	}
	errs = append(errs, r.systemctl(ctx, "daemon-reload")) // also when an earlier try changed the files, and got no further
	r.sync()
	// The new program would change the data, which the old one gets with the next try. So the dashboard stays off until then.
	isOldProgram := same(r.path(program), copyOf(r.path(program)))
	err = errors.Join(errs...)
	if s.Stage = Undone; err != nil {
		s.Error += ". Going back did not work completely: " + err.Error()
	}
	err = errors.Join(err, writeStatus(r.folder(), s))
	if err == nil {
		err = errors.Join(r.finish(), r.clean())
	}
	// At the start of the VPS the dashboard waits for this program, so this program must not wait for the dashboard.
	for _, path := range before {
		if unit, ok := r.unit(path); ok {
			if unit == dashboardUnit && !isOldProgram {
				continue
			}
			if !slices.Contains(now, path) { // the new version did not have it any more
				_ = r.systemctl(ctx, "enable", unit)
			}
			verb := "start"
			if slices.Contains(restart, unit) {
				verb = "restart"
			}
			if state, _ := r.run(ctx, "systemctl", "is-enabled", unit); strings.TrimSpace(state) == "enabled" {
				err = errors.Join(err, r.systemctl(ctx, verb, "--no-block", unit))
			}
		}
	}
	return err
}

// stopDashboard returns nil only when the dashboard does not run. It keeps trying for a while, because systemd can be
// busy, and everything that somebody changes until the next try would be lost.
func (r root) stopDashboard(ctx context.Context) error {
	for start := time.Now(); ; time.Sleep(5 * time.Second) {
		err := r.systemctl(ctx, "stop", dashboardUnit)
		if err == nil {
			return nil
		}
		// systemd also refuses to stop a unit that it could not load, as after an update with a bad one. That must not
		// hold up the way back.
		if state, err := r.show(ctx, dashboardUnit); err == nil && (state["ActiveState"] == "inactive" || state["ActiveState"] == "failed") {
			return nil
		}
		if time.Since(start) >= r.patience {
			return err
		}
	}
}

// unit leaves out the units of the update itself, which may be running this.
func (r root) unit(path string) (name string, ok bool) {
	name = filepath.Base(path)
	return name, filepath.Dir(path) == r.path(unitFolder) && !strings.Contains(name, "@") && name != recoverUnit && !strings.HasSuffix(name, ".new")
}

// isAffected says whether a unit, or a program that it names, is among the changed files.
func (r root) isAffected(unit string, changed []string) bool {
	text, _ := os.ReadFile(unit)
	return slices.ContainsFunc(changed, func(path string) bool {
		return path == unit || bytes.Contains(text, []byte("/"+strings.TrimPrefix(strings.TrimPrefix(path, r.top), "/")))
	})
}

func (r root) systemctl(ctx context.Context, args ...string) error {
	_, err := r.run(ctx, "systemctl", args...)
	return err
}

func (r root) show(ctx context.Context, unit string) (map[string]string, error) {
	out, err := r.run(ctx, "systemctl", "show", "-p", "NRestarts", "-p", "MainPID", "-p", "ActiveState", unit)
	state := map[string]string{}
	for line := range strings.Lines(out) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		state[name] = value
	}
	return state, err
}

// watch waits until the dashboard works, and then for a while longer.
func (r root) watch(ctx context.Context, version string) error {
	var steadySince time.Time
	pid := ""
	for start := time.Now(); ; time.Sleep(time.Second) {
		state, err1 := r.show(ctx, dashboardUnit)
		sites, err2 := r.show(ctx, sitesUnit)
		if err := errors.Join(err1, err2); err != nil {
			return err
		}
		if state["NRestarts"] != "0" || state["ActiveState"] == "failed" || (pid != "" && pid != state["MainPID"]) {
			return fmt.Errorf("Version %s stops by itself. The log of %s says why", version, dashboardUnit)
		}
		if sites["NRestarts"] != "0" || sites["ActiveState"] == "failed" {
			return fmt.Errorf("The web server for static sites of version %s stops by itself. The log of %s says why", version, sitesUnit)
		}
		err := askHealth(ctx, healthSocket, version)
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.New("it does not answer")
		}
		if err == nil && !isPortOpen() {
			err = fmt.Errorf("the UDP port %d is closed", port)
		}
		switch {
		case err != nil && (!steadySince.IsZero() || time.Since(start) > worksWithin):
			return fmt.Errorf("Version %s does not work: %w", version, err)
		case err == nil && steadySince.IsZero():
			steadySince, pid = time.Now(), state["MainPID"]
		case err == nil && time.Since(steadySince) > steadyFor:
			return nil
		}
	}
}

// run shows what a failed command printed in the log, and gives the end of it as the reason.
func run(ctx context.Context, name string, args ...string) (string, error) {
	var stdout, all bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = "/", append(os.Environ(), "LC_ALL=C")
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&stdout, &all), &all
	if err := cmd.Run(); err != nil {
		if !slices.Contains(args, "is-enabled") {
			log.Printf("%s %s: %v\n%s", name, strings.Join(args, " "), err, all.String())
		}
		return stdout.String(), reason(all.String(), err)
	}
	return stdout.String(), nil
}

func reason(output string, err error) error {
	if output = strings.TrimSpace(output); output == "" {
		return err
	}
	return errors.New(strings.ToValidUTF8(output[max(0, len(output)-500):], ""))
}
