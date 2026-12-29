// Package deploykey reads one private repository at GitHub with a key of its own, which the owner adds there as a
// read-only deploy key.
package deploykey

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

// hostKeys are the keys of github.com, from https://api.github.com/meta. A variable, so that a test build can name the
// keys of its own server with -ldflags -X.
var hostKeys = `github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl
github.com ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBEmKSENjQEezOmxkZMy7opKgwFB9nkt5YRrYMjNuG5N87uRgg6CLrbo5wAdT/y6v0mKV0U2w0WZ2YB/++Tpockg=
github.com ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQCj7ndNxQowgcQnjshcLrqPEiiphnt+VTTvDP6mHBL9j1aNUkY4Ue1gvwnGLVlOhGeYrnZaMgRK6+PKCUXaDbC7qtbW8gIkhL7aGCsOr/C56SJMy/BCZfxd1nWzAOxSDPgVsmerOBYfNqltV9/hWCqBywINIR+5dIg6JTJ72pcEpEjcYgXkE2YEFXV1JHnsKgbLWNlhScqb2UmyRkQyytRLtL+38TGxkxCflmO+5Z8CSSNY7GidjMIZ7Q4zMjA2n1nGrlTDkzwDCsw+wqFPGQA179cnfGWOWRVruj16z6XyvxvjJwbz0wQZ75XK5tKSb7FNyeIEs4TT4jk+S4dhPeAUC5y+bDYirYgM4GC7uEnztnZyaVWQ7B381AK4Qdrwt51ZqExKbQpTUNn+EjqoTwvqNj4kqx5QUCI0ThS/YkOxJCXmPUWZbhjpCg56i+2aB6CmK2JGhn57K5mj0MNdBXA4/WnwH6XoPWJzK5Nyu2zB3nAZp+S5hpQs+p1vN1/wsjk=`

var (
	ErrBadRepository = errors.New("This is not the name of a repository. It looks like owner/name")
	ErrDenied        = errors.New("GitHub does not let this VPS read the repository yet. Check that the key shown here is added to it as a deploy key, and that the name of the repository is right. Then try again")
	ErrNotGitHub     = errors.New("The server that answered did not prove that it is GitHub, so nothing was downloaded. If this goes on, the dashboard needs an update")
	ErrUnreachable   = errors.New("The VPS cannot reach GitHub. Check its internet connection, then try again")
)

var repository = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}$`)

// Check accepts names that are safe in an address and on a command line.
func Check(name string) error {
	_, repo, _ := strings.Cut(name, "/")
	if !repository.MatchString(name) || repo == "." || repo == ".." || strings.HasSuffix(repo, ".git") {
		return ErrBadRepository
	}
	return nil
}

func Address(repository string) string { return "ssh://git@github.com/" + repository + ".git" }

// Key is a key pair. The secret half is only in its file.
type Key struct {
	file   string
	Public string // as GitHub wants it
}

// Open reads the key in file, and makes it the first time.
func Open(file string) (Key, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		raw, err = create(file)
	}
	if err != nil {
		return Key{}, err
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return Key{}, errors.New("The deploy key in " + file + " is damaged")
	}
	return Key{file, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))}, nil
}

func create(file string) ([]byte, error) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		return nil, err
	}
	raw := pem.EncodeToMemory(block)
	temporary := file + ".new"
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(temporary, raw, 0o600)); err != nil {
		return nil, err
	}
	return raw, os.Rename(temporary, file)
}

// Git runs git with this key. It reads no settings of the user or the system, and talks to nobody but GitHub.
func (k Key) Git(ctx context.Context, args ...string) (string, error) {
	hosts := k.file + ".hosts"
	if err := os.WriteFile(hosts, []byte(hostKeys+"\n"), 0o600); err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "fetch.fsckObjects=true", "-c", "gc.auto=0"}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=ssh",
		"GIT_SSH_COMMAND=ssh -F /dev/null -o BatchMode=yes -o ConnectTimeout=20 -o ServerAliveInterval=15 -o ServerAliveCountMax=3" +
			" -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile=" + quote(`"`+hosts+`"`) +
			" -o IdentitiesOnly=yes -o IdentityAgent=none -i " + quote(k.file),
	}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		return "", explain(ctx, err, stderr.String())
	}
	return stdout.String(), nil
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func explain(ctx context.Context, err error, output string) error {
	has := func(texts ...string) bool {
		for _, text := range texts {
			if strings.Contains(output, text) {
				return true
			}
		}
		return false
	}
	switch {
	case ctx.Err() != nil:
		return errors.New("GitHub took too long to answer. Try again later")
	case errors.Is(err, exec.ErrNotFound):
		return errors.New("Git is not installed on the VPS. Update the dashboard, which also installs what it needs")
	case has("Host key verification failed"):
		return ErrNotGitHub
	case has("Permission denied", "Repository not found"):
		return ErrDenied
	case has("Could not resolve", "Connection timed out", "Connection refused", "Connection reset", "Connection closed", "Network is unreachable", "No route to host", "not responding"):
		return ErrUnreachable
	}
	first, _, _ := strings.Cut(strings.TrimSpace(output), "\n") // the rest is advice
	return fmt.Errorf("Git: %.300s", strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, first))
}
