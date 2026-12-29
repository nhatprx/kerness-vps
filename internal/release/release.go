// Package release says what a version of VPS Control consists of, gets it from GitHub, and refuses everything that the
// owner did not sign. The VPS, the programs on other computers and the program that signs all use it. It needs only the
// standard library, so that no code of others runs next to the key for signing.
package release

import (
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	// ManifestFile is the signed list of the files of a release. It is not in itself.
	ManifestFile = "release.json"

	product     = "vps-control"
	maxManifest = 64 << 10
	maxFile     = 200 << 20
)

// publicKeys belong to the private keys of the owner, see cmd/vps-release. Each line is one, and each counts.
//
//go:embed release.pub
var publicKeys string

// File is what has to be right about a file.
type File struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"` // in small letters
}

// Release is what the owner signs. The names of the files say what each is for, see VPS and Program.
type Release struct {
	Product string          `json:"product"` // so that something else signed with the same key does not count here
	Version string          `json:"version"`
	Notes   string          `json:"notes"`
	Files   map[string]File `json:"files"`
}

// signed keeps the release as the exact text that the signatures are for. One of them has to fit. With several, a
// release can be signed with an old and a new key, so that computers which missed some versions can still get it.
type signed struct {
	Release    string   `json:"release"`
	Signatures []string `json:"signatures"`
}

// ErrNoFile is not a fault of the release: it has nothing for this kind of computer.
var ErrNoFile = errors.New("This version has nothing for this computer")

var (
	errNoKey  = errors.New("This program was made without a release key, so it cannot get new versions")
	errForged = errors.New("The new version is not signed with the owner's key, so it is refused")
)

var (
	fileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,100}$`)
	checksum = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// VPS is the file with everything that the VPS needs. The arch is as Go names it.
func VPS(arch string) string { return "vps-linux-" + arch + ".tar.gz" }

// Program is the file of vps-setup or vps-connect for one kind of computer.
func Program(name, goos, goarch string) string {
	file := name + "-" + goos + "-" + goarch
	if goos == "windows" {
		file += ".exe"
	}
	return file
}

// Keys are those that this program trusts.
func Keys() ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for line := range strings.Lines(publicKeys) {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(line)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, errNoKey
		}
		keys = append(keys, raw)
	}
	if len(keys) == 0 {
		return nil, errNoKey
	}
	return keys, nil
}

func (r Release) check() error {
	switch {
	case r.Product != product:
		return errors.New("This is signed, but it is not a version of VPS Control")
	case !Valid(r.Version):
		return fmt.Errorf("%q is not a version that can be released", r.Version)
	case strings.TrimSpace(r.Notes) == "":
		return errors.New("Nothing says what is new in this version")
	case len(r.Files) == 0:
		return errors.New("This version has no files")
	}
	for name, file := range r.Files {
		if !fileName.MatchString(name) || strings.EqualFold(name, ManifestFile) {
			return fmt.Errorf("A release cannot have a file with the name %q", name)
		}
		if file.Size <= 0 || file.Size > maxFile || !checksum.MatchString(file.SHA256) {
			return fmt.Errorf("The size or the checksum of %s cannot be right", name)
		}
	}
	return nil
}

// Seal makes the list, signed with every key.
func Seal(r Release, keys ...ed25519.PrivateKey) ([]byte, error) {
	if len(keys) == 0 {
		return nil, errors.New("There is no key to sign with")
	}
	r.Product = product
	if err := r.check(); err != nil {
		return nil, err
	}
	text, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	list := signed{Release: string(text)}
	for _, key := range keys {
		list.Signatures = append(list.Signatures, base64.StdEncoding.EncodeToString(ed25519.Sign(key, text)))
	}
	raw, err := json.Marshal(list)
	if len(raw) > maxManifest {
		return nil, errors.New("The notes are too long")
	}
	return raw, err
}

// Open looks at nothing before a signature is right.
func Open(raw []byte) (Release, error) {
	keys, err := Keys()
	if err != nil {
		return Release{}, err
	}
	var list signed
	if len(raw) > maxManifest || json.Unmarshal(raw, &list) != nil || !list.isSignedBy(keys) {
		return Release{}, errForged
	}
	var r Release
	if err := json.Unmarshal([]byte(list.Release), &r); err != nil {
		return Release{}, fmt.Errorf("The new version cannot be read: %w", err)
	}
	if err := r.check(); err != nil {
		return Release{}, err
	}
	return r, nil
}

func (s signed) isSignedBy(keys []ed25519.PublicKey) bool {
	for _, text := range s.Signatures {
		signature, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			continue // another one may be right
		}
		for _, key := range keys {
			if ed25519.Verify(key, []byte(s.Release), signature) {
				return true
			}
		}
	}
	return false
}
