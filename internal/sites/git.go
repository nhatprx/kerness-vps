package sites

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"

	"vps-control/internal/project"
)

const (
	askWithin   = 30 * time.Second
	fetchWithin = 5 * time.Minute
	// maxCode is for each file that git writes, in blocks of 512 bytes. It keeps a repository from filling the disk.
	maxCode = 1 << 30 / 512
)

// githubKeys are the host keys of github.com, from https://api.github.com/meta.
const githubKeys = `github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl
github.com ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIbmlzdHAyNTYAAABBBEmKSENjQEezOmxkZMy7opKgwFB9nkt5YRrYMjNuG5N87uRgg6CLrbo5wAdT/y6v0mKV0U2w0WZ2YB/++Tpockg=
github.com ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABgQCj7ndNxQowgcQnjshcLrqPEiiphnt+VTTvDP6mHBL9j1aNUkY4Ue1gvwnGLVlOhGeYrnZaMgRK6+PKCUXaDbC7qtbW8gIkhL7aGCsOr/C56SJMy/BCZfxd1nWzAOxSDPgVsmerOBYfNqltV9/hWCqBywINIR+5dIg6JTJ72pcEpEjcYgXkE2YEFXV1JHnsKgbLWNlhScqb2UmyRkQyytRLtL+38TGxkxCflmO+5Z8CSSNY7GidjMIZ7Q4zMjA2n1nGrlTDkzwDCsw+wqFPGQA179cnfGWOWRVruj16z6XyvxvjJwbz0wQZ75XK5tKSb7FNyeIEs4TT4jk+S4dhPeAUC5y+bDYirYgM4GC7uEnztnZyaVWQ7B381AK4Qdrwt51ZqExKbQpTUNn+EjqoTwvqNj4kqx5QUCI0ThS/YkOxJCXmPUWZbhjpCg56i+2aB6CmK2JGhn57K5mj0MNdBXA4/WnwH6XoPWJzK5Nyu2zB3nAZp+S5hpQs+p1vN1/wsjk=
`

func address(c Config) string {
	if c.Private {
		return "ssh://git@github.com/" + c.Repository + ".git"
	}
	return "https://github.com/" + c.Repository + ".git"
}

// newKey makes a key pair for one repository, writes the secret half to file and returns the public one.
func newKey(file string) (string, error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		return "", err
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), os.WriteFile(file, pem.EncodeToMemory(block), 0o600)
}

// git runs on the VPS itself, so it only moves data: it never checks files out, and uses no settings or hooks.
func (m *Manager) git(ctx context.Context, c Config, args ...string) (string, error) {
	hosts := filepath.Join(m.dir, "known_hosts")
	if err := errors.Join(os.MkdirAll(m.dir, 0o700), os.WriteFile(hosts, []byte(githubKeys), 0o600)); err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "sh", append([]string{"-c", fmt.Sprintf(`ulimit -f %d && exec git "$@"`, maxCode), "git",
		"-c", "core.hooksPath=/dev/null", "-c", "core.bigFileThreshold=16m", "-c", "fetch.fsckObjects=true", "-c", "gc.auto=0"}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_PROTOCOL_FROM_USER=0",
		"GIT_ALLOW_PROTOCOL=" + strings.SplitN(m.address(c), ":", 2)[0],
		"GIT_SSH_COMMAND=ssh -F /dev/null -o BatchMode=yes -o ConnectTimeout=15 -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null" +
			" -o UserKnownHostsFile=" + quote(hosts) + " -o IdentitiesOnly=yes -o IdentityAgent=none -i " + quote(m.keyFile(c.Name)),
	}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		return "", explain(ctx, c, err, stderr.String())
	}
	return strings.TrimSpace(stdout.String()), nil
}

func explain(ctx context.Context, c Config, err error, output string) error {
	has := func(text string) bool { return strings.Contains(output, text) }
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errors.New("GitHub took too long to answer")
	case errors.Is(err, exec.ErrNotFound), has("git: not found"):
		return errors.New("Git is not installed on the VPS. Run deploy/deploy.sh again")
	case has("Permission denied"), c.Private && has("Repository not found"):
		return project.InputError("GitHub does not let the VPS read " + c.Repository + ". Add the deploy key to this repository at GitHub, and check the name")
	case has("Host key verification failed"):
		return errors.New("The server that answered is not the real GitHub, or GitHub has new keys and the dashboard needs an update")
	case has("could not read Username"), has("not found"):
		return project.InputError("GitHub has no public repository " + c.Repository + `. If it is private, choose "Private"`)
	case has("Could not resolve host"), has("Failed to connect"), has("Connection timed out"):
		return errors.New("Could not reach GitHub")
	case has("File too large"), has("file size limit"):
		return errors.New("The repository is too large. At most 1 GB is possible")
	}
	lines := strings.Split(strings.TrimSpace(output), "\n")
	return fmt.Errorf("Git: %.300s", printable(lines[len(lines)-1]))
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
}

var validCommit = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// head returns the newest commit of the branch. This costs GitHub and the VPS next to nothing.
func (m *Manager) head(ctx context.Context, c Config) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, askWithin)
	defer cancel()
	ref := "refs/heads/" + c.Branch
	out, err := m.git(ctx, c, "ls-remote", "--", m.address(c), ref)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(out) {
		if commit, name, _ := strings.Cut(strings.TrimSpace(line), "\t"); name == ref && validCommit.MatchString(commit) {
			return commit, nil
		}
	}
	return "", project.InputError("The repository " + c.Repository + " has no branch " + c.Branch)
}

type code struct {
	commit, message string
	tar             *os.File // already deleted, so it is gone when it is closed
}

// fetch gets the newest commit as a tar file: all of it for a build, or only the folder to publish without one.
func (m *Manager) fetch(ctx context.Context, s site) (code, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchWithin)
	defer cancel()
	c := s.Config
	folder, err := os.MkdirTemp(m.private(c.Name), "code-")
	if err != nil {
		return code{}, err
	}
	defer os.RemoveAll(folder)
	in := func(args ...string) (string, error) {
		return m.git(ctx, c, append([]string{"--git-dir=" + folder}, args...)...)
	}
	if _, err := in("init", "--quiet", "--bare", "--template="); err != nil {
		return code{}, err
	}
	// The files as they are in the repository, whatever its .gitattributes says about archives.
	if err := errors.Join(os.MkdirAll(filepath.Join(folder, "info"), 0o700), os.WriteFile(filepath.Join(folder, "info", "attributes"), []byte("* -export-ignore -export-subst\n"), 0o600)); err != nil {
		return code{}, err
	}
	if _, err := in("fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules", "--", m.address(c), "refs/heads/"+c.Branch); err != nil {
		return code{}, err
	}
	about, err := in("log", "-1", "--format=%H %s", "FETCH_HEAD")
	if err != nil {
		return code{}, err
	}
	commit, message, _ := strings.Cut(about, " ")
	if !validCommit.MatchString(commit) {
		return code{}, errors.New("Git did not say which commit this is")
	}
	tree := commit
	if s.Command == "" && s.Output != "." {
		tree += ":" + s.Output
		if kind, err := in("cat-file", "-t", tree); err != nil || kind != "tree" {
			return code{}, fmt.Errorf("The repository has no folder %s", s.Output)
		}
	}
	file := filepath.Join(folder, "code.tar")
	if _, err := in("archive", "--format=tar", "--output="+file, tree); err != nil {
		return code{}, err
	}
	tar, err := os.Open(file)
	return code{commit, printable(fmt.Sprintf("%.200s", message)), tar}, err
}
