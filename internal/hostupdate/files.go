package hostupdate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const isWindows = runtime.GOOS == "windows"

// patiently tries again on Windows, where a file cannot be renamed or deleted while somebody else reads it, such as a
// virus scanner.
func patiently(work func() error) (err error) {
	for range 20 {
		if err = work(); err == nil || !isWindows || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// Replace puts a copy of a file in place, also of a program that runs. A power cut leaves either the old or the new one. Only
// a program that runs on Windows is away for a moment, because it can be renamed there but not replaced.
//
// The copy gets the mode of the file, but the owner and, on Windows, the rights that new files in that folder get. So this is
// not for files with rights of their own, such as keys.
func Replace(from, to string) error {
	return replace(to, func(temporary string) error { return copyFile(from, temporary) })
}

// ReplaceWith is Replace with a file that is open already, whatever is at its path now.
func ReplaceWith(from *os.File, to string) error {
	return replace(to, func(temporary string) error { return copyOpen(from, temporary) })
}

// Place is Replace with a program that is not in a file yet.
func Place(program []byte, to string) error {
	return replace(to, func(temporary string) error { return writeFile(temporary, program, 0o755) })
}

func replace(to string, makeCopy func(temporary string) error) error {
	temporary := to + ".new"
	err := remove(temporary)
	if err == nil {
		err = makeCopy(temporary)
	}
	if err == nil {
		err = rename(temporary, to)
	}
	if err != nil {
		_ = os.Remove(temporary) // half a copy on a full disk would leave no room for anything else
	}
	return err
}

// rename also replaces a program that runs on Windows.
func rename(temporary, to string) error {
	return patiently(func() error {
		err := os.Rename(temporary, to)
		if err == nil || !isWindows || !exists(to) {
			return err
		}
		aside := asideOf(to)
		if os.Rename(to, aside) != nil {
			return err
		}
		if err := os.Rename(temporary, to); err != nil {
			return errors.Join(err, os.Rename(aside, to))
		}
		_ = os.Remove(aside) // works only when it does not run. Otherwise removeLeftovers does it later
		return nil
	})
}

func asideOf(path string) string { return fmt.Sprintf("%s-%08x.old", path, rand.Uint32()) }

// remove has no error when there is nothing.
func remove(path string) error {
	err := os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil && isWindows { // it may be a program that runs
		return patiently(func() error { return os.Rename(path, asideOf(path)) })
	}
	return err
}

var asideName = regexp.MustCompile(`^-[0-9a-f]{8}\.old$`) // what asideOf adds

// removeLeftovers deletes what Replace and remove could not delete. A program that still runs stays until the next time.
func removeLeftovers(path string) {
	folder, name := filepath.Split(path)
	entries, _ := os.ReadDir(folder)
	for _, e := range entries {
		if rest, ok := strings.CutPrefix(e.Name(), name); ok && (rest == ".new" || asideName.MatchString(rest)) {
			_ = os.Remove(filepath.Join(folder, e.Name()))
		}
	}
}

// write is replaced by tests, with a disk that is full.
var write = io.Copy

// copyFile makes a new file, and has it on the disk before it returns.
func copyFile(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a plain file", from)
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	return copyOpen(in, to)
}

func copyOpen(in *os.File, to string) error {
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = write(out, in)
	return errors.Join(err, out.Chmod(info.Mode().Perm()), out.Sync(), out.Close())
}

// writeFile makes a new file, so it does not write through a link that somebody else has put there.
func writeFile(path string, content []byte, mode fs.FileMode) error {
	if err := patiently(func() error { return os.Remove(path) }); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = write(out, bytes.NewReader(content))
	return errors.Join(err, out.Chmod(mode), out.Sync(), out.Close())
}

// isSame is false when one of the two cannot be read.
func isSame(a, b string) bool {
	infoA, err1 := os.Lstat(a)
	infoB, err2 := os.Lstat(b)
	if err1 != nil || err2 != nil || infoA.Mode() != infoB.Mode() || infoA.Size() != infoB.Size() {
		return false
	}
	one, err1 := os.ReadFile(a)
	other, err2 := os.ReadFile(b)
	return err1 == nil && err2 == nil && bytes.Equal(one, other)
}
