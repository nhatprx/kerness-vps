//go:build !darwin && !windows

package main

import "errors"

var errUnsupported = errors.New("This system cannot run it in the background. Use: vps-connect KEY_FILE.conf")

func checkBackground() error               { return errUnsupported }
func startBackground(_, _, _ string) error { return errUnsupported }
func stopBackground() error                { return nil }
func forgetBackground() error              { return nil }
