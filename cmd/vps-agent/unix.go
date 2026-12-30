//go:build !windows

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"golang.org/x/term"

	"vps-control/internal/agent"
	"vps-control/internal/host"
	"vps-control/internal/machine"
	"vps-control/internal/release"
)

// Where setup keeps things, see places in cmd/vps-setup.
var (
	settingsFolder = "/etc/vps-host"
	updatesFolder  = "/var/lib/vps-host-update"       // how the last update went
	triggerFile    = "/var/lib/vps-host-agent/update" // is touched to ask for one
	logFolder      = ""                               // systemd keeps what the programs say, and launchd does not
)

func init() {
	if runtime.GOOS == "darwin" {
		settingsFolder = "/Library/Application Support/VPS Control"
		updatesFolder = filepath.Join(settingsFolder, "updates")
		triggerFile = filepath.Join(settingsFolder, "agent", "update")
		logFolder = filepath.Join(settingsFolder, "logs") // not in /Library/Logs, where others than root may write
	}
}

// runService is for the units: "run" is the agent, and "machine NAME" looks after one VPS. "console NAME" is how vps-setup
// shows the screen of one.
func runService(args []string) (isService bool, err error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch {
	case len(args) == 1 && args[0] == "run":
		return true, runAgent(ctx)
	case len(args) == 2 && args[0] == "machine":
		return true, runMachine(ctx, args[1])
	case len(args) == 2 && args[0] == "console":
		return true, showConsole(ctx, args[1])
	}
	return false, nil
}

func runAgent(ctx context.Context) error {
	keepLog("agent")
	log.Printf("VPS Agent %s starts", cmp.Or(release.Version, "development"))
	all, err := openAgents(settingsFolder)
	if err != nil {
		return err
	}
	all.run(ctx)
	return nil
}

func runMachine(ctx context.Context, name string) error {
	keepLog(name)
	settings, err := machine.Load(filepath.Join(settingsFolder, name+".json"))
	if err != nil {
		return err
	}
	if settings.Name != name { // two services would run the same VPS
		return fmt.Errorf("The settings of %s are for %s", name, settings.Name)
	}
	return machine.Run(ctx, settings)
}

func keepLog(name string) {
	if logFolder == "" {
		log.SetFlags(0) // the journal writes the time itself
		return
	}
	if file, err := machine.OpenLog(filepath.Join(logFolder, name+".log")); err == nil {
		log.SetOutput(file)
		_ = file.CatchCrashes()
	}
}

// installPrograms has nothing to do: here, vps-setup puts this program in its place.
func installPrograms([]string) (code int) {
	fmt.Fprintln(os.Stderr, "This program is a part of VPS Control, and vps-setup starts it. There is nothing to do by hand.")
	return 2
}

// stateFolder is where the agent may write about the VPS with its settings in dir. vps-setup makes everything there, see
// agentState in cmd/vps-setup.
func stateFolder(dir string) string {
	if dir == settingsFolder {
		return filepath.Dir(triggerFile)
	}
	return filepath.Join(filepath.Dir(triggerFile), agent.OthersFolder, filepath.Base(dir))
}

// ordersFolder is the only one that belongs to the agent.
func ordersFolder(dir string) host.Folder {
	return host.Folder(filepath.Join(stateFolder(dir), "orders"))
}

// nowFile is not in the folder for orders, which only the agent can open.
func nowFile(dir string) string { return filepath.Join(stateFolder(dir), host.NowFile) }

func newMachine(_ string, settings agent.Settings) (agent.VM, error) {
	if settings.Whole {
		return machine.Whole{Name: settings.VMName}, nil
	}
	return machine.Open(settings.VMName), nil
}

const leaveKey = 0x1d // Ctrl+], as in telnet. Everything else is for the VPS

// showConsole connects this terminal with the console of a VPS.
func showConsole(ctx context.Context, name string) error {
	log.SetFlags(0)
	conn, err := machine.Open(name).Console(ctx, false)
	if err != nil {
		return err
	}
	defer conn.Close()
	fmt.Print("\x1b[?25h\r\x1b[J") // vps-setup may have been drawing here
	fmt.Print("This is the screen of the VPS. Sign in as root, with the password that you chose for it. Ctrl+] leaves.\r\n\r\n")
	keyboard := int(os.Stdin.Fd())
	before, err := term.MakeRaw(keyboard)
	if err != nil {
		return err
	}
	defer term.Restore(keyboard, before)
	defer fmt.Print("\r\n")
	return passOn(ctx, conn, os.Stdin, os.Stdout)
}

// passOn ends with Ctrl+], or when the other side ends.
func passOn(ctx context.Context, conn net.Conn, keys io.Reader, screen io.Writer) error {
	ended := make(chan error, 2)
	go func() {
		_, err := io.Copy(screen, conn)
		ended <- errors.Join(errors.New("The program that runs the VPS has ended the connection"), err)
	}()
	go func() {
		typed := make([]byte, 256)
		for {
			n, err := keys.Read(typed)
			for i, key := range typed[:n] {
				if key == leaveKey {
					_, _ = conn.Write(typed[:i])
					ended <- nil
					return
				}
			}
			if err != nil {
				ended <- nil
				return
			}
			if _, err := conn.Write(typed[:n]); err != nil {
				return // the other one says why
			}
		}
	}()
	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
		return nil
	}
}
