package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const label = "vps-control.connect"

func agentFile() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), err
}

func service() string { return fmt.Sprintf("gui/%d/%s", os.Getuid(), label) }

// launchctl does not end with Ctrl+C, which is for this program: it still has to start the service again.
func launchctl(args ...string) *exec.Cmd {
	cmd := exec.Command("launchctl", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

func isRunning() bool { return launchctl("print", service()).Run() == nil }

func checkBackground() error { return nil }

func startBackground(program, key, logFile string) error {
	file, err := agentFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	var text strings.Builder
	text.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + label + `</string>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>ProgramArguments</key><array>`)
	for _, arg := range []string{program, "background", key} {
		text.WriteString("<string>" + escape(arg) + "</string>")
	}
	text.WriteString("</array>\n<key>StandardErrorPath</key><string>" + escape(logFile) + "</string>\n</dict></plist>\n")
	if err := os.WriteFile(file, []byte(text.String()), 0o644); err != nil {
		return err
	}
	if out, err := launchctl("bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), file).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl: %w %s", err, out)
	}
	return nil
}

// startNext has nothing to do: launchd starts the program again when it ends, and that is the new one by now.
func startNext(_, _, _ string) error { return nil }

// runWithUs needs nothing special: launchd ends all programs of a service together.
func runWithUs(cmd *exec.Cmd) error { return cmd.Run() }

func escape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s)) // a strings.Builder never fails
	return b.String()
}

func stopBackground() error {
	if !isRunning() {
		return nil
	}
	_ = launchctl("bootout", service()).Run()
	for range 50 { // launchctl returns before the program has ended
		if !isRunning() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("Could not stop the copy that runs in the background")
}

func forgetBackground() error {
	file, err := agentFile()
	if err != nil {
		return err
	}
	if err := os.Remove(file); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func adviceAfterInstall() (heading, text string)       { return "", "" }
func adviceAfterRemoval(string) (heading, text string) { return "", "" }

func openBrowser() { _ = exec.Command("open", dashboard).Run() }
