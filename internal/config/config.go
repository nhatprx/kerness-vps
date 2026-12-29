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
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	MinPasswordLength = 10
	MaxPasswordLength = 200
)

type Config struct {
	PasswordHash string `json:"passwordHash"`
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
