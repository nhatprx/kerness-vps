// Package unixtest is for tests of the programs on the VPS, so that all tests can also run on Windows.
package unixtest

import (
	"io/fs"
	"runtime"
	"testing"
)

// Needs skips a test on Windows, which does not have what it is about.
func Needs(t testing.TB, what string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs " + what)
	}
}

// HasMode is always true on Windows: its files have no such rights.
func HasMode(info fs.FileInfo, want fs.FileMode) bool {
	return runtime.GOOS == "windows" || info.Mode().Perm() == want
}
