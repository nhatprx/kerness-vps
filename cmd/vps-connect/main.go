// Command vps-connect makes the dashboard available at http://localhost:8787 on the owner's computers.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

const usage = `This is how to use it:
  vps-connect install KEY_FILE.conf   run in the background, always
  vps-connect install                 update the installed copy with this program
  vps-connect uninstall               remove it
  vps-connect KEY_FILE.conf           run until this window is closed`

const dashboard = "http://" + tunnel.LocalHost

func main() {
	if len(os.Args) == 3 && os.Args[1] == "background" { // what install sets up. It has a log and no window
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		if err := background(ctx, os.Args[2]); err != nil {
			log.Fatal(err)
		}
		return
	}
	screen := terminal.Open("VPS Connect")
	err := run(screen, os.Args[1:])
	if err != nil {
		screen.Fail("VPS Connect stopped", err)
		if runtime.GOOS == "windows" { // or a window from a double click closes before anyone can read it
			screen.Wait("Press Enter to close.")
		}
	}
	screen.Close()
	if err != nil {
		os.Exit(1)
	}
}

func run(screen *terminal.Screen, args []string) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	switch {
	case len(args) == 0 && runtime.GOOS == "windows": // a double click
		self, err := os.Executable()
		if err != nil {
			return err
		}
		key := filepath.Join(filepath.Dir(self), "windows.conf")
		if _, err := os.Stat(key); errors.Is(err, os.ErrNotExist) {
			return update(ctx, screen)
		}
		return installAndOpen(ctx, screen, key)
	case len(args) == 2 && args[0] == "install":
		return installAndOpen(ctx, screen, args[1])
	case len(args) == 1 && args[0] == "install":
		return update(ctx, screen)
	case len(args) == 1 && args[0] == "uninstall":
		return uninstall()
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		return foreground(ctx, args[0], func() {
			screen.Success("Connected", terminal.Row{Name: "Dashboard", Text: dashboard}, terminal.Row{Text: "Keep this window open. Ctrl+C ends the connection."})
			openBrowser()
		})
	}
	return errors.New(usage)
}

// system runs the installed copy in the background. Tests replace it: a user has only one, wherever its files are.
var system = struct {
	check, stop, forget func() error
	start               func(program, key, logFile string) error
}{checkBackground, stopBackground, forgetBackground, startBackground}

// programFiles is where install puts the program, the key and the log, private to this user.
func programFiles() (string, error) {
	base, err := os.UserConfigDir()
	return filepath.Join(base, "VPS Control"), err
}

const (
	installedKey = "device.conf"
	installedLog = "vps-connect.log"
)

// update installs this program over the one that is there, and keeps the key.
func update(ctx context.Context, screen *terminal.Screen) error {
	dir, err := programFiles()
	if err != nil {
		return err
	}
	key := filepath.Join(dir, installedKey)
	if _, err := os.Stat(key); errors.Is(err, os.ErrNotExist) {
		return errors.New("VPS Connect is not installed on this computer yet. It needs the key file of this device: vps-connect install KEY_FILE.conf")
	}
	return installAndOpen(ctx, screen, key)
}

func installAndOpen(ctx context.Context, screen *terminal.Screen, keyFile string) error {
	const installing, connecting = "Install VPS Connect", "Connect to your VPS"
	screen.Card("VPS Connect", "", terminal.Row{Text: "Opens the dashboard of your VPS on this computer."})
	steps := screen.Steps(installing, connecting)
	defer steps.End()
	if err := steps.Run(installing, func(*terminal.Step) error { return install(keyFile) }); err != nil {
		return err
	}
	err := steps.Run(connecting, func(*terminal.Step) error {
		if !answers(ctx, 40*time.Second) {
			return fmt.Errorf("It is installed, but the VPS does not answer yet. It keeps trying. Once there is a connection, open %s", dashboard)
		}
		return nil
	})
	steps.End()
	if err != nil {
		return err
	}
	rows := []terminal.Row{{Name: "Dashboard", Text: dashboard}, {Text: "From now on, just open this address."}}
	if dir, err := programFiles(); err == nil && !isSameFile(keyFile, filepath.Join(dir, installedKey)) {
		rows = append(rows, terminal.Row{Text: "The key has its own place now. Please delete the downloaded file " + filepath.Base(keyFile) + "."})
	}
	screen.Success("Connected", rows...)
	openBrowser()
	return nil
}

// install puts this program and the key in place, and starts it in the background.
func install(keyFile string) error {
	if err := system.check(); err != nil { // before there is a second copy of the key
		return err
	}
	dir, err := programFiles()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	if _, err := tunnel.ParseClient(string(raw)); err != nil {
		return err
	}
	if err := system.stop(); err != nil {
		return err
	}
	if isTaken() {
		return fmt.Errorf("Another program uses %s. Close the window in which vps-connect runs, then try again", localHost)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	installed, err := place(dir, self, raw)
	if err != nil {
		return err
	}
	return system.start(installed, filepath.Join(dir, installedKey), filepath.Join(dir, installedLog))
}

// isTaken also notices a program that does not answer like the dashboard, such as vps-connect without a connection.
func isTaken() bool {
	listener, err := net.Listen("tcp", localHost)
	if err != nil {
		return true
	}
	listener.Close()
	return false
}

// place puts the program and the key into dir, and returns where the program is now.
func place(dir, self string, key []byte) (installed string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	installed = filepath.Join(dir, "vps-connect"+filepath.Ext(self))
	if !isSameFile(self, installed) {
		program, err := os.ReadFile(self)
		if err != nil {
			return "", err
		}
		// A new file instead of new content: macOS refuses to run a program that was changed in place.
		if err := replace(installed, program, 0o700); err != nil {
			return "", err
		}
	}
	path := filepath.Join(dir, installedKey)
	if now, err := os.ReadFile(path); err == nil && bytes.Equal(now, key) {
		return installed, nil // an update. This may be the only copy, so it is not written again
	}
	// The addresses that were learned belong to the key from before.
	if err := os.Remove(tunnel.AddressesFile(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return installed, replace(path, key, 0o600)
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

func uninstall() error {
	dir, err := programFiles()
	if err != nil {
		return err
	}
	if err := errors.Join(system.stop(), system.forget()); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return removeFiles(dir, self)
}

// removeFiles also works when self is the installed copy. Windows does not delete a program that runs, but moves it.
func removeFiles(dir, self string) error {
	if runtime.GOOS == "windows" && isSameFile(self, filepath.Join(dir, "vps-connect.exe")) {
		if err := os.Rename(self, filepath.Join(os.TempDir(), "vps-connect-"+strconv.Itoa(os.Getpid())+".old")); err != nil {
			return err
		}
	}
	return os.RemoveAll(dir)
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

// openBrowser is a convenience: when it fails, the address is on the screen.
func openBrowser() {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", dashboard).Run()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", dashboard).Run()
	}
}
