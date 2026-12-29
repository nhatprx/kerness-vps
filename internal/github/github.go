// Package github reads one repository at GitHub with git: a public one as anybody, a private one with a deploy key.
// Such a key is made on the VPS, opens a single repository, and only for reading.
package github

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

// hostKeys are the host keys of github.com, from https://api.github.com/meta.
const hostKeys = `github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl
github.com ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBEmKSENjQEezOmxkZMy7opKgwFB9nkt5YRrYMjNuG5N87uRgg6CLrbo5wAdT/y6v0mKV0U2w0WZ2YB/++Tpockg=
github.com ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQCj7ndNxQowgcQnjshcLrqPEiiphnt+VTTvDP6mHBL9j1aNUkY4Ue1gvwnGLVlOhGeYrnZaMgRK6+PKCUXaDbC7qtbW8gIkhL7aGCsOr/C56SJMy/BCZfxd1nWzAOxSDPgVsmerOBYfNqltV9/hWCqBywINIR+5dIg6JTJ72pcEpEjcYgXkE2YEFXV1JHnsKgbLWNlhScqb2UmyRkQyytRLtL+38TGxkxCflmO+5Z8CSSNY7GidjMIZ7Q4zMjA2n1nGrlTDkzwDCsw+wqFPGQA179cnfGWOWRVruj16z6XyvxvjJwbz0wQZ75XK5tKSb7FNyeIEs4TT4jk+S4dhPeAUC5y+bDYirYgM4GC7uEnztnZyaVWQ7B381AK4Qdrwt51ZqExKbQpTUNn+EjqoTwvqNj4kqx5QUCI0ThS/YkOxJCXmPUWZbhjpCg56i+2aB6CmK2JGhn57K5mj0MNdBXA4/WnwH6XoPWJzK5Nyu2zB3nAZp+S5hpQs+p1vN1/wsjk=
`

// ErrNoAccess means that the repository is private or not there. GitHub does not tell which.
var ErrNoAccess = errors.New("GitHub does not let the VPS read the repository")

// NewKey makes a deploy key in file and returns the public half, which the owner adds at GitHub.
func NewKey(file string) (public string, err error) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		return "", err
	}
	if err := errors.Join(os.WriteFile(file+".new", pem.EncodeToMemory(block), 0o600), os.Rename(file+".new", file)); err != nil {
		return "", err
	}
	return PublicKey(file)
}

// PublicKey returns "" when there is no key.
func PublicKey(file string) (string, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	key, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return "", errors.New("The key for GitHub is damaged. Delete it and create a new one")
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key.PublicKey()))), nil
}

// Read writes one file of the newest commit at ref to out. maxBytes limits what the repository can put on the disk.
func Read(ctx context.Context, repository, keyFile, ref, file string, maxBytes int64, out io.Writer) error {
	folder, err := os.MkdirTemp("", "vps-control-git-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(folder)
	address, protocol := "https://github.com/"+repository+".git", "https"
	command := "ssh -F /dev/null -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3" +
		" -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o IdentitiesOnly=yes -o IdentityAgent=none"
	if _, err := os.Stat(keyFile); err == nil {
		address, protocol = "ssh://git@github.com/"+repository+".git", "ssh"
		hosts := filepath.Join(folder, "known_hosts")
		if err := os.WriteFile(hosts, []byte(hostKeys), 0o600); err != nil {
			return err
		}
		command += " -o UserKnownHostsFile=" + quote(hosts) + " -i " + quote(keyFile)
	}
	git := func(out io.Writer, args ...string) error {
		var stderr bytes.Buffer
		limit := fmt.Sprintf(`ulimit -f %d && exec git "$@"`, maxBytes/512+1) // for each file that git writes
		cmd := exec.CommandContext(ctx, "sh", append([]string{"-c", limit, "git", "--git-dir=" + filepath.Join(folder, "code"),
			"-c", "core.hooksPath=/dev/null", "-c", "core.bigFileThreshold=16m", "-c", "gc.auto=0",
			"-c", "http.lowSpeedLimit=1000", "-c", "http.lowSpeedTime=60"}, args...)...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=" + protocol, "GIT_SSH_COMMAND=" + command,
		}
		cmd.Stdout, cmd.Stderr, cmd.WaitDelay = out, &stderr, 2*time.Second
		if err := cmd.Run(); err != nil {
			return explain(ctx, err, stderr.String())
		}
		return nil
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--bare", "--template="},
		{"fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules", "--", address, ref},
	} {
		if err := git(nil, args...); err != nil {
			return err
		}
	}
	return git(out, "cat-file", "blob", "FETCH_HEAD:"+file)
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
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errors.New("GitHub took too long to answer")
	case has("git: not found"), has("ssh: not found"):
		return errors.New("Git is not installed on the VPS. Run deploy/deploy.sh again")
	case has("Host key verification failed"):
		return errors.New("The server that answered is not the real GitHub, or GitHub has new keys")
	case has("Permission denied", "Repository not found", "could not read Username"):
		return ErrNoAccess
	case has("couldn't find remote ref"):
		return errors.New("There is no such version at GitHub")
	case has("Could not resolve host", "Failed to connect", "Connection timed out", "Connection refused", "Network is unreachable", "too slow"):
		return errors.New("Could not reach GitHub")
	case has("File too large", "file size limit"):
		return errors.New("The repository is larger than expected")
	}
	lines := strings.Split(strings.TrimSpace(output), "\n")
	reason := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, lines[len(lines)-1])
	return fmt.Errorf("Git: %.300s (%w)", reason, err)
}
