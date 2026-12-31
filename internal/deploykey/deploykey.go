// Package deploykey reads the repositories of apps and sites at GitHub: private ones with a key of their own, which people
// add there as a read-only deploy key, or with a token of internal/github, and public ones without.
package deploykey

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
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
	ErrBadRepository = errors.New("This is not the name of a repository. It looks like owner/name, as in its address at GitHub")
	ErrDenied        = errors.New("GitHub does not let the VPS read this repository yet. Add the deploy key that the dashboard shows to it at GitHub, and check the name of the repository. Then try again")
	ErrNotPublic     = errors.New(`GitHub has no public repository with this name. If it is private, choose "Private"`)
	ErrRefused       = errors.New("GitHub does not let the VPS read this repository any more. Choose it again for the GitHub App of the VPS, then try again")
	ErrNotGitHub     = errors.New("The server that answered did not prove that it is GitHub, so nothing was downloaded. If this goes on, the dashboard needs an update")
	ErrUnreachable   = errors.New("The VPS cannot reach GitHub. Check its internet connection, then try again")
	ErrTooLarge      = errors.New("The repository is too large. At most 1 GB is possible")
)

// maxFile is for each file that git writes, in blocks of 512 bytes. It keeps a repository from filling the disk.
// Tests make it smaller.
var maxFile = 1 << 30 / 512

// maxAnswer is what git may say. It is a line or two, but the first line of a commit can be as long as its author likes.
const maxAnswer = 1 << 20

// The name of an account that a company manages has an underscore.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// Check accepts names that are safe in an address and on a command line.
func Check(name string) error {
	_, repo, _ := strings.Cut(name, "/")
	if !validName.MatchString(name) || strings.Trim(repo, ".") == "" || strings.HasSuffix(repo, ".git") {
		return ErrBadRepository
	}
	return nil
}

// Key is a key pair for one repository: GitHub accepts it nowhere else. The secret half is only in its file.
type Key struct {
	File   string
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

// Repository is where git reads from. Private and Public make one from a name that Check accepts.
type Repository struct {
	Address string // git may use no other protocol than the one of this address
	KeyFile string // "" for a public one
	MaxMB   int    // for each file that git writes, 0 for the usual limit
	token   string // instead of a key, see Installed
}

func Private(name, keyFile string) Repository {
	return Repository{Address: "ssh://git@github.com/" + name + ".git", KeyFile: keyFile}
}

func Public(name string) Repository {
	return Repository{Address: "https://github.com/" + name + ".git"}
}

// Installed is a repository that a GitHub App may read, with a token that ends soon. web is the address of GitHub.
func Installed(web, name, token string) Repository {
	return Repository{Address: web + "/" + name + ".git", token: token}
}

// Refs returns the commits of the branches or tags that fit a pattern, by their full names. It costs next to nothing.
func (r Repository) Refs(ctx context.Context, pattern string) (map[string]string, error) {
	out, err := r.Git(ctx, "ls-remote", "--refs", "--", r.Address, pattern)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for line := range strings.Lines(out) {
		if commit, name, _ := strings.Cut(strings.TrimSpace(line), "\t"); validCommit.MatchString(commit) {
			refs[name] = commit
		}
	}
	return refs, nil
}

var validCommit = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// Fetch gets one branch or tag as FETCH_HEAD into folder, which it makes. Nothing is checked out: git archive gets the
// files out, as they are in the repository, whatever its .gitattributes says about archives.
func (r Repository) Fetch(ctx context.Context, folder, ref string) error {
	if _, err := r.Git(ctx, "--git-dir="+folder, "init", "--quiet", "--bare", "--template="); err != nil {
		return err
	}
	info := filepath.Join(folder, "info")
	if err := errors.Join(os.MkdirAll(info, 0o700), os.WriteFile(filepath.Join(info, "attributes"), []byte("* -export-ignore -export-subst\n"), 0o600)); err != nil {
		return err
	}
	_, err := r.Git(ctx, "--git-dir="+folder, "fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules", "--", r.Address, ref)
	return err
}

// Git runs on the VPS itself, so it must only move data. It reads no settings of the user or the system, and runs no hooks.
func (r Repository) Git(ctx context.Context, args ...string) (string, error) {
	protocol, _, _ := strings.Cut(r.Address, ":")
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_PROTOCOL_FROM_USER=0", "GIT_ALLOW_PROTOCOL=" + protocol,
	}
	if r.KeyFile != "" {
		hosts := r.KeyFile + ".hosts"
		if err := writeHosts(hosts); err != nil {
			return "", err
		}
		env = append(env, "GIT_SSH_COMMAND=ssh -F /dev/null -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3"+
			" -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile="+quote(`"`+hosts+`"`)+
			" -o IdentitiesOnly=yes -o IdentityAgent=none -i "+quote(r.KeyFile))
	}
	if r.token != "" {
		env = append(env, r.withToken()...)
	}
	most := maxFile
	if r.MaxMB > 0 {
		most = min(most, r.MaxMB<<20/512)
	}
	var stdout, stderr answer
	// The first part is as in system.Ordinary: a large repository must end before the dashboard when there is no memory left.
	cmd := exec.CommandContext(ctx, "sh", append([]string{"-c", fmt.Sprintf(`{ echo 0 >/proc/self/oom_score_adj; } 2>/dev/null; ulimit -f %d && exec git "$@"`, most), "git",
		"-c", "core.hooksPath=/dev/null", "-c", "core.bigFileThreshold=16m", "-c", "fetch.fsckObjects=true", "-c", "gc.auto=0",
		"-c", "http.lowSpeedLimit=1000", "-c", "http.lowSpeedTime=60"}, args...)...)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, &stdout, &stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		return "", r.explain(ctx, err, stderr.String())
	}
	return strings.TrimSpace(stdout.String()), nil
}

// answer forgets what is too much.
type answer struct{ text bytes.Buffer }

func (a *answer) Write(p []byte) (int, error) {
	a.text.Write(p[:min(len(p), maxAnswer-a.text.Len())])
	return len(p), nil
}

func (a *answer) String() string { return a.text.String() }

// withToken hands git the token as a setting in its environment. In an address or an argument it would get into the list
// of processes, into errors and into the files of git. It is for this server only, and git follows it nowhere else.
func (r Repository) withToken() []string {
	protocol, rest, _ := strings.Cut(r.Address, "://")
	host, _, _ := strings.Cut(rest, "/")
	login := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + r.token))
	return []string{"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=http." + protocol + "://" + host + "/.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic " + login,
		"GIT_CONFIG_KEY_1=http.followRedirects", "GIT_CONFIG_VALUE_1=false"}
}

// writeHosts replaces the file as a whole: ssh may be reading it for another call.
func writeHosts(file string) error {
	want := hostKeys + "\n"
	if now, err := os.ReadFile(file); err == nil && string(now) == want {
		return nil
	}
	temporary, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+".new-") // only for this user
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	_, err = temporary.WriteString(want)
	if err := errors.Join(err, temporary.Close()); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), file)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (r Repository) explain(ctx context.Context, err error, output string) error {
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
		return errors.New("GitHub took too long to answer. Try again later")
	case ctx.Err() != nil:
		return ctx.Err()
	case has("git: not found", "git: command not found"):
		return errors.New("Git is not installed on the VPS. Update the dashboard, which also installs what it needs")
	case has("Host key verification failed", "certificate verification failed", "SSL certificate problem"):
		return ErrNotGitHub
	case has("Could not resolve", "Failed to connect", "Connection timed out", "Connection refused", "Connection reset", "Connection closed",
		"Network is unreachable", "No route to host", "not responding", "Operation too slow"):
		return ErrUnreachable
	// The system stops git with signal 25 (SIGXFSZ) at the limit. When that hits a helper of git, only git tells about it.
	case has("File too large", "file size limit", "died of signal 25"), strings.Contains(err.Error(), "file size limit"):
		return ErrTooLarge
	case r.KeyFile != "" && has("Permission denied", "Repository not found"):
		return ErrDenied
	case r.token != "" && has("could not read Username", "Authentication failed", "not found", "returned error: 403"):
		return ErrRefused
	case r.KeyFile == "" && has("could not read Username", "not found"):
		return ErrNotPublic
	}
	first, _, _ := strings.Cut(strings.TrimSpace(output), "\n") // the rest is advice
	if first == "" {
		first = err.Error()
	}
	return fmt.Errorf("Git: %.300s", Printable(first))
}

// Printable takes out what could confuse a page or a log. Texts from a repository can hold anything.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
}
