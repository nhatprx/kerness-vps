package deploykey

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	for name, ok := range map[string]bool{
		"Rokotix/agent-pool": true, "a/b.c_d-e": true,
		"": false, "agent-pool": false, "a/b/c": false, "-a/b": false, "a/..": false, "a/.": false, "a/b.git": false,
		"a/b c": false, "a/b\n": false, "a/$(id)": false, "a/'b": false, "--upload-pack=x/b": false, "https://github.com/a/b": false, "../b": false,
	} {
		if err := Check(name); (err == nil) != ok {
			t.Errorf("Check(%q) = %v", name, err)
		}
	}
}

func TestOpenKeepsTheKeyPrivate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "folder", "key")
	first, err := Open(file)
	if err != nil || !strings.HasPrefix(first.Public, "ssh-ed25519 ") {
		t.Fatalf("%q, %v", first.Public, err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
	if again, err := Open(file); err != nil || again != first {
		t.Errorf("a second key: %v, %v", again, err)
	}
	os.WriteFile(file, []byte("secret but broken"), 0o600)
	if _, err := Open(file); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("a damaged key: %v", err)
	}
}

func TestGitTalksOnlySSH(t *testing.T) {
	key, err := Open(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{t.TempDir(), "https://github.invalid/a/b.git", "ext::true"} {
		if _, err := key.Git(t.Context(), "ls-remote", "--", address); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestExplain(t *testing.T) {
	failed := errors.New("exit status 128")
	for output, want := range map[string]error{
		"git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.": ErrDenied,
		"ERROR: Repository not found.\nfatal: Could not read from remote repository.":                   ErrDenied,
		"Host key verification failed.\nfatal: x":                                                       ErrNotGitHub,
		"ssh: Could not resolve hostname github.com: x":                                                 ErrUnreachable,
	} {
		if err := explain(t.Context(), failed, output); err != want {
			t.Errorf("%q = %v", output, err)
		}
	}
	if err := explain(t.Context(), failed, "fatal: \x1b[31mbad\nadvice\n"); err.Error() != "Git: fatal: [31mbad" {
		t.Errorf("%q", err)
	}
	late, cancel := context.WithCancel(t.Context())
	cancel()
	if err := explain(late, failed, ""); !strings.Contains(err.Error(), "too long") {
		t.Error(err)
	}
}
