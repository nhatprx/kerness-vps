package poolsetup

import (
	"archive/tar"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"vps-control/internal/disk"
	"vps-control/internal/pool"
)

const (
	maxFiles   = 20_000
	maxBytes   = 200 << 20
	maxRequest = 4 << 10
	answerIn   = time.Minute

	// trial marks a version that has not proved yet that it runs.
	trial = ".trial"
)

//go:embed agent-pool.service
var unit []byte

//go:embed run.mjs
var runner []byte

// Installer runs as root. What it finds in the inbox may come from anybody who got into the dashboard, so it only
// takes yes or no from there, and files that end up in the hands of a user without rights.
type Installer struct {
	inbox   string // the data directory of the dashboard
	program string
	unit    string
	status  string
	data    []string
	fonts   fs.FS
	run     func(ctx context.Context, name string, args ...string) error
	answers func(ctx context.Context) bool
}

// NewInstaller takes the page of the dashboard too, since that has the font which Agent Pool wants.
func NewInstaller(dir string, page fs.FS) Installer {
	return Installer{
		inbox: dir, program: program, unit: "/etc/systemd/system/" + service, status: statusFile, fonts: page, run: run, answers: answers,
		// systemd keeps the folder of a service with DynamicUser in private, and a link to it in the usual place.
		data: []string{accounts, "/var/lib/private/agent-pool"},
	}
}

func run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_SUSPEND=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		os.Stderr.Write(out) // for the journal
	}
	return err
}

// Run does what the dashboard asked for, if anything. It also runs at each start of the VPS, to clean up after a power
// cut.
func (i Installer) Run(ctx context.Context) error {
	i.restore(ctx)
	// Before the request goes away: the dashboard takes that as the sign that the status is about its request.
	if err := i.tell(status{Step: "Preparing"}); err != nil {
		return err
	}
	err := i.serve(ctx)
	var outcome status
	if err != nil {
		i.restore(ctx)
		outcome.Error = err.Error()
	}
	return errors.Join(err, i.tell(outcome))
}

func (i Installer) serve(ctx context.Context) error {
	inbox, err := os.OpenRoot(i.inbox)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer inbox.Close()
	wanted, err := take(inbox)
	if err != nil {
		return err
	}
	switch wanted.Action {
	case "":
		return nil
	case install:
		return i.install(ctx, inbox)
	case remove:
		return i.remove(ctx, wanted.DeleteAccounts)
	}
	return errors.New("The installer does not know this request")
}

// take reads the request and deletes it, so that no request is ever done twice.
func take(inbox *os.Root) (r request, err error) {
	file, err := open(inbox, requestFile, maxRequest)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err == nil {
		defer file.Close()
		d := json.NewDecoder(io.LimitReader(file, maxRequest))
		d.DisallowUnknownFields()
		if d.Decode(&r) != nil {
			err = errors.New("The installer cannot read the request") // without quoting from the file
		}
	}
	return r, errors.Join(err, inbox.Remove(path.Join(Folder, requestFile)))
}

// open follows no link out of the inbox, and does not wait at a pipe.
func open(inbox *os.Root, name string, limit int64) (*os.File, error) {
	name = path.Join(Folder, name)
	if info, err := inbox.Lstat(name); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", path.Base(name))
	}
	file, err := inbox.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		file.Close()
		return nil, fmt.Errorf("%s is not a file, or is too large", path.Base(name))
	}
	return file, nil
}

func (i Installer) step(text string) {
	fmt.Println(text)
	_ = i.tell(status{Step: text}) // only for show
}

func (i Installer) tell(s status) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeWhole(i.status, raw, 0o644)
}

// writeWhole never leaves half a file.
func writeWhole(file string, content []byte, mode fs.FileMode) error {
	temporary := file + ".new"
	if err := os.WriteFile(temporary, content, mode); err != nil {
		return err
	}
	return os.Rename(temporary, file)
}

func (i Installer) next() string { return i.program + ".new" }

// savedUnit is where a version keeps its service file while a newer one is tried out: the two belong together.
func (i Installer) savedUnit() string { return filepath.Join(i.program, service) }

func (i Installer) install(ctx context.Context, inbox *os.Root) error {
	code, err := open(inbox, codeFile, maxBytes)
	if err != nil {
		return err
	}
	defer code.Close()
	i.step("Checking the files")
	if err := i.unpack(code); err != nil {
		return err
	}
	if err := i.node(ctx); err != nil {
		return err
	}

	i.step("Starting Agent Pool")
	old, err := os.ReadFile(i.unit)
	isFirst := errors.Is(err, fs.ErrNotExist)
	if err != nil && !isFirst {
		return err
	}
	if _, err := os.Lstat(i.program); errors.Is(err, fs.ErrNotExist) {
		isFirst = true
	}
	if !isFirst {
		if err := writeWhole(i.savedUnit(), old, 0o644); err != nil {
			return err
		}
	}
	if err := disk.Sync(); err != nil { // or a power cut leaves empty files behind
		return err
	}
	if isFirst {
		err = errors.Join(os.RemoveAll(i.program), os.Rename(i.next(), i.program))
	} else {
		err = swap(i.next(), i.program)
	}
	if err != nil {
		return err
	}
	if err := errors.Join(writeWhole(i.unit, unit, 0o644), i.run(ctx, "systemctl", "daemon-reload"), i.run(ctx, "systemctl", "enable", "-q", service)); err != nil {
		return fmt.Errorf("Could not set up the service of Agent Pool: %w", err)
	}
	if err := i.run(ctx, "systemctl", "restart", service); err != nil || !i.answers(ctx) {
		if isFirst {
			return errors.New("Agent Pool did not start, so it is taken away again. The log of agent-pool on the Services page may say why")
		}
		return errors.New("The new version did not start, so the version from before is back. The log of agent-pool on the Services page may say why")
	}
	return errors.Join(os.Remove(filepath.Join(i.program, trial)), os.RemoveAll(i.next()))
}

// Recover cleans up after a Run that was killed. It does nothing when all is well.
func (i Installer) Recover(ctx context.Context) {
	i.restore(ctx)
	var last status
	if raw, err := os.ReadFile(i.status); err == nil && json.Unmarshal(raw, &last) == nil && last.Step != "" {
		_ = i.tell(status{Error: "The work on Agent Pool was cut short. Try again"})
	}
}

// restore brings back what was there before an installation that did not get to its end.
func (i Installer) restore(ctx context.Context) {
	ctx = context.WithoutCancel(ctx) // also when systemd ends the installer, or the version that failed goes on running
	_, notProven := os.Lstat(filepath.Join(i.program, trial))
	_, noOther := os.Lstat(i.next())
	switch {
	case notProven != nil: // the usual version is in place
	case noOther == nil:
		fmt.Println("Going back to the version from before")
		if err := swap(i.next(), i.program); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return // keeps both, for the next try
		}
		if old, err := os.ReadFile(i.savedUnit()); err == nil {
			_ = writeWhole(i.unit, old, 0o644)
		}
		_ = i.run(ctx, "systemctl", "daemon-reload")
		_ = i.run(ctx, "systemctl", "--no-block", "restart", service)
	default:
		_ = i.removeProgram(ctx)
	}
	_ = os.RemoveAll(i.next())
}

// answers waits until Agent Pool shows its page.
func answers(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, answerIn)
	defer cancel()
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}}
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+pool.UIAddress, nil)
		if err != nil {
			return false
		}
		if res, err := client.Do(req); err == nil {
			res.Body.Close()
			return res.StatusCode == http.StatusOK
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

const nodeIsGood = `const [a, b] = process.versions.node.split(".").map(Number); process.exit(a > 22 || (a === 22 && b >= 15) ? 0 : 1)`

func (i Installer) node(ctx context.Context) error {
	if i.run(ctx, "/usr/bin/node", "-e", nodeIsGood) == nil {
		return nil
	}
	i.step("Installing Node.js")
	_ = i.run(ctx, "dpkg", "--configure", "-a") // finishes an installation that was cut short
	_ = i.run(ctx, "apt-get", "-o", "Acquire::http::Timeout=30", "update")
	if err := i.run(ctx, "apt-get", "-o", "DPkg::Lock::Timeout=300", "-o", "Acquire::http::Timeout=30", "-o", "Acquire::Retries=3",
		"install", "-y", "--no-install-recommends", "nodejs"); err != nil {
		return errors.New("Could not install Node.js, which Agent Pool needs. Check the internet connection of the VPS, then try again")
	}
	if err := i.run(ctx, "/usr/bin/node", "-e", nodeIsGood); err != nil {
		return errors.New("Agent Pool needs Node.js 22.15 or newer, and the Linux of this VPS has an older one")
	}
	return nil
}

// unpack writes a new version next to the one in use. Only plain files in the expected places get through.
func (i Installer) unpack(code io.Reader) error {
	if err := errors.Join(os.RemoveAll(i.next()), os.Mkdir(i.next(), 0o755)); err != nil {
		return err
	}
	target, err := os.OpenRoot(i.next())
	if err != nil {
		return err
	}
	defer target.Close()
	files, size := 0, int64(0)
	for in := tar.NewReader(code); ; {
		entry, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("The download is damaged. Try again")
		}
		if entry.Typeflag == tar.TypeXGlobalHeader || entry.Typeflag == tar.TypeDir {
			continue // git's note about the commit, and folders, which come with their files
		}
		files, size = files+1, size+entry.Size
		if entry.Typeflag != tar.TypeReg || !expected(entry.Name) || files > maxFiles || size > maxBytes {
			return fmt.Errorf("The download has something in it that does not belong to Agent Pool: %.100q", entry.Name)
		}
		if err := write(target, entry.Name, in); err != nil {
			return err
		}
	}
	for _, needed := range []string{"package.json", "src/server/server.mjs"} {
		if _, err := target.Lstat(needed); err != nil {
			return errNotAgentPool
		}
	}
	if err := errors.Join(write(target, "run.mjs", bytes.NewReader(runner)), write(target, trial, strings.NewReader(""))); err != nil {
		return err
	}
	return i.addFonts(target)
}

var errNotAgentPool = errors.New("This repository does not have the program Agent Pool in it. Check its name")

func expected(name string) bool {
	return filepath.IsLocal(name) && path.Clean(name) == name && slices.ContainsFunc(contents, func(part string) bool {
		return name == part || strings.HasPrefix(name, part+"/")
	})
}

func write(target *os.Root, name string, content io.Reader) error {
	if err := target.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	file, err := target.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, content)
	return errors.Join(err, file.Close())
}

// addFonts puts the font where npm would. The dashboard uses the same one, so nothing has to be downloaded.
// Agent Pool uses another font for letters that are missing.
func (i Installer) addFonts(target *os.Root) error {
	for _, letters := range []string{"latin", "latin-ext", "vietnamese"} {
		name := "questrial-" + letters + "-400-normal"
		found, err := fs.Glob(i.fonts, "assets/"+name+"-????????.woff2")
		if err != nil || len(found) == 0 {
			continue
		}
		font, err := i.fonts.Open(found[0])
		if err != nil {
			return err
		}
		err = write(target, "node_modules/@fontsource/questrial/files/"+name+".woff2", font)
		font.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (i Installer) remove(ctx context.Context, withAccounts bool) error {
	i.step("Removing Agent Pool")
	if err := i.removeProgram(ctx); err != nil {
		return err
	}
	if !withAccounts {
		return nil
	}
	var err error
	for _, folder := range i.data {
		err = errors.Join(err, os.RemoveAll(folder))
	}
	return err
}

func (i Installer) removeProgram(ctx context.Context) error {
	if _, err := os.Lstat(i.unit); err == nil {
		// The accounts must not be in use any more when they are deleted.
		if err := i.run(ctx, "systemctl", "disable", "--now", service); err != nil {
			return errors.New("Could not stop Agent Pool")
		}
	}
	return errors.Join(os.RemoveAll(i.unit), i.run(ctx, "systemctl", "daemon-reload"), os.RemoveAll(i.program))
}
