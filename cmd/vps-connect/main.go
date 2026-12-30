// Command vps-connect makes the dashboard available at http://localhost:8787 on the owner's computers.
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"vps-control/internal/release"
	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

const usage = `This is how to use it:
  vps-connect connect KEY_FILE.conf            run in the background, always
  vps-connect connect KEY_FILE.conf --window   run until this window is closed
  vps-connect connect                          put this program in the place of the installed copy
  vps-connect connect ... --older              the same, also when the installed copy is newer
  vps-connect update                           get the newest version now. The installed copy also does this by itself
  vps-connect disconnect                       remove it from this computer
  vps-connect version                          show the version`

const dashboard = "http://" + tunnel.LocalHost

// The exit codes of all our programs. The launcher of the npm package deletes its downloads after exitGone.
const (
	exitDone        = 0
	exitFailed      = 1
	exitWrongUse    = 2
	exitGone        = 10
	exitInterrupted = 130 // as after Ctrl+C in a shell
)

func main() {
	args := os.Args[1:]
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(args) == 2 && args[0] == "background" { // what connect sets up. It has a log and no window
		if err := background(ctx, args[1]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(args) == 2 && args[0] == "try" { // the version before this one asks whether this one works here
		log.SetFlags(0)
		if err := reachVPS(ctx, args[1]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(args) == 1 {
		switch args[0] {
		case "version":
			fmt.Println(cmp.Or(release.Version, "development"))
			return
		case "help", "-h", "--help":
			fmt.Println(usage)
			return
		}
	}
	screen := terminal.Open("VPS Connect")
	code, err := run(ctx, screen, args)
	if err != nil {
		screen.Fail("VPS Connect stopped", err)
		if runtime.GOOS == "windows" && code == exitFailed && !isCommand(args) { // or the window closes before anyone can read it
			screen.Wait("Press Enter to close.")
		}
	}
	screen.Close()
	os.Exit(code)
}

// isCommand is false after a double click on the program, and after a key file was dropped on it.
func isCommand(args []string) bool {
	return len(args) > 0 && slices.Contains([]string{"connect", "disconnect", "install", "uninstall", "update", "try"}, args[0])
}

func run(ctx context.Context, screen *terminal.Screen, args []string) (code int, err error) {
	word := ""
	if isCommand(args) {
		word, args = args[0], args[1:]
	}
	inWindow, newer := word == "" && len(args) == 1, whenNewer{}
	if word == "connect" || word == "install" { // install and uninstall are the names from before
		has := func(flag string) bool {
			before := len(args)
			args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == flag })
			return len(args) < before
		}
		inWindow, newer = has("--window"), whenNewer{goes: has("--older"), stays: has("--keep-newer")}
	}
	isRemoval := word == "disconnect" || word == "uninstall"
	if word == "try" || len(args) > 1 || len(args) == 1 && (isRemoval || word == "update" || strings.HasPrefix(args[0], "-")) || word == "" && len(args) == 0 && runtime.GOOS != "windows" {
		return exitWrongUse, errors.New(usage)
	}
	switch {
	case isRemoval:
		err = uninstall(screen)
	case word == "update":
		err = update(ctx, screen)
	case inWindow:
		err = connectInWindow(ctx, screen, args)
	case word == "" && len(args) == 0:
		err = doubleClick(ctx, screen)
	case len(args) == 0:
		err = reinstall(ctx, screen, newer)
	default:
		err = installAndOpen(ctx, screen, args[0], filepath.Base(args[0]), newer)
	}
	switch {
	case err == nil && word == "disconnect": // but not after uninstall: setup and scripts take it for a failure
		return exitGone, nil
	case ctx.Err() != nil:
		return exitInterrupted, err
	case err != nil:
		return exitFailed, err
	}
	return exitDone, nil
}

// staysFile is empty, and next to this program, when setup has started it. Then an installed version that is newer stays and
// takes the key, and this file gets its number. The name is also in cmd/vps-setup.
const staysFile = "newer-version-stays"

// nameFile is next to this program when setup has started it with a key. It says how to call that, so that the keys of several
// VPSs do not have the same name. The name is also in cmd/vps-setup.
const nameFile = "key-name"

// doubleClick is also how setup starts this program, with the key of this computer next to it.
func doubleClick(ctx context.Context, screen *terminal.Screen) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return installFrom(ctx, screen, filepath.Dir(self))
}

func installFrom(ctx context.Context, screen *terminal.Screen, folder string) error {
	var newer whenNewer
	if file := filepath.Join(folder, staysFile); exists(file) {
		newer = whenNewer{stays: true, tell: file}
	}
	key := filepath.Join(folder, "windows.conf")
	if _, err := os.Stat(key); errors.Is(err, os.ErrNotExist) {
		return reinstall(ctx, screen, newer)
	}
	name, _ := os.ReadFile(filepath.Join(folder, nameFile))
	return installAndOpen(ctx, screen, key, cmp.Or(string(name), firstKey), newer)
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// whenNewer says what becomes of an installed version that is newer than this one. Without anything set, that is an error:
// this program can be an old download, and nobody shall get the holes back that were closed since, without knowing it.
type whenNewer struct {
	goes  bool   // because a person typed that
	stays bool   // and only takes the key
	tell  string // a file that then gets the version that stays
}

// check returns the installed version if it stays, and changes nothing. A version that does not answer is broken, and this one
// repairs it.
func (w whenNewer) check(ctx context.Context) (stays string, err error) {
	dir, err := programFiles()
	if err != nil || w.goes {
		return "", err
	}
	has := installedVersion(ctx, programIn(dir))
	if !release.IsNewer(has, release.Version) {
		return "", nil
	}
	if !w.stays {
		return "", fmt.Errorf("Version %s of VPS Connect is on this computer, and this is version %s, which is older. So nothing was changed. "+
			"An older version can have a hole that is closed by now. If you still want it, add --older: vps-connect connect --older", has, release.Version)
	}
	return has, nil
}

func connectInWindow(ctx context.Context, screen *terminal.Screen, args []string) error {
	var keyFile string
	if len(args) == 1 {
		keyFile = args[0]
	} else {
		var err error
		if keyFile, err = installedKey(); err != nil {
			return err
		}
	}
	return foreground(ctx, keyFile, func() {
		screen.Success("Connected", terminal.Row{Name: "Dashboard", Text: dashboard}, terminal.Row{Text: "Keep this window open. Ctrl+C ends the connection."})
		system.open()
	})
}

// system is what differs per system, and what is there only once for a user, wherever the files of the program are. So
// tests replace it.
var system = struct {
	check, stop, forget func() error
	start               func(program, key, logFile string) error
	// next is for the copy in the background, which ends so that a new version can run.
	next func(program, key, logFile string) error
	open func() // a convenience: when it fails, the address is on the screen
}{checkBackground, stopBackground, forgetBackground, startBackground, startNext, openBrowser}

// programFiles is where install puts the program, the key and the log, private to this user.
func programFiles() (string, error) {
	base, err := os.UserConfigDir()
	return filepath.Join(base, "VPS Control"), err
}

const (
	firstKey     = "device.conf" // the only key that older versions had
	currentKey   = "current"     // a file with the name of the key that is in use
	installedLog = "vps-connect.log"
)

// installedKey is the key file that the copy in the background uses.
func installedKey() (string, error) {
	dir, err := programFiles()
	if err != nil {
		return "", err
	}
	name := firstKey
	if raw, err := os.ReadFile(filepath.Join(dir, currentKey)); err == nil {
		name = filepath.Base(strings.TrimSpace(string(raw)))
	}
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "", errors.New("VPS Connect is not installed on this computer yet. It needs the key file of this device: vps-connect connect KEY_FILE.conf")
	}
	return path, nil
}

// reinstall puts this program in the place of the installed one, and keeps the key.
func reinstall(ctx context.Context, screen *terminal.Screen, newer whenNewer) error {
	key, err := installedKey()
	if err != nil {
		return err
	}
	return installAndOpen(ctx, screen, key, filepath.Base(key), newer)
}

// installAndOpen keeps the key under this name, if it can.
func installAndOpen(ctx context.Context, screen *terminal.Screen, keyFile, name string, newer whenNewer) error {
	const installing, connecting = "Install VPS Connect", "Connect to your VPS"
	screen.Card("VPS Connect", release.Version, terminal.Row{Text: "Opens the dashboard of your VPS on this computer."})
	steps := screen.Steps(installing, connecting)
	defer steps.End()
	var installed, stays string
	err := steps.Run(installing, func(step *terminal.Step) (err error) {
		if stays, err = newer.check(ctx); err != nil {
			return err
		}
		if installed, err = install(keyFile, name, stays != ""); err != nil || stays == "" {
			return err
		}
		step.Result("version " + stays + " stays, which is newer")
		if newer.tell != "" {
			err = os.WriteFile(newer.tell, []byte(stays), 0o600)
		}
		return err
	})
	if err != nil {
		return err
	}
	err = steps.Run(connecting, func(*terminal.Step) error { return waitForDashboard(ctx) })
	steps.End()
	if err != nil {
		return err
	}
	rows := []terminal.Row{{Name: "Dashboard", Text: dashboard}, {Text: "From now on, just open this address."}}
	if !isSameFile(keyFile, installed) {
		rows = append(rows, terminal.Row{Text: "The key has its own place now. Please delete the downloaded file " + filepath.Base(keyFile) + "."})
	}
	screen.Success("Connected", rows...)
	if heading, text := adviceAfterInstall(); text != "" {
		screen.Say(heading, text)
	}
	system.open()
	return nil
}

func waitForDashboard(ctx context.Context) error {
	if !answers(ctx, 40*time.Second) {
		return fmt.Errorf("It is installed, but the VPS does not answer yet. It keeps trying. Once there is a connection, open %s", dashboard)
	}
	return nil
}

func errTaken() error {
	return fmt.Errorf("Another program uses %s. Close the window in which vps-connect runs, then try again", localHost)
}

// install puts this program and the key in place, and starts it in the background. It returns where the key is now. With
// programStays, it leaves the installed program as it is. See whenNewer, which comes first.
func install(keyFile, name string, programStays bool) (installed string, err error) {
	if err := system.check(); err != nil { // before there is a second copy of the key
		return "", err
	}
	dir, err := programFiles()
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return "", err
	}
	if _, err := tunnel.ParseClient(string(raw)); err != nil {
		return "", err
	}
	if err := system.stop(); err != nil {
		return "", err
	}
	if _, err := putBack(programIn(dir)); err != nil { // or the next start would take it for the end of a try
		return "", err
	}
	if isTaken() {
		return "", errTaken()
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if programStays {
		self = programIn(dir)
	}
	program, key, err := place(dir, self, name, raw)
	if err != nil {
		return "", err
	}
	return key, system.start(program, key, filepath.Join(dir, installedLog))
}

// place puts the program and the key into dir, and returns where they are now.
func place(dir, self, name string, key []byte) (program, keyFile string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	program = programIn(dir)
	if !isSameFile(self, program) {
		content, err := os.ReadFile(self)
		if err != nil {
			return "", "", err
		}
		// A new file instead of new content: macOS refuses to run a program that was changed in place.
		if err := replace(program, content, 0o700); err != nil {
			return "", "", err
		}
	}
	name, err = keyName(dir, name, key)
	if err != nil {
		return "", "", err
	}
	keyFile = filepath.Join(dir, name)
	if now, err := os.ReadFile(keyFile); err != nil || !bytes.Equal(now, key) { // this may be the only copy, so never write it again
		// The addresses that were learned belong to the key from before.
		if err := os.Remove(tunnel.AddressesFile(keyFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", "", err
		}
		if err := replace(keyFile, key, 0o600); err != nil {
			return "", "", err
		}
	}
	return program, keyFile, replace(filepath.Join(dir, currentKey), []byte(name+"\n"), 0o600)
}

// programIn is the installed program. The downloaded one may have another name, such as vps-connect-linux-amd64.
func programIn(dir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "vps-connect.exe")
	}
	return filepath.Join(dir, "vps-connect")
}

// keyName chooses the file in dir for a key. It never takes one that has the key of another VPS: that may be the only copy.
func keyName(dir, wanted string, key []byte) (string, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), keyEnding) {
			continue
		}
		if raw, err := os.ReadFile(filepath.Join(dir, file.Name())); err == nil && bytes.Equal(raw, key) {
			return file.Name(), nil // it is there already
		}
	}
	stem := plainName(wanted)
	name := stem + keyEnding
	for n := 2; ; n++ {
		now, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) || err == nil && isSameVPS(now, key) { // a new key for the same VPS
			return name, nil
		}
		if err != nil {
			return "", err
		}
		name = fmt.Sprintf("%s-%d%s", stem, n, keyEnding)
	}
}

const keyEnding = ".conf"

// plainName is short and without special characters, because the name becomes a part of commands. Those that the
// dashboard gives to key files stay as they are.
func plainName(file string) string {
	stem := strings.TrimSuffix(file, filepath.Ext(file))
	stem = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.", r) {
			return r
		}
		return '-'
	}, stem)
	if letters := []rune(stem); len(letters) > 32 {
		stem = string(letters[:32])
	}
	return cmp.Or(strings.Trim(stem, "-."), "device")
}

func isSameVPS(a, b []byte) bool {
	one, err1 := tunnel.ParseClient(string(a))
	other, err2 := tunnel.ParseClient(string(b))
	return err1 == nil && err2 == nil && one.ServerKey == other.ServerKey
}

// replace never leaves half a file behind, for example when the disk is full.
func replace(path string, content []byte, mode os.FileMode) error {
	if err := os.WriteFile(path+".new", content, mode); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func isSameFile(a, b string) bool {
	one, err1 := os.Stat(a)
	other, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(one, other)
}

func uninstall(screen *terminal.Screen) error {
	dir, err := programFiles()
	if err != nil {
		return err
	}
	if err := errors.Join(system.stop(), system.forget()); err != nil {
		return err
	}
	left, err := removeFiles(dir)
	if err != nil {
		return err
	}
	var rows []terminal.Row
	if left != "" {
		rows = append(rows, terminal.Row{Text: "Windows does not delete a program while it runs. You can delete this file now. Your key is not in it: " + left})
	}
	screen.Success("VPS Connect is gone from this computer", rows...)
	if heading, text := adviceAfterRemoval(programIn(dir)); text != "" {
		screen.Say(heading, text)
	}
	return nil
}

// removeFiles deletes the installed program, the key and the log. Windows does not delete a program that runs, but lets
// it move. So when this is the installed copy, it goes to the temporary files, and left is its new place.
func removeFiles(dir string) (left string, err error) {
	if runtime.GOOS == "windows" {
		left, err = moveOut(dir)
	}
	// During a try there are two copies. The second one ends a moment after the one that was stopped.
	gone := os.RemoveAll(dir) // the key has to go in any case
	for end := time.Now().Add(5 * time.Second); gone != nil && runtime.GOOS == "windows" && time.Now().Before(end); gone = os.RemoveAll(dir) {
		time.Sleep(50 * time.Millisecond)
	}
	return left, errors.Join(err, gone)
}

// moveOut does nothing when this program is not in dir.
func moveOut(dir string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	here, err := os.Stat(filepath.Dir(self))
	if err != nil {
		return "", err
	}
	if there, err := os.Stat(dir); err != nil || !os.SameFile(here, there) {
		return "", nil
	}
	path := filepath.Join(os.TempDir(), "vps-connect-"+rand.Text()+".old")
	return path, os.Rename(self, path)
}

// answers waits until the dashboard can be used on this computer.
func answers(ctx context.Context, wait time.Duration) bool {
	client := http.Client{Timeout: 2 * time.Second}
	for deadline := time.Now().Add(wait); ; time.Sleep(500 * time.Millisecond) {
		if res, err := client.Get("http://" + localHost); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK { // anything else may be a VPS that is still starting
				return true
			}
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return false
		}
	}
}
