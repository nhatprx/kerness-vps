// Package hostupdate updates the programs on the computer that runs the VPS, and puts the old ones back when that fails.
// It runs with all rights, but the VPS may start it, and the VPS is the less trusted side. So nobody tells it a version, an
// address or a file: it asks GitHub itself, believes only the key in this program, and refuses what is not newer than this
// program. What is special about Windows, Linux or macOS is in cmd/vps-setup.
package hostupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/release"
)

// An update can end at any moment, also in a power cut, and still leaves programs that work:
//
// The folder "previous" holds what the update replaces, and exists only while the update is not finished. It gets its name
// when it is complete, and loses it when the new version has proved itself. Whoever finds it, puts it back: this program
// after a failure, or the next start of it, which has to come by itself when the computer starts. The old program does
// that, so it does not matter how broken the new one is. Doing it twice does no harm.

var (
	// betweenTries is why a VPS that was taken over cannot keep this computer busy.
	betweenTries  = 10 * time.Minute
	installWithin = 10 * time.Minute
	restartWithin = 2 * time.Minute
)

// ErrBusy also comes when somebody has the installer open.
var ErrBusy = errors.New("The programs on this computer are being updated or installed right now. Try again later")

// Host is a computer with an installation. All its files must be of the kind that Replace is for.
type Host struct {
	Folder    string   // for the status, which everybody may read. Only administrators may write there
	Work      string   // is there already. Only administrators may write there too: a program in it runs with all rights
	Installed string   // the version of this program
	Keep      []string // the files to put back, with their whole paths. Those that are not there yet are deleted instead

	Latest func(context.Context) (release.Release, error) // release.Latest when it is nil

	// Install starts the new vps-setup, and has no error only when the new programs run and work. It must not return
	// before everything that it started has ended, also when the context ends: it would go on changing files while the old
	// ones are put back.
	Install func(ctx context.Context, program string) error

	// Restart ends the programs that still run, which can be the new ones, and starts them again after the old files were
	// put back.
	Restart func(ctx context.Context) error

	cut func() // is where tests cut the power
}

// Run puts back what an update left behind that was cut off. With now it then looks for a new version and installs it. How
// that ended is in the status. An error is only what the status does not say, or what the next start has to repair.
func (h Host) Run(ctx context.Context, now bool) error {
	unlock, err := lock(h.work("lock"))
	if err != nil {
		return err
	}
	defer unlock()
	if exists(h.work("previous")) {
		// This may be the new program, which must not go on as if it were the installed one. So it ends here, also with now.
		if now { // when that is stuck, the VPS could restart the programs all the time. The start of the computer always tries
			if err := h.count("wentBack"); err != nil {
				return err
			}
		}
		log.Print("An update was cut off. Going back to the version before it")
		return h.undo(ctx, "The update was interrupted")
	}
	cleaned := h.clean() // first, because what was left behind can fill the disk, and then no status can be written
	if s, err := ReadStatus(h.Folder); err != nil {
		log.Printf("The last status cannot be read: %v", err)
	} else if s != nil && !s.ended() {
		if s.Stage = Done; h.Installed != s.Version || s.Version == "" { // neither has one in a build for development
			s.Stage, s.Error = Refused, "The update was interrupted"
		}
		if err := writeStatus(h.Folder, *s); err != nil {
			return err
		}
	}
	h.step()
	if cleaned != nil || !now {
		return cleaned
	}
	return h.update(ctx)
}

// TakeOver is for an installer that somebody opens by hand. It replaces everything anyway, so nothing is put back over it
// later. Until done is called, no update starts.
//
// Call it after the last question, right before the first file changes: it throws the way back of an update away that was
// cut off, and without an installation after that, half of the new programs would stay.
func TakeOver(work string) (done func(), err error) {
	unlock, err := lock(filepath.Join(work, "lock"))
	if err != nil {
		return nil, err
	}
	h := Host{Work: work}
	if exists(h.work("previous")) {
		err = h.finish()
	}
	if err = errors.Join(err, h.clean()); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

func (h Host) work(names ...string) string {
	return filepath.Join(append([]string{h.Work}, names...)...)
}

func (h Host) step() {
	if h.cut != nil {
		h.cut()
	}
}

func (h Host) update(ctx context.Context) error {
	s := Status{From: h.Installed}
	enter := func(stage Stage) error {
		log.Printf("Update of the programs: %s %s", stage, s.Version)
		s.Stage = stage
		err := writeStatus(h.Folder, s)
		h.step()
		return err
	}
	refuse := func(reason error) error {
		if ctx.Err() != nil {
			reason = errStopped
		}
		log.Print(reason)
		s.Error = reason.Error()
		return errors.Join(h.clean(), enter(Refused)) // in this order, see Run
	}

	if err := h.count("tried"); err != nil {
		return refuse(err)
	}
	if err := enter(Downloading); err != nil {
		return err
	}
	r, err := h.latest(ctx)
	if s.Version = r.Version; err == nil {
		err = enter(Downloading) // now with the version
	}
	if err != nil {
		return refuse(err)
	}
	program, err := h.download(ctx, r)
	if err == nil {
		err = h.keep(r.Version)
	}
	if err != nil {
		return refuse(err)
	}

	if err = enter(Installing); err == nil {
		err = h.install(ctx, program)
	}
	if err == nil {
		err = h.finish()
	}
	if err != nil {
		log.Printf("Going back to %s: %v", h.Installed, err)
		return h.undo(ctx, err.Error())
	}
	return errors.Join(h.clean(), enter(Done))
}

var errStopped = errors.New("The update was stopped")

// count also counts tries that fail, or that find nothing new. A clock that was put back does not block anything.
func (h Host) count(what string) error {
	path := h.work(what)
	if info, err := os.Stat(path); err == nil {
		if since := time.Since(info.ModTime()); since >= 0 && since < betweenTries {
			return fmt.Errorf("The last try was only a moment ago. Try again in %d min", (betweenTries-since+time.Minute-1)/time.Minute)
		}
	}
	now := time.Now()
	return errors.Join(os.WriteFile(path, nil, 0o600), os.Chtimes(path, now, now))
}

// latest is only for a version that this program may be replaced with.
func (h Host) latest(ctx context.Context) (release.Release, error) {
	if h.Installed == "" {
		return release.Release{}, errors.New("The programs on this computer are a build for development, which gets no updates")
	}
	latest := h.Latest
	if latest == nil {
		latest = release.Latest
	}
	r, err := latest(ctx)
	if err == nil && !release.IsNewer(r.Version, h.Installed) {
		err = fmt.Errorf("Version %s is not newer than version %s on this computer, so it is refused", r.Version, h.Installed)
	}
	return r, err
}

func (h Host) download(ctx context.Context, r release.Release) (program string, err error) {
	file := release.Program("vps-setup", runtime.GOOS, runtime.GOARCH)
	program = h.work("new", file)
	if err := os.Mkdir(h.work("new"), 0o700); err != nil {
		return "", err
	}
	if err := r.Download(ctx, file, program, nil); err != nil {
		return "", err
	}
	h.step()
	return program, os.Chmod(program, 0o700)
}

func (h Host) install(ctx context.Context, program string) error {
	limited, cancel := context.WithTimeout(ctx, installWithin)
	defer cancel()
	err := h.Install(limited, program)
	h.step()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return errStopped
	case limited.Err() != nil:
		return fmt.Errorf("The installation was not finished after %d minutes", installWithin/time.Minute)
	}
	return fmt.Errorf("The installation failed: %w", err)
}

// kept is the list in "previous". The program that puts the files back can be of another version than the one that kept
// them, and then has another list of its own. So it only believes this one.
type kept struct {
	Version string     `json:"version"`
	From    string     `json:"from"`
	Files   []keptFile `json:"files"` // the copy of each has its number as its name
}

type keptFile struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
}

func (h Host) keep(version string) error {
	making := h.work("previous.new")
	if err := os.Mkdir(making, 0o700); err != nil {
		return err
	}
	list := kept{Version: version, From: h.Installed}
	for i, path := range h.Keep {
		err := copyFile(path, filepath.Join(making, strconv.Itoa(i)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		list.Files = append(list.Files, keptFile{path, err == nil})
		h.step()
	}
	raw, err := json.Marshal(list)
	if err == nil {
		err = writeFile(filepath.Join(making, "files.json"), raw, 0o600)
	}
	if err != nil {
		return err
	}
	h.flush()
	h.step()
	return h.rename(making, h.work("previous"))
}

func (h Host) kept() (list kept, err error) {
	raw, err := os.ReadFile(h.work("previous", "files.json"))
	if err == nil {
		err = json.Unmarshal(raw, &list)
	}
	return list, err
}

// flushAll is replaced by tests that would write to the disk thousands of times.
var flushAll = flush

// flush is best effort: each file was written to the disk by itself already, but not the names, and not what the new
// installer wrote.
func (h Host) flush() {
	flushAll(append([]string{h.Work}, h.Keep...))
}

func (h Host) rename(from, to string) error {
	err := patiently(func() error { return os.Rename(from, to) })
	h.flush()
	h.step()
	return err
}

// finish is the moment from which the programs stay as they are.
func (h Host) finish() error {
	h.flush()
	h.step()
	return h.rename(h.work("previous"), h.work("finished"))
}

func (h Host) clean() error {
	for _, path := range h.Keep {
		removeLeftovers(path)
	}
	var errs []error
	for _, name := range []string{"new", "previous.new", "finished"} {
		errs = append(errs, patiently(func() error { return os.RemoveAll(h.work(name)) }))
	}
	return errors.Join(errs...)
}

// What undo adds to the reason. It is only true for that time.
const (
	halfway    = ". Going back did not work completely: "
	notStarted = ". The old programs could not be started: "
)

// undo puts everything in "previous" back. It goes on after an error, because half of it is better than nothing.
func (h Host) undo(ctx context.Context, reason string) error {
	// A full disk is a likely reason to be here. Without the download there is room for the old files. If this does not work,
	// the same call at the end says so.
	_ = h.clean()
	list, err := h.kept()
	s := Status{Stage: Undone, Version: list.Version, From: list.From, Error: reason}
	// It can have been cut off while it went back, and then the reason is known.
	if last, err := ReadStatus(h.Folder); err == nil && last != nil && last.Stage == Undone && last.Version == s.Version {
		s.Error, _, _ = strings.Cut(last.Error, halfway)
		s.Error, _, _ = strings.Cut(s.Error, notStarted)
	}
	errs := []error{err}
	for i, file := range list.Files {
		errs = append(errs, h.putBack(file, h.work("previous", strconv.Itoa(i))))
		h.step()
	}
	h.flush()
	filesErr := errors.Join(errs...)
	if filesErr != nil {
		s.Error += halfway + filesErr.Error()
	}

	// Also when this computer is just shutting down: if there is no time for it, the next start does it again.
	restart, cancel := context.WithTimeout(context.WithoutCancel(ctx), restartWithin)
	defer cancel()
	err = h.Restart(restart)
	h.step()
	if err != nil {
		if filesErr == nil {
			s.Error += notStarted + err.Error()
		}
		err = fmt.Errorf("The old programs could not be started: %w", err)
	}
	err = errors.Join(filesErr, err)
	notWritten := writeStatus(h.Folder, s)
	h.step()
	if filesErr == nil {
		// Even if they did not start. Trying that again would not help, and would block every update from now on.
		err = errors.Join(err, h.finish(), h.clean())
		if notWritten != nil { // there may be room for it now
			notWritten = writeStatus(h.Folder, s)
		}
	}
	return errors.Join(err, notWritten)
}

func (h Host) putBack(file keptFile, copied string) error {
	if !file.Exists {
		return remove(file.Path)
	}
	if isSame(file.Path, copied) {
		return nil
	}
	return Replace(copied, file.Path)
}
