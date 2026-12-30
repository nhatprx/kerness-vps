package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vps-control/internal/unixtest"
)

func TestPasswordHash(t *testing.T) {
	const password = "correct horse battery"
	hash := HashPassword(password)
	if strings.Contains(hash, password) {
		t.Error("hash contains the password")
	}
	if !VerifyPassword(password, hash) {
		t.Error("the right password was refused")
	}
	if VerifyPassword(password+"x", hash) {
		t.Error("a wrong password was accepted")
	}
	if HashPassword(password) == hash {
		t.Error("two hashes of one password are equal: the salt is not random")
	}
}

func TestVerifyRejectsMalformedHash(t *testing.T) {
	for _, stored := range []string{"", "argon2id", "argon2id::", "argon2id:zz:00", "argon2id:00:zz", "scrypt:00:00", "argon2id:00:", "argon2id:00:00:00"} {
		if VerifyPassword("", stored) {
			t.Errorf("accepted an empty password for %q", stored)
		}
	}
}

func TestSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(dir); err == nil {
		t.Error("Load succeeded without a file")
	}
	// Saving must also tighten a file that was readable by everyone.
	file := filepath.Join(dir, "config.json")
	if err := os.WriteFile(file, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Error("Load accepted a config without a password")
	}
	want := Config{PasswordHash: "argon2id:00:00"}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(dir); err != nil || got != want {
		t.Errorf("Load = %+v, %v; want %+v", got, err, want)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if !unixtest.HasMode(info, 0o600) {
		t.Errorf("mode = %v, want 600", info.Mode())
	}
}

func TestKeeper(t *testing.T) {
	dir := t.TempDir()
	k := Keep(dir, Config{PasswordHash: "one"})
	if err := k.SetHostKey("key"); err != nil {
		t.Fatal(err)
	}
	if err := k.SetPasswordHash("two"); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(dir); err != nil || got != (Config{PasswordHash: "two", HostKey: "key"}) || k.HostKey() != "key" {
		t.Errorf("%+v, %v", got, err)
	}
	if !IsHash(HashPassword("a password")) || IsHash("argon2id::") || IsHash(HashPassword("x")+"\n") {
		t.Error("IsHash")
	}
}
