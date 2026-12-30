//go:build unix

package hostkey

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"vps-control/internal/config"
	"vps-control/internal/host"
)

func isPrivateTo(t *testing.T, path string, uid int) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Error(err)
		return
	}
	if info.Mode() != 0o600 || ownerOf(info) != uid {
		t.Errorf("%s: %v of %d", path, info.Mode(), ownerOf(info))
	}
}

func onlyAdministrators(t *testing.T, path string) { t.Helper(); isPrivateTo(t, path, os.Geteuid()) }
func onlyMe(t *testing.T, path string)             { t.Helper(); isPrivateTo(t, path, os.Geteuid()) }

func onlyAgent(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Error(err)
		return
	}
	isPrivateTo(t, path, ownerOf(info))
}

// special are places with a file that could keep a program waiting for ever, or that leads elsewhere.
func special(t *testing.T, _ string) []string {
	pipe := t.TempDir()
	check(t, syscall.Mkfifo(filepath.Join(pipe, SpareName), 0o600))
	device := t.TempDir()
	check(t, os.Symlink("/dev/zero", filepath.Join(device, SpareName)))
	return []string{pipe, device}
}

func TestFolderOfOthers(t *testing.T) {
	s := newStore(t)
	check(t, os.Mkdir(s.Folder, 0o700))
	check(t, os.Chmod(s.Folder, 0o777))
	if _, err := s.Make(); err == nil {
		t.Error("a key in a folder that everybody can change")
	}
	check(t, os.Chmod(s.Folder, 0o700))
	link := filepath.Join(t.TempDir(), "link")
	check(t, os.Symlink(s.Folder, link))
	if _, err := (Store{Folder: link, Agent: s.Agent}).Make(); err == nil {
		t.Error("a key behind a link")
	}
	if os.Geteuid() == 0 {
		check(t, os.Chown(s.Folder, 1234, 1234))
		if _, err := s.Make(); err == nil {
			t.Error("a key in the folder of somebody else")
		}
	}
}

func TestPipeDoesNotWait(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	check(t, syscall.Mkfifo(pipe, 0o600))
	done := make(chan error, 1)
	go func() { _, err := readSmall(pipe, maxBytes); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("read a pipe")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waits for somebody who writes into the pipe")
	}
}

// The agent has an account of its own, and only this one may read an order.
func TestFilesBelongToAgent(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	s, _ := ready(t)
	check(t, os.Chown(s.Agent, 1234, 1234))
	agent(t, s, func(o host.Order) { // which looks at the order, see onlyAgent
		isPrivateTo(t, s.ofAgent(host.AnswerFile), 1234)
		s.say(t, answerTo(o, ""))
	})
	check(t, s.Order(t.Context(), host.OrderPassword, "hash"))
}

// The folder of the agent can belong to root. Then the key of the agent says who it is.
func TestFilesBelongToOwnerOfKey(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	s := newStore(t)
	check(t, config.WriteJSON(s.ofAgent("agent.conf"), ""))
	check(t, os.Chown(s.ofAgent("agent.conf"), 1235, 1235))
	check(t, s.place(host.Order{}))
	isPrivateTo(t, s.ofAgent(host.OrderFile), 1235)
}

// The agent could put a link there, and must not get anything by it.
func TestLinkOfAgent(t *testing.T) {
	s, _ := ready(t)
	secret := filepath.Join(t.TempDir(), "secret")
	check(t, os.WriteFile(secret, []byte(`{"passwordHash":"x"}`), 0o600))
	check(t, os.Symlink(secret, s.ofAgent(host.OrderFile+newFile)))
	check(t, s.place(host.Order{}))
	if !strings.Contains(read(t, secret), "passwordHash") {
		t.Error("written through a link")
	}
	check(t, os.Remove(s.ofAgent(host.OwnerFile)))
	check(t, os.Symlink(secret, s.ofAgent(host.OwnerFile)))
	if _, err := s.Owner(); err == nil {
		t.Error("read through a link")
	}
}
