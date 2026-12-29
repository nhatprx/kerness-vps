//go:build !linux

package backups

import (
	"context"
	"errors"
	"os"
)

func hasFolders(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}

func bringIn(context.Context, string, string, string) error {
	return errors.New("This only works on Linux")
}
