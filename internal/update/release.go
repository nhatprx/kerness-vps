// Package update brings the VPS to a new version of VPS Control, and back when that does not work. The dashboard, an
// ordinary user, only looks for new versions and asks systemd for one. Everything else is done by root in apply.go.
package update

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"vps-control/internal/deploykey"
)

// Version of this program, which deploy/release.sh and deploy/deploy.sh set. It is empty in a build for development.
var Version string

// publicKey belongs to the owner's private key, see cmd/vps-release. While it is empty there are no updates.
//
//go:embed release.pub
var publicKey string

const (
	repository = "nhatprx/vps-setup"
	// ManifestFile is alone in the newest commit of the branch vps-latest, and ArchiveFile in that of the tag
	// vps-VERSION. See deploy/release.sh.
	ManifestFile = "vps.json"
	ArchiveFile  = "vps.tar.gz"
	// keyFile is in the data directory. It opens the repository while that is private.
	keyFile = "github-updates.key"

	maxManifest = 64 << 10
	maxArchive  = 90 << 20 // GitHub takes no files above 100 MB
)

// Release is what the owner signs.
type Release struct {
	Version string `json:"version"`
	Arch    string `json:"arch"` // as Go names it
	Size    int64  `json:"size"` // of the archive
	SHA256  string `json:"sha256"`
	Notes   string `json:"notes"`
}

// signed keeps the release as the exact text that the signature is for.
type signed struct {
	Release   string `json:"release"`
	Signature []byte `json:"signature"`
}

// versionForm has a fixed width, so that a newer version is also the greater text.
var versionForm = regexp.MustCompile(`^20\d\d\.[01]\d\.[0-3]\d-[0-2]\d[0-5]\d$`)

var (
	errNoKey      = errors.New("This version was made without a release key, so it cannot update itself")
	errBadVersion = errors.New("This version is not valid")
	errForged     = errors.New("The new version is not signed with the owner's key, so it is refused")
)

func PublicKey() (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKey))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errNoKey
	}
	return raw, nil
}

func (r Release) check() error {
	sum, err := hex.DecodeString(r.SHA256)
	if !versionForm.MatchString(r.Version) || r.Arch == "" || r.Size <= 0 || r.Size > maxArchive || err != nil || len(sum) != sha256.Size || strings.TrimSpace(r.Notes) == "" {
		return errors.New("The description of the new version is not complete")
	}
	return nil
}

// Seal makes the manifest of a release.
func Seal(r Release, key ed25519.PrivateKey) ([]byte, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	text, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(signed{string(text), ed25519.Sign(key, text)})
	if len(raw) > maxManifest {
		return nil, errors.New("The notes are too long")
	}
	return raw, err
}

// unseal looks at nothing before the signature is right.
func unseal(raw []byte, key ed25519.PublicKey) (Release, error) {
	var s signed
	var r Release
	if err := json.Unmarshal(raw, &s); err != nil || !ed25519.Verify(key, []byte(s.Release), s.Signature) {
		return r, errForged
	}
	if err := json.Unmarshal([]byte(s.Release), &r); err != nil {
		return r, err
	}
	return r, r.check()
}

// isNews says whether r is for this computer and newer than what it has.
func (r Release) isNews(installed string) bool {
	return installed != "" && r.Arch == runtime.GOARCH && cmp.Compare(r.Version, installed) > 0
}

// Fetch writes the manifest of the newest version to out, or the archive of the given version. It is not trusted: the
// signature decides. dir has the deploy key, if there is one.
func Fetch(ctx context.Context, dir, version string, out io.Writer) error {
	within, ref, file, limit := time.Minute, "refs/heads/vps-latest", ManifestFile, int64(maxManifest)
	if version != "" {
		if !versionForm.MatchString(version) {
			return errBadVersion
		}
		within, ref, file, limit = 20*time.Minute, "refs/tags/vps-"+version, ArchiveFile, maxArchive
	}
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	source := deploykey.Public(repository)
	if key := filepath.Join(dir, keyFile); exists(key) {
		source = deploykey.Private(repository, key)
	}
	err := read(ctx, source, ref, file, &limited{out, limit})
	switch {
	case errors.Is(err, deploykey.ErrDenied), errors.Is(err, deploykey.ErrNotPublic):
		return errors.New("GitHub does not let the VPS read " + repository + ". While this repository is private, it needs the deploy key of the VPS")
	case err != nil && strings.Contains(err.Error(), "couldn't find remote ref"):
		return errors.New("There is no version for the VPS at GitHub yet")
	}
	return err
}

// read writes one file of a repository to out.
func read(ctx context.Context, source deploykey.Repository, ref, file string, out io.Writer) error {
	folder, err := os.MkdirTemp("/var/tmp", "vps-control-update-") // on the disk, and not in memory as /tmp may be
	if err != nil {
		return err
	}
	defer os.RemoveAll(folder)
	code, packed := filepath.Join(folder, "code"), filepath.Join(folder, "file.tar")
	if err := source.Fetch(ctx, code, ref); err != nil {
		return err
	}
	if _, err := source.Git(ctx, "--git-dir="+code, "archive", "--format=tar", "--output="+packed, "FETCH_HEAD", "--", file); err != nil {
		return err
	}
	tarFile, err := os.Open(packed)
	if err != nil {
		return err
	}
	defer tarFile.Close()
	for entries := tar.NewReader(tarFile); ; {
		h, err := entries.Next()
		if err != nil {
			return fmt.Errorf("The file %s at GitHub cannot be read: %w", file, err)
		}
		if h.Typeflag == tar.TypeReg && h.Name == file {
			_, err := io.Copy(out, entries)
			return err
		}
	}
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

// fetcher is Fetch for one VPS.
type fetcher func(ctx context.Context, version string, out io.Writer) error

func (fetch fetcher) latest(ctx context.Context) (Release, error) {
	key, err := PublicKey()
	if err != nil {
		return Release{}, err
	}
	var raw bytes.Buffer
	if err := fetch(ctx, "", &limited{&raw, maxManifest}); err != nil {
		return Release{}, err
	}
	return unseal(raw.Bytes(), key)
}

// download leaves the archive at path only when it is the one that was signed.
func (fetch fetcher) download(ctx context.Context, r Release, path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	err = fetch(ctx, r.Version, &limited{io.MultiWriter(file, hash), r.Size})
	if err == nil && hex.EncodeToString(hash.Sum(nil)) != r.SHA256 {
		err = errors.New("The downloaded version is damaged or was exchanged, so it is refused")
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}
