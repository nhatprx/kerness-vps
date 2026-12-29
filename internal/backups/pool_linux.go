package backups

import "golang.org/x/sys/unix"

// hasFolders says whether there are folders in dir, without the right to look into it. A folder has two names of its own,
// and one more in each folder in it. On the few file systems that do not count them, the answer is yes.
func hasFolders(dir string) bool {
	var info unix.Stat_t
	return unix.Stat(dir, &info) == nil && info.Nlink != 2
}
