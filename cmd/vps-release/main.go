// Command vps-release signs new versions, and checks them. The workflow that makes a release runs it, and the owner's
// computer when it makes the key:
//
//	go run ./cmd/vps-release key                          once: makes the key
//	go run ./cmd/vps-release check                        is the key there, and one that this version trusts?
//	go run ./cmd/vps-release sign VERSION NOTES FOLDER    signs all files of the folder, into release.json there
//	go run ./cmd/vps-release verify VERSION FOLDER        are all files there and right, and nothing else?
//	go run ./cmd/vps-release newer VERSION LAST           can VERSION come after LAST? "" when there is none yet
//
// The key is in VPS_RELEASE_KEY, or in a file. There can be several, one per line, and all of them sign. That is for the
// time after a new key was made: computers with an older version still know only the old one.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"vps-control/internal/release"
)

const (
	keyVariable = "VPS_RELEASE_KEY"
	publicFile  = "internal/release/release.pub"
	// The npm package can only have files of its own folder, so it has a copy.
	publicCopy = "npm/release.pub"
)

var errUsage = errors.New(`Usage: vps-release [-key FILE]... key | check | sign VERSION NOTES FOLDER
       vps-release verify VERSION FOLDER
       vps-release newer VERSION LAST`)

func main() {
	err := run(os.Args[1:], os.Stdout)
	if errors.Is(err, errUsage) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	var files []string
	flags := flag.NewFlagSet("vps-release", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Func("key", "file with the secret key", func(path string) error { files = append(files, path); return nil })
	if flags.Parse(args) != nil {
		return errUsage
	}
	for _, path := range files {
		if keys, err := parseKeys(path); err == nil && len(keys) > 0 {
			return errors.New("-key wants the name of a file, and not the key itself") // and nothing below prints it
		}
	}
	switch command := flags.Arg(0); {
	case command == "key" && flags.NArg() == 1 && len(files) <= 1:
		return makeKey(append(files, defaultFile())[0], out)
	case command == "check" && flags.NArg() == 1:
		return check(files, out)
	case command == "sign" && flags.NArg() == 4:
		return sign(files, flags.Arg(1), flags.Arg(2), flags.Arg(3))
	case command == "verify" && flags.NArg() == 3 && len(files) == 0:
		return verify(flags.Arg(1), flags.Arg(2))
	case command == "newer" && flags.NArg() == 3 && len(files) == 0:
		return newer(flags.Arg(1), flags.Arg(2))
	}
	return errUsage
}

func defaultFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".vps-control", "release.key")
}

func makeKey(path string, out io.Writer) error {
	if _, err := os.Stat(publicFile); err != nil {
		return errors.New("Run this in the folder of the project")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // never replaces a key
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("There is a key at %s already, so no new one was made", path)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(file, base64.StdEncoding.EncodeToString(private.Seed()))
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	places := []string{publicFile}
	if _, err := os.Stat(filepath.Dir(publicCopy)); err == nil {
		places = append(places, publicCopy)
	}
	for _, place := range places {
		if err := os.WriteFile(place, []byte(base64.StdEncoding.EncodeToString(public)+"\n"), 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, `Secret key: %s
Keep a second copy in a safe place. Never put it in git, and never send it to anybody.
Public key: %s. Commit this.
If there was a key before: computers with an older version only know that one. Sign with both keys from now on.
`, path, strings.Join(places, " and "))
	return nil
}

func check(files []string, out io.Writer) error {
	keys, err := readKeys(files)
	if err != nil {
		return err
	}
	trusted, err := release.Keys()
	if err != nil {
		return err
	}
	for i, key := range keys {
		answer := "does not belong to " + publicFile + ". It only helps computers with an older version"
		if isTrusted(key, trusted) {
			answer = "belongs to " + publicFile
		}
		fmt.Fprintf(out, "Key %d of %d %s\n", i+1, len(keys), answer)
	}
	return nil
}

// readKeys refuses keys that no computer with this version would believe. No text that it returns has a key in it.
func readKeys(files []string) ([]ed25519.PrivateKey, error) {
	var keys []ed25519.PrivateKey
	add := func(source, text string) error {
		found, err := parseKeys(text)
		if err != nil {
			return fmt.Errorf("%s has something in it that is not a release key", source)
		}
		if len(found) == 0 {
			return fmt.Errorf("%s is empty", source)
		}
		for _, key := range found {
			if !slices.ContainsFunc(keys, func(k ed25519.PrivateKey) bool { return k.Equal(key) }) {
				keys = append(keys, key)
			}
		}
		return nil
	}
	if text, ok := os.LookupEnv(keyVariable); ok {
		if err := add(keyVariable, text); err != nil {
			return nil, err
		}
	} else if len(files) == 0 {
		files = []string{defaultFile()}
	}
	for _, path := range files {
		text, err := readKeyFile(path)
		if err != nil {
			return nil, err
		}
		if err := add(path, text); err != nil {
			return nil, err
		}
	}
	trusted, err := release.Keys()
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(keys, func(k ed25519.PrivateKey) bool { return isTrusted(k, trusted) }) {
		return nil, fmt.Errorf("No key here belongs to %s. Every computer with this version would refuse the next one", publicFile)
	}
	return keys, nil
}

func isTrusted(key ed25519.PrivateKey, trusted []ed25519.PublicKey) bool {
	return slices.ContainsFunc(trusted, func(k ed25519.PublicKey) bool { return k.Equal(key.Public()) })
}

func readKeyFile(path string) (string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("There is no release key at %s. Bring it from the place where you keep it. If there was never one: go run ./cmd/vps-release key", path)
	}
	if err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 { // files on Windows have no such rights
		return "", fmt.Errorf("Other people on this computer can read %s. Fix it with: chmod 600 '%s'", path, path)
	}
	raw, err := os.ReadFile(path)
	return string(raw), err
}

func parseKeys(text string) ([]ed25519.PrivateKey, error) {
	var keys []ed25519.PrivateKey
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		seed, err := base64.StdEncoding.DecodeString(line)
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, errors.New("This is not a release key")
		}
		keys = append(keys, ed25519.NewKeyFromSeed(seed))
	}
	return keys, nil
}

func sign(keyFiles []string, version, notesFile, folder string) error {
	keys, err := readKeys(keyFiles)
	if err != nil {
		return err
	}
	notes, err := os.ReadFile(notesFile)
	if err != nil {
		return err
	}
	files, err := list(folder)
	if err != nil {
		return err
	}
	sealed, err := release.Seal(release.Release{Version: version, Notes: strings.TrimSpace(string(notes)), Files: files}, keys...)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(folder, release.ManifestFile), sealed, 0o644)
}

func verify(version, folder string) error {
	raw, err := os.ReadFile(filepath.Join(folder, release.ManifestFile))
	if err != nil {
		return err
	}
	r, err := release.Open(raw)
	if err != nil {
		return err
	}
	if r.Version != version {
		return fmt.Errorf("This is version %s, and not %s", r.Version, version)
	}
	present, err := list(folder)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(r.Files)) {
		if file, ok := present[name]; !ok {
			errs = append(errs, fmt.Errorf("%s is missing", name))
		} else if file != r.Files[name] {
			errs = append(errs, fmt.Errorf("%s is not the file that was signed", name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(present)) {
		if _, ok := r.Files[name]; !ok {
			errs = append(errs, fmt.Errorf("%s is not in the signed list", name))
		}
	}
	return errors.Join(errs...)
}

// list describes the files of a folder, apart from the signed list itself.
func list(folder string) (map[string]release.File, error) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	files := map[string]release.File{}
	for _, entry := range entries {
		if entry.Name() == release.ManifestFile {
			continue
		}
		if !entry.Type().IsRegular() {
			return nil, fmt.Errorf("%s is not a plain file", entry.Name())
		}
		if files[entry.Name()], err = describe(filepath.Join(folder, entry.Name())); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func describe(path string) (release.File, error) {
	file, err := os.Open(path)
	if err != nil {
		return release.File{}, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	return release.File{Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))}, err
}

func newer(version, last string) error {
	if !release.Valid(version) {
		return fmt.Errorf("%q is not a version that can be released", version)
	}
	if last != "" && !release.IsNewer(version, last) {
		return fmt.Errorf("Version %s cannot come after %s. It has to be newer", version, last)
	}
	return nil
}
