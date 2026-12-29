//go:build !linux

package backups

import "errors"

func confine(...string) error { return errors.New("This only works on Linux") }
