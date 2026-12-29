//go:build !linux

package backups

import "os"

func hasFolders(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}
