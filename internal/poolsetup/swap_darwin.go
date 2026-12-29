package poolsetup

import "golang.org/x/sys/unix"

// swap is only here for the tests on a Mac.
func swap(a, b string) error { return unix.RenamexNp(a, b, unix.RENAME_SWAP) }
