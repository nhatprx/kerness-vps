//go:build !darwin && !linux && !windows

package main

import (
	"errors"
	"os/exec"
)

var errUnsupported = errors.New("This system cannot run it in the background. Add --window to run it until you close the window: vps-connect connect KEY_FILE.conf --window")

func checkBackground() error                           { return errUnsupported }
func startBackground(_, _, _ string) error             { return errUnsupported }
func startNext(_, _, _ string) error                   { return errUnsupported }
func runWithUs(cmd *exec.Cmd) error                    { return cmd.Run() }
func stopBackground() error                            { return nil }
func forgetBackground() error                          { return nil }
func adviceAfterInstall() (heading, text string)       { return "", "" }
func adviceAfterRemoval(string) (heading, text string) { return "", "" }
func openBrowser()                                     {}
