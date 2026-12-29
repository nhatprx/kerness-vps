//go:build !linux && !darwin

package poolsetup

import "errors"

func swap(_, _ string) error { return errors.New("This only works on Linux") }
