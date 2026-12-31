package deploykey

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"vps-control/internal/unixtest"
)

func TestCheck(t *testing.T) {
	for name, ok := range map[string]bool{
		"owner/my-site": true, "a/b.c_d-e": true, "lan_company/a": true,
		"": false, "my-site": false, "a/b/c": false, "-a/b": false, "a/..": false, "a/.": false, "a/...": false, "a/b.git": false,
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
	if info, err := os.Stat(file); err != nil || !unixtest.HasMode(info, 0o600) {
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

// server is an SSH server that knows no key. It returns its address and its line for known_hosts.
func server(t *testing.T) (address, host string) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
		return nil, errors.New("no")
	}}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _, _, _, _ = ssh.NewServerConn(conn, config) }()
		}
	}()
	return listener.Addr().String(), strings.TrimSpace(knownhosts.Line([]string{listener.Addr().String()}, signer.PublicKey()))
}

func TestRefusalsOfARealServer(t *testing.T) {
	unixtest.Needs(t, "ulimit, for git")
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("needs ssh")
	}
	key, err := Open(filepath.Join(t.TempDir(), "a folder", "key"))
	if err != nil {
		t.Fatal(err)
	}
	address, host := server(t)
	r := Repository{Address: "ssh://git@" + address + "/a/b.git", KeyFile: key.File}
	real := hostKeys
	t.Cleanup(func() { hostKeys = real })
	if _, err := r.Refs(t.Context(), "*"); err != ErrNotGitHub {
		t.Errorf("a server that is not GitHub: %v", err)
	}
	hostKeys = host
	if _, err := r.Refs(t.Context(), "*"); err != ErrDenied {
		t.Errorf("a key that the server does not know: %v", err)
	}
	_, hostKeys = server(t)
	hostKeys = strings.Fields(host)[0] + " " + strings.Join(strings.Fields(hostKeys)[1:], " ")
	if _, err := r.Refs(t.Context(), "*"); err != ErrNotGitHub {
		t.Errorf("a server with another key than expected: %v", err)
	}
}

func TestGitTalksOnlyOneProtocol(t *testing.T) {
	unixtest.Needs(t, "ulimit, for git")
	key, err := Open(filepath.Join(t.TempDir(), "key"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Repository{Private("a/b", key.File), Public("a/b")} {
		for _, address := range []string{"file://" + t.TempDir(), "http://github.invalid/a/b.git", "git://github.invalid/a/b.git", "ext::true"} {
			if _, err := r.Git(t.Context(), "ls-remote", "--", address); err == nil || !strings.Contains(err.Error(), "not allowed") {
				t.Errorf("%s for %s: %v", address, r.Address, err)
			}
		}
	}
}

func TestExplain(t *testing.T) {
	failed := errors.New("exit status 128")
	private, public, installed := Private("a/b", "key"), Public("a/b"), Installed("https://github.com", "a/b", "ghs_secret")
	for _, tc := range []struct {
		from   Repository
		output string
		want   error
	}{
		{private, "git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.", ErrDenied},
		{private, "ERROR: Repository not found.\nfatal: Could not read from remote repository.", ErrDenied},
		{private, "Host key verification failed.\nfatal: x", ErrNotGitHub},
		{private, "ssh: Could not resolve hostname github.com: x", ErrUnreachable},
		{public, "fatal: could not read Username for 'https://github.com': terminal prompts disabled", ErrNotPublic},
		{public, "remote: Repository not found.\nfatal: x", ErrNotPublic},
		{public, "fatal: unable to access 'https://github.com/a/b.git/': Could not resolve host: github.com", ErrUnreachable},
		{public, "fatal: unable to access 'https://github.com/a/b.git/': server certificate verification failed", ErrNotGitHub},
		{public, "fatal: write error: File too large", ErrTooLarge},
		{installed, "remote: Invalid username or token.\nfatal: Authentication failed for 'https://github.com/a/b.git/'", ErrRefused},
		{installed, "fatal: could not read Username for 'https://github.com': terminal prompts disabled", ErrRefused},
		{installed, "remote: Repository not found.\nfatal: repository 'https://github.com/a/b.git/' not found", ErrRefused},
		{installed, "fatal: unable to access 'https://github.com/a/b.git/': The requested URL returned error: 403", ErrRefused},
	} {
		if err := tc.from.explain(t.Context(), failed, tc.output); err != tc.want {
			t.Errorf("%q = %v", tc.output, err)
		}
	}
	if err := private.explain(t.Context(), failed, "fatal: \x1b[31mbad\nadvice\n"); err.Error() != "Git: fatal: [31mbad" {
		t.Errorf("%q", err)
	}
	late, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	if err := private.explain(late, failed, ""); !strings.Contains(err.Error(), "too long") {
		t.Error(err)
	}
}

func TestARepositoryThatIsTooLarge(t *testing.T) {
	unixtest.Needs(t, "a limit for the size of files")
	random := make([]byte, 3<<20)
	rand.Read(random)
	for name, content := range map[string][]byte{"while it is fetched": random, "only when it is unpacked": make([]byte, 3<<20)} {
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "file"), content, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "file"}, {"-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "-m", "x"}} {
			if out, err := exec.Command("git", append([]string{"-C", work}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v, %s", args, err, out)
			}
		}
		r, folder := Repository{Address: "file://" + work}, filepath.Join(t.TempDir(), "code")
		real := maxFile
		maxFile = 1 << 20 / 512
		err := r.Fetch(t.Context(), folder, "refs/heads/main")
		if err == nil {
			_, err = r.Git(t.Context(), "--git-dir="+folder, "archive", "--format=tar", "--output="+filepath.Join(folder, "code.tar"), "FETCH_HEAD")
		}
		maxFile = real
		if err != ErrTooLarge {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnswerHasAnEnd(t *testing.T) {
	var a answer
	for range 5 {
		if n, err := io.Copy(&a, strings.NewReader(strings.Repeat("x", maxAnswer/2))); n != maxAnswer/2 || err != nil {
			t.Fatal(n, err)
		}
	}
	if len(a.String()) != maxAnswer {
		t.Errorf("it keeps %d bytes", len(a.String()))
	}
}
