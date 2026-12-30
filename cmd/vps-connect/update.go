package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"vps-control/internal/release"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// The VPS only says that there may be something new. What this program becomes is in the list that the owner signed, and
// a new version takes its place only after it reached the VPS.

// Tests change these. They cannot wait that long.
var (
	lookAfter = time.Minute // the VPS may just have started again
	lookEvery = 6 * time.Hour
	// lookAgain is for after a failure. It is also the least time between two questions to GitHub: a VPS in wrong hands
	// could have this program ask all the time.
	lookAgain = time.Hour
	tryWithin = 30 * time.Second
)

// skippedFile has the version that did not work on this computer. A later one gets its own try.
const skippedFile = "skipped"

var errNotTaken = errors.New("The new version could not reach your VPS, so the one from before stays")

// newVersion ends a connection, because two programs cannot use a key at the same time.
type newVersion struct{ version, path string }

func (n newVersion) Error() string { return "Version " + n.version + " is ready" }

// lookout looks for newer versions while there is a connection.
type lookout struct {
	program string    // the installed program. Empty in a window, which only says that there is a newer version
	asked   time.Time // GitHub
	said    string    // what is in the log already
}

func (l *lookout) say(text string) {
	if text != l.said {
		l.said = text
		log.Print(text)
	}
}

// watch returns nil when ctx ends, and otherwise a program that waits for its try.
func (l *lookout) watch(ctx context.Context, conn *tunnel.Connection) *newVersion {
	if release.Version == "" {
		return nil
	}
	for wait := lookAfter; ; {
		pause(ctx, wait)
		if ctx.Err() != nil {
			return nil
		}
		wait = lookEvery
		clean(l.program, ".old", ".new")
		version, err := askVersion(ctx, conn)
		if err != nil || version == "" { // an older VPS, or one that is still trying its own update
			wait = lookAgain
			continue
		}
		if !release.IsNewer(version, release.Version) {
			continue
		}
		if time.Since(l.asked) < lookAgain {
			wait = lookAgain
			continue
		}
		l.asked = time.Now()
		found, err := l.look(ctx)
		if found != nil {
			return found
		}
		if err != nil && ctx.Err() == nil {
			l.say(err.Error())
			wait = lookAgain
		}
	}
}

// look gets the newest version, if this program can use it.
func (l *lookout) look(ctx context.Context) (*newVersion, error) {
	newest, err := release.Latest(ctx)
	if err != nil || !release.IsNewer(newest.Version, release.Version) {
		return nil, err
	}
	if l.program == "" {
		l.say("There is a newer version of VPS Connect, " + newest.Version + ": https://github.com/nhatprx/vps-controller/releases/latest")
		return nil, nil
	}
	if raw, _ := os.ReadFile(beside(l.program, skippedFile)); strings.TrimSpace(string(raw)) == newest.Version {
		return nil, nil
	}
	path, err := download(ctx, newest, l.program, nil)
	if err != nil {
		return nil, err
	}
	return &newVersion{newest.Version, path}, nil
}

// takeOver is true when the new version runs instead of this program, which has to end now.
func (l *lookout) takeOver(ctx context.Context, found *newVersion, keyFile string) bool {
	if err := change(ctx, l.program, found.path, keyFile); err != nil {
		if ctx.Err() != nil {
			return false
		}
		l.say(err.Error())
		// Without a VPS or a network, no version can reach it.
		if errors.Is(err, errNotTaken) && reach(ctx, keyFile) == nil {
			if err := replace(beside(l.program, skippedFile), []byte(found.version+"\n"), 0o600); err != nil {
				log.Print(err)
			}
		}
		return false
	}
	log.Printf("Version %s takes the place of %s", found.version, release.Version)
	if err := system.next(l.program, keyFile, beside(l.program, installedLog)); err != nil {
		log.Print(err) // this one can go on. The new one comes with the next start
		return false
	}
	return true
}

// change puts the program at fresh in the place of the installed one, but only when it can reach the VPS. Nobody else
// may be connected with this key meanwhile. Nothing stays at fresh.
func change(ctx context.Context, program, fresh, keyFile string) error {
	var err error
	if runtime.GOOS == "windows" {
		err = changeInPlace(ctx, program, fresh, keyFile)
	} else if err = try(ctx, fresh, keyFile); err == nil {
		err = os.Rename(fresh, program)
	}
	if err != nil {
		_ = os.Remove(fresh)
		return err
	}
	_ = os.Remove(beside(program, skippedFile))
	return nil
}

// beforeFile is the program from before while a new one has its try under the installed name. As long as it is there, the
// installed program has not passed, and nobody deletes this one.
const beforeFile = "vps-connect.before"

func isInTry(program string) bool {
	_, err := os.Stat(beside(program, beforeFile))
	return !errors.Is(err, os.ErrNotExist)
}

// changeInPlace tries the new program where it will stay. Anywhere else, Windows would ask the person at the screen
// about the firewall, and once more for every version. A program that runs can be renamed there, but not replaced.
func changeInPlace(ctx context.Context, program, fresh, keyFile string) error {
	if _, err := putBack(program); err != nil {
		return err
	}
	before := beside(program, beforeFile)
	if err := move(program, before); err != nil {
		return err
	}
	err := move(fresh, program)
	if err == nil {
		err = try(ctx, program, keyFile)
	}
	if err == nil {
		if err = move(before, beside(program, randomName(".old"))); err == nil {
			return nil
		}
	}
	_, failed := putBack(program)
	return errors.Join(err, failed)
}

// putBack ends a try that failed or was cut off: the program from before gets its place back. It is false when there was
// no try.
func putBack(program string) (bool, error) {
	if !isInTry(program) {
		return false, nil
	}
	before := beside(program, beforeFile)
	if os.Rename(before, program) == nil {
		return true, nil
	}
	// The other one still runs. It may be this program.
	aside := beside(program, randomName(".old"))
	if err := move(program, aside); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := move(before, program); err != nil {
		return false, errors.Join(err, move(aside, program)) // it can do this again at its next start
	}
	return true, nil
}

// stepBack is the first thing that the copy in the background does. When the computer was turned off during a try, this
// is the version that had it. Then the one from before runs instead, and this program has to end now. That one looks for
// a new version again, and gives it a whole try.
func stepBack(program, keyFile string) bool {
	isBack, err := putBack(program)
	if err == nil && isBack {
		log.Printf("The try of version %s was cut off, so the one from before goes on", release.Version)
		err = system.next(program, keyFile, beside(program, installedLog))
	}
	if err != nil {
		log.Print(err)
	}
	return isBack && err == nil
}

// move has patience, because on Windows a virus scanner may hold on to a new file for a moment.
func move(from, to string) error {
	for n := 0; ; n++ {
		err := os.Rename(from, to)
		if err == nil || n == 20 || errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// try starts the program at path to see whether it can reach the VPS.
func try(ctx context.Context, path, keyFile string) error {
	ctx, cancel := context.WithTimeout(ctx, tryWithin+5*time.Second) // it should end by itself before
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "try", keyFile)
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := runWithUs(cmd); err != nil {
		return fmt.Errorf("%w. %s", errNotTaken, cmp.Or(strings.TrimSpace(string(out.Next(500))), err.Error()))
	}
	return nil
}

// reach is what a new version does in its try. Tests replace it where they cannot have a tunnel.
var reach = reachVPS

func reachVPS(ctx context.Context, keyFile string) error {
	key, err := tunnel.OpenKeyFile(keyFile)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, tryWithin)
	defer cancel()
	for {
		conn, now := key.Connect(ctx)
		if now == nil {
			_, now = askVersion(ctx, conn)
			conn.Close()
		}
		if now == nil {
			return nil
		}
		if err == nil || ctx.Err() == nil { // what the end of the time cut off says less than the try before
			err = now
		}
		pause(ctx, time.Second) // the VPS may be starting
		if ctx.Err() != nil {
			return err
		}
	}
}

// askVersion returns the version of the VPS. It is empty while the VPS does not know yet whether it stays with that one.
func askVersion(ctx context.Context, conn *tunnel.Connection) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+tunnel.ServerIP.String()+tunnel.VersionPath, nil)
	if err != nil {
		return "", err
	}
	transport := &http.Transport{DialContext: conn.Dial, DisableKeepAlives: true}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var answer struct{ Version *string }
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(&answer) != nil || answer.Version == nil {
		return "", errors.New("The VPS does not say which version it has")
	}
	return *answer.Version, nil
}

// download puts the program of this version next to the installed one, ready to start.
func download(ctx context.Context, r release.Release, program string, progress func(done, total int64)) (string, error) {
	path := beside(program, randomName(".new"))
	if err := r.Download(ctx, release.Program("vps-connect", runtime.GOOS, runtime.GOARCH), path, progress); err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return "", errors.Join(err, os.Remove(path))
	}
	return path, nil
}

func beside(program, name string) string { return filepath.Join(filepath.Dir(program), name) }

// randomName is for files that clean deletes. A running copy and an update by hand never get in the way of each other.
func randomName(ending string) string { return leftoverPrefix + rand.Text() + ending }

const leftoverPrefix = "vps-connect-"

// clean deletes what earlier updates left behind. Windows does not delete a program that still runs, so this comes again.
// A new file may be one that an update by hand is just downloading, so only one that nobody writes to any more goes.
func clean(program string, endings ...string) {
	files, _ := os.ReadDir(filepath.Dir(program))
	for _, file := range files {
		for _, ending := range endings {
			if program == "" || !strings.HasPrefix(file.Name(), leftoverPrefix) || !strings.HasSuffix(file.Name(), ending) {
				continue
			}
			if info, err := file.Info(); err == nil && (ending != ".new" || time.Since(info.ModTime()) > time.Hour) {
				_ = os.Remove(beside(program, file.Name()))
			}
		}
	}
}

// installedVersion asks the installed program, or the one from before while a new one has its try and has not passed yet. It is
// empty when that has none, or does not work.
func installedVersion(ctx context.Context, program string) string {
	version := ""
	for try := 0; try < 2 && version == ""; try++ { // a try can end, and take the file away, just when it is asked
		if before := beside(program, beforeFile); isInTry(program) {
			version = versionOf(ctx, before)
		} else {
			version = versionOf(ctx, program)
		}
	}
	return version
}

func versionOf(ctx context.Context, program string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, program, "version").Output()
	if version := strings.TrimSpace(string(out)); release.Valid(version) {
		return version
	}
	return ""
}

// update does at once, and by hand, what the copy in the background does by itself.
func update(ctx context.Context, screen *terminal.Screen) error {
	const looking, downloading, trying, connecting = "Look for a new version", "Download it", "Try it", "Connect to your VPS"
	keyFile, err := installedKey()
	if err != nil {
		return err
	}
	if release.Version == "" {
		return errors.New("This program was built for development, so it does not look for new versions")
	}
	program := programIn(filepath.Dir(keyFile))
	screen.Card("VPS Connect", release.Version, terminal.Row{Text: "Gets the newest version from GitHub."})
	steps := screen.Steps(looking)
	defer func() { steps.End() }()
	var newest release.Release
	err = steps.Run(looking, func(step *terminal.Step) (err error) {
		if newest, err = release.Latest(ctx); err == nil {
			step.Result(newest.Version)
		}
		return err
	})
	if err != nil {
		return err
	}
	steps.End()
	// This program may be an older download, and somebody who can hide releases at GitHub could show it an old list. That
	// must not take the installed one back.
	if has := installedVersion(ctx, program); has != "" && !release.IsNewer(newest.Version, has) && !release.IsNewer(release.Version, has) && has != release.Version {
		screen.Success("The installed version is the newest", terminal.Row{Name: "Version", Text: has})
		return nil
	}
	if !release.IsNewer(newest.Version, release.Version) {
		// The installed one may be older than this one, or this one is installed but has not passed its try.
		if self, err := os.Executable(); err != nil || !isSameFile(self, program) || isInTry(program) {
			return reinstall(ctx, screen, whenNewer{})
		}
		screen.Success("This is the newest version", terminal.Row{Name: "Version", Text: release.Version})
		return nil
	}

	steps = screen.Steps(downloading, trying, connecting)
	var fresh string
	err = steps.Run(downloading, func(step *terminal.Step) (err error) {
		fresh, err = download(ctx, newest, program, step.Transfer)
		return err
	})
	if err != nil {
		return err
	}
	if err := steps.Run(trying, func(*terminal.Step) error { return changeInstalled(ctx, program, fresh, keyFile) }); err != nil {
		return err
	}
	if err := steps.Run(connecting, func(*terminal.Step) error { return waitForDashboard(ctx) }); err != nil {
		return err
	}
	steps.End()
	screen.Success("Updated", terminal.Row{Name: "Version", Text: newest.Version}, terminal.Row{Name: "Dashboard", Text: dashboard})
	return nil
}

// changeInstalled stops the copy in the background while the new version has its try. Afterwards one of the two runs.
func changeInstalled(ctx context.Context, program, fresh, keyFile string) error {
	// When the terminal is closed, perhaps with the connection to a server, this still has to come to its end.
	ctx, end := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer end()
	if err := system.stop(); err != nil {
		return errors.Join(err, os.Remove(fresh))
	}
	_, err := putBack(program) // it may have been in the middle of a try
	if err == nil && isTaken() {
		err = errTaken()
	}
	if err != nil {
		err = errors.Join(err, os.Remove(fresh))
	} else {
		err = change(ctx, program, fresh, keyFile)
	}
	return errors.Join(err, system.start(program, keyFile, beside(program, installedLog)))
}
