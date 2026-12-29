// Command vps-connect makes the dashboard available at http://localhost:8787 on the owner's computers.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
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
		return uninstall(screen)
	case len(args) == 1:
		return connect(ctx, args[0], func() {
			screen.Success("Connected", terminal.Row{Name: "Dashboard", Text: dashboard}, terminal.Row{Text: "Keep this window open. Ctrl+C ends the connection."})
			openBrowser()
		})
	}
	return errors.New(usage)
}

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
	return installAndOpen(ctx, screen, filepath.Join(dir, installedKey))
}

func installAndOpen(ctx context.Context, screen *terminal.Screen, keyFile string) error {
	const installing, connecting = "Install VPS Connect", "Connect to your VPS"
	screen.Card("VPS Connect", "", terminal.Row{Text: "Opens the dashboard of your VPS on this computer."})
	steps := screen.Steps(installing, connecting)
	defer steps.End()
	if err := steps.Run(installing, func(*terminal.Step) error { return install(ctx, keyFile) }); err != nil {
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
	if dir, err := programFiles(); err == nil && filepath.Dir(keyFile) != dir {
		rows = append(rows, terminal.Row{Text: "The key has its own place now. Please delete the downloaded file " + filepath.Base(keyFile) + "."})
	}
	screen.Success("Connected", rows...)
	openBrowser()
	return nil
}

// install puts this program and the key in place, and starts it in the background.
func install(ctx context.Context, keyFile string) error {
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
	if err := stopBackground(); err != nil {
		return err
	}
	if isTaken() {
		return fmt.Errorf("Another program uses %s. Close the window in which vps-connect runs, then try again", tunnel.LocalHost)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	program, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	installed := filepath.Join(dir, "vps-connect"+filepath.Ext(self))
	if installed != self {
		// A new file instead of new content: macOS refuses to run a program that was changed in place.
		if err := errors.Join(os.WriteFile(installed+".new", program, 0o700), os.Rename(installed+".new", installed)); err != nil {
			return err
		}
	}
	key := filepath.Join(dir, installedKey)
	if err := os.WriteFile(key, raw, 0o600); err != nil {
		return err
	}
	return startBackground(installed, key, filepath.Join(dir, installedLog))
}

func uninstall(screen *terminal.Screen) error {
	dir, err := programFiles()
	if err != nil {
		return err
	}
	if err := errors.Join(stopBackground(), forgetBackground()); err != nil {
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
	return nil
}

// removeFiles deletes the installed program, the key and the log. Windows does not delete a program that runs, but lets
// it move. So when this is the installed copy, it goes to the temporary files, and left is its new place.
func removeFiles(dir string) (left string, err error) {
	if runtime.GOOS == "windows" {
		left, err = moveOut(dir)
	}
	return left, errors.Join(err, os.RemoveAll(dir)) // the key has to go in any case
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
		if res, err := client.Get(dashboard); err == nil {
			res.Body.Close()
			return res.StatusCode == http.StatusOK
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
