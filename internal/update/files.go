package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"vps-control/internal/disk"
)

var fileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._-]{0,100}$`)

// unpack writes the files of an archive into dir, which is new. An archive has files only, and no folders or links.
func unpack(archive, dir string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	zipped, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	left := int64(2 * largest)
	for entries := tar.NewReader(zipped); ; {
		h, err := entries.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if left -= h.Size; h.Typeflag != tar.TypeReg || !fileName.MatchString(h.Name) || left < 0 {
			return fmt.Errorf("The new version has something unexpected in it: %q", h.Name)
		}
		out, err := os.OpenFile(filepath.Join(dir, h.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, entries)
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// same is also true when neither file is there.
func same(a, b string) bool {
	one, err1 := os.Open(a)
	other, err2 := os.Open(b)
	defer one.Close() // does nothing when there is none
	defer other.Close()
	if err1 != nil || err2 != nil {
		return errors.Is(err1, fs.ErrNotExist) && errors.Is(err2, fs.ErrNotExist)
	}
	// Piece by piece: together, two copies of the larger programs do not fit into the memory of a small VPS.
	piece, next := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, err1 := io.ReadFull(one, piece)
		m, err2 := io.ReadFull(other, next)
		if !bytes.Equal(piece[:n], next[:m]) {
			return false
		}
		if err1 != nil || err2 != nil {
			return isEnd(err1) && isEnd(err2)
		}
	}
}

func isEnd(err error) bool { return err == io.EOF || err == io.ErrUnexpectedEOF }

// replace puts a copy of a file of root in place in one go, so that a power cut leaves either the old or the new one.
func replace(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	temporary := to + ".new" // the dot makes sudo ignore it in sudoers.d
	if err := os.Remove(temporary); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Chmod(info.Mode().Perm()), out.Close()); err != nil {
		return err
	}
	return os.Rename(temporary, to)
}

// copyFolder makes the plain files of one folder those of another. Folders in them are left alone. The user of the
// dashboard can write to one of the two, so nothing here follows a link to another place.
func copyFolder(from, to string) error {
	source, err := os.OpenRoot(from)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.OpenRoot(to)
	if err != nil {
		return err
	}
	defer target.Close()
	wanted, err := plainFiles(source)
	if err != nil {
		return err
	}
	present, err := plainFiles(target)
	if err != nil {
		return err
	}
	var errs []error
	for name := range present {
		if !wanted[name] {
			errs = append(errs, target.Remove(name))
		}
	}
	for name := range wanted {
		if err := copyOver(source, target, name); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func plainFiles(dir *os.Root) (map[string]bool, error) {
	entries, err := fs.ReadDir(dir.FS(), ".")
	files := map[string]bool{}
	for _, e := range entries {
		if e.Type().IsRegular() {
			files[e.Name()] = true
		}
	}
	return files, err
}

func copyOver(source, target *os.Root, name string) error {
	in, err := source.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0) // must not wait for a pipe
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("This is not a plain file")
	}
	uid, gid, err := ownerOf(info)
	if err != nil {
		return err
	}
	const temporary = ".update.new"
	if err := target.RemoveAll(temporary); err != nil {
		return err
	}
	out, err := target.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Chown(uid, gid), out.Chmod(info.Mode().Perm()), out.Close()); err != nil {
		return err
	}
	return target.Rename(temporary, name)
}

func sizeOf(paths []string) (total int64) {
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total
}

func freeSpace(path string) (int64, error) {
	space, err := disk.Of(path)
	return int64(space.Available), err
}
