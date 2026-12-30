// Package config stores the few values that must exist before the dashboard can start.
package config

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

const (
	MinPasswordLength = 10
	MaxPasswordLength = 200
)

type Config struct {
	PasswordHash string `json:"passwordHash"`
	// HostKey is the public key of the computer that runs the VPS, as a line of authorized_keys, or "". It belongs to this
	// one VPS, like its own keys: the restore of a backup leaves it alone, and an update that is undone puts back the one
	// from right before.
	HostKey string `json:"hostKey,omitempty"`
}

func path(dir string) string { return filepath.Join(dir, "config.json") }

func Load(dir string) (Config, error) {
	var c Config
	raw, err := os.ReadFile(path(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return c, errors.New("There is no configuration yet. Run: vps-control setup")
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("Could not read %s: %w", path(dir), err)
	}
	if c.PasswordHash == "" {
		return c, errors.New("No password is set yet. Run: vps-control setup")
	}
	return c, nil
}

func Save(dir string, c Config) error { return WriteJSON(path(dir), c) }

// Keeper lets several parts of the dashboard change the configuration.
type Keeper struct {
	dir string
	mu  sync.Mutex
	now Config
}

func Keep(dir string, now Config) *Keeper { return &Keeper{dir: dir, now: now} }

func (k *Keeper) change(edit func(*Config)) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	next := k.now
	edit(&next)
	if err := Save(k.dir, next); err != nil {
		return err
	}
	k.now = next
	return nil
}

func (k *Keeper) SetPasswordHash(hash string) error {
	return k.change(func(c *Config) { c.PasswordHash = hash })
}

func (k *Keeper) SetHostKey(line string) error { return k.change(func(c *Config) { c.HostKey = line }) }

func (k *Keeper) HostKey() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.now.HostKey
}

// WriteJSON replaces a private file. It writes then renames, so a crash never leaves half a file.
func WriteJSON(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// derive uses the argon2id parameters recommended by RFC 9106 for memory-constrained machines.
func derive(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 4, 32)
}

func HashPassword(password string) string {
	salt := make([]byte, 16)
	rand.Read(salt) // never fails, see crypto/rand
	return "argon2id:" + hex.EncodeToString(salt) + ":" + hex.EncodeToString(derive(password, salt))
}

var hashForm = regexp.MustCompile(`^argon2id:[0-9a-f]{32}:[0-9a-f]{64}$`)

// IsHash is for a hash that comes from another computer.
func IsHash(text string) bool { return hashForm.MatchString(text) }

func VerifyPassword(password, stored string) bool {
	parts := strings.Split(stored, ":")
	if len(parts) != 3 || parts[0] != "argon2id" {
		return false
	}
	salt, err1 := hex.DecodeString(parts[1])
	want, err2 := hex.DecodeString(parts[2])
	if err1 != nil || err2 != nil || len(salt) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(derive(password, salt), want) == 1
}
