package sites

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"vps-control/internal/siteserver"
)

const (
	maxFiles    = 20_000
	maxEntries  = 2 * maxFiles // also folders, and what is left out
	maxSize     = 500 << 20
	maxPath     = 500
	minGzipSize = 1024
)

// unpack writes the files of a build to a new folder. The build may have been written by an attacker, so this takes
// only ordinary files with ordinary names, and never more than the limits. room is for all of them on the disk, together
// with their smaller versions, and negative for no limit. size is what they take.
func unpack(r io.Reader, target string, room int64, log io.Writer) (size int64, err error) {
	if err := errors.Join(os.MkdirAll(filepath.Join(target, siteserver.FilesFolder), 0o750), os.MkdirAll(filepath.Join(target, siteserver.GzipFolder), 0o750)); err != nil {
		return 0, err
	}
	// A root refuses any path that leads out of it.
	files, err := os.OpenRoot(filepath.Join(target, siteserver.FilesFolder))
	if err != nil {
		return 0, err
	}
	defer files.Close()
	zipped, err := os.OpenRoot(filepath.Join(target, siteserver.GzipFolder))
	if err != nil {
		return 0, err
	}
	defer zipped.Close()

	in := tar.NewReader(r)
	count, left := 0, int64(maxSize)
	for entries := 0; ; entries++ {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("Could not read the output folder: %w", err)
		}
		if entries >= maxEntries {
			return 0, fmt.Errorf("The output folder has too many files. At most %d are possible", maxFiles)
		}
		name := path.Clean(h.Name)
		if h.Typeflag == tar.TypeDir || h.Typeflag == tar.TypeXGlobalHeader || isHidden(name) {
			continue
		}
		if h.Typeflag != tar.TypeReg {
			fmt.Fprintf(log, "Left out %q: it is not an ordinary file\n", name)
			continue
		}
		if !filepath.IsLocal(name) || len(name) > maxPath || strings.Contains(name, `\`) || !isPrintable(name) {
			return 0, fmt.Errorf("The output folder has a file with a name that is not allowed: %.100q", name)
		}
		if count++; count > maxFiles {
			return 0, fmt.Errorf("The output folder has too many files. At most %d are possible", maxFiles)
		}
		most := left
		if room >= 0 {
			most = min(most, max(0, room-size))
		}
		written, err := write(files, name, io.LimitReader(in, most+1))
		if err != nil {
			return 0, err
		}
		if left -= written; left < 0 {
			return 0, fmt.Errorf("The output folder is too large. At most %d MB are possible", maxSize>>20)
		}
		size += onDisk(written)
		if isTooMuch := room >= 0 && size > room; !isTooMuch && written >= minGzipSize && siteserver.IsText(name) {
			smaller, err := compress(files, zipped, name, written)
			if err != nil {
				return 0, err
			}
			size += smaller
		}
		if room >= 0 && size > room {
			return 0, fmt.Errorf("The instance needs more than the %d GB of disk that are left for it. Make something else smaller or delete it, or ask the owner of the VPS for more", room/gib)
		}
	}
	fmt.Fprintf(log, "\nFiles: %d, together %.1f MB\n", count, float64(maxSize-left)/(1<<20))
	return size, nil
}

// isHidden is for files such as .env and .git, which nobody means to publish.
func isHidden(name string) bool {
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(part, ".") && part != "." && part != ".." && part != ".well-known" {
			return true
		}
	}
	return false
}

func write(root *os.Root, name string, from io.Reader) (written int64, err error) {
	if err := root.MkdirAll(path.Dir(name), 0o750); err != nil {
		return 0, err
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return 0, err
	}
	written, err = io.Copy(f, from)
	return written, errors.Join(err, f.Close())
}

// compress keeps the smaller version of a file only if it is one, and returns what that takes on the disk.
func compress(files, zipped *os.Root, name string, size int64) (int64, error) {
	from, err := files.Open(name)
	if err != nil {
		return 0, err
	}
	defer from.Close()
	r, w := io.Pipe()
	go func() {
		z := gzip.NewWriter(w)
		_, err := io.Copy(z, from)
		w.CloseWithError(errors.Join(err, z.Close()))
	}()
	defer r.Close()
	written, err := write(zipped, name, r)
	if err == nil && written >= size {
		return 0, zipped.Remove(name)
	}
	return onDisk(written), err
}
