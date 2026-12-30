package hostkey

import (
	"os"
	"slices"

	"golang.org/x/sys/unix"
)

// Spares are the folders in which a spare key can be: the drives of this Mac, and the current folder. Network drives are not
// among them, because they may never answer.
func Spares() (places []string) {
	var drives []unix.Statfs_t
	if n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT); err == nil {
		drives = make([]unix.Statfs_t, n)
		n, _ = unix.Getfsstat(drives, unix.MNT_NOWAIT)
		drives = drives[:max(0, min(n, len(drives)))]
	}
	for _, drive := range drives {
		if drive.Flags&unix.MNT_LOCAL != 0 {
			places = append(places, unix.ByteSliceToString(drive.Mntonname[:]))
		}
	}
	if here, err := os.Getwd(); err == nil && !slices.Contains(places, here) {
		places = append(places, here)
	}
	return places
}
