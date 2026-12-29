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
	temporary := to + ".new"
	if err := errors.Join(remove(temporary), copyFile(from, temporary)); err != nil {
		return err
	}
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

// removeLeftovers deletes what Replace and remove could not delete. A program that still runs stays until the next time.
func removeLeftovers(path string) {
	folder, name := filepath.Split(path)
	entries, _ := os.ReadDir(folder)
	for _, e := range entries {
		if e.Name() == name+".new" || strings.HasPrefix(e.Name(), name+"-") && strings.HasSuffix(e.Name(), ".old") {
			_ = os.Remove(filepath.Join(folder, e.Name()))
		}
	}
}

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
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Chmod(info.Mode().Perm()), out.Sync(), out.Close())
}

func writeFile(path string, content []byte, mode fs.FileMode) error {
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = out.Write(content)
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
