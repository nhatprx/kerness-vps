package backups

import (
	"cmp"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// hasFolders says whether there are folders in dir, without the right to look into it. A folder has two names of its own,
// and one more in each folder in it. On the few file systems that do not count them, the answer is yes.
func hasFolders(dir string) bool {
	var info unix.Stat_t
	return unix.Stat(dir, &info) == nil && info.Nlink != 2
}

// bringIn copies the folder from into dir, as name, for the owner of dir. Each folder is theirs before anything is in
// it. So they can delete what is there at any moment, also when this is killed in the middle.
//
// They can also put links there meanwhile, but os.Root does not follow those out of dir.
func bringIn(ctx context.Context, from, dir, name string) error {
	var owner unix.Stat_t
	if err := unix.Stat(dir, &owner); err != nil {
		return err
	}
	uid, gid := int(owner.Uid), int(owner.Gid)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return filepath.WalkDir(from, func(path string, e fs.DirEntry, err error) error {
		if err := cmp.Or(err, ctx.Err()); err != nil {
			return err
		}
		inside, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		to := filepath.Join(name, inside)
		info, err := e.Info()
		if err != nil {
			return err
		}
		switch {
		case e.IsDir():
			// Everybody may look into it as long as it is root's and empty: "find -delete" does. Nobody else gets as far.
			if err := root.Mkdir(to, 0o755); err != nil {
				return err
			}
			if err := root.Lchown(to, uid, gid); err != nil {
				return err
			}
			return root.Chmod(to, info.Mode().Perm()|0o700)
		case e.Type() == fs.ModeSymlink:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := root.Symlink(target, to); err != nil {
				return err
			}
			return root.Lchown(to, uid, gid)
		case e.Type().IsRegular():
			in, err := os.Open(path)
			if err != nil {
				return err
			}
			defer in.Close()
			out, err := root.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, in)
			if err := cmp.Or(err, out.Chown(uid, gid), out.Chmod(info.Mode().Perm()), out.Close()); err != nil {
				return err
			}
			return root.Chtimes(to, time.Time{}, info.ModTime())
		}
		return nil // sockets and the like are made again by whoever needs them
	})
}
