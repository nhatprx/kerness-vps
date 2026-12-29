// Package update brings the VPS to a new version of VPS Control, and back when that does not work. The dashboard, an
// ordinary user, only looks for new versions and asks systemd for one. Everything else is done by root in apply.go.
package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"runtime"

	"vps-control/internal/release"
)

// archiveFile is what the file of a new version is called on the VPS until it is unpacked.
const archiveFile = "vps.tar.gz"

// largest is more than any file of a release may have.
const largest = 200 << 20

var errBadVersion = errors.New("This version is not valid")

// forThis is the file of a release that a VPS with this kind of processor needs.
var forThis = release.VPS(runtime.GOARCH)

// isNews says whether r is newer than what is installed, and has something for this VPS.
func isNews(r release.Release, installed string) bool {
	_, ok := r.Files[forThis]
	return ok && release.IsNewer(r.Version, installed)
}

// Fetch writes the signed list of the newest version to out, or the file for this VPS of the given version. It is not
// trusted: the signature decides.
func Fetch(ctx context.Context, version string, out io.Writer) error {
	return release.Fetch(ctx, version, forThis, out)
}

// limited refuses what is longer than it should be.
type limited struct {
	out  io.Writer
	left int64
}

func (l *limited) Write(p []byte) (int, error) {
	if l.left -= int64(len(p)); l.left < 0 {
		return 0, errors.New("The new version is larger than it should be, so it is refused")
	}
	return l.out.Write(p)
}

// fetcher is Fetch, by whoever may do it.
type fetcher func(ctx context.Context, version string, out io.Writer) error

func (fetch fetcher) latest(ctx context.Context) (release.Release, error) {
	var raw bytes.Buffer
	if err := fetch(ctx, "", &limited{&raw, 1 << 20}); err != nil { // Open is stricter; this only keeps it out of the memory
		return release.Release{}, err
	}
	return release.Open(raw.Bytes())
}

// download leaves the file for this VPS at path only when it is the one that was signed. It does what Download of a
// release does, but gets the content from another process: see fetchAs.
func (fetch fetcher) download(ctx context.Context, r release.Release, path string) error {
	want, ok := r.Files[forThis]
	if !ok {
		return release.ErrNoFile
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	err = fetch(ctx, r.Version, &limited{io.MultiWriter(file, hash), want.Size})
	if err == nil && hex.EncodeToString(hash.Sum(nil)) != want.SHA256 {
		err = errors.New("The downloaded version is damaged or was exchanged, so it is refused")
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}
