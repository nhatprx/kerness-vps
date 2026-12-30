//go:build unix

package hostkey

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Only root can read the file, so there is nothing more to seal it with.

func seal(text []byte) ([]byte, error)     { return append([]byte{}, text...), nil }
func unseal(sealed []byte) ([]byte, error) { return append([]byte{}, sealed...), nil }

func quiet() {}

func isLocal(string) bool { return true } // Spares names no network drives

func isInUse(error) bool { return false }

func makeFolder(path string) error {
	if err := os.Mkdir(path, 0o700); !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	uid := ownerOf(info)
	if !info.IsDir() || info.Mode().Perm()&0o022 != 0 || uid != 0 && uid != os.Geteuid() {
		return fmt.Errorf("Not only administrators can change the folder %s, so nothing in it is used", path)
	}
	return nil
}

func ownerOf(info fs.FileInfo) int { return int(info.Sys().(*syscall.Stat_t).Uid) }

// create makes a new file. In the folder of the agent, files belong to who owns the key of the agent.
func (s Store) create(path string, who audience) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil || who != agentTakes && who != agentWrites {
		return file, err
	}
	info, err := os.Lstat(filepath.Join(s.Agent, "agent.conf"))
	if err != nil {
		info, err = os.Lstat(s.Agent)
	}
	if err == nil && ownerOf(info) != os.Geteuid() {
		err = file.Chown(ownerOf(info), int(info.Sys().(*syscall.Stat_t).Gid))
	}
	if err != nil {
		return nil, errors.Join(err, file.Close(), remove(path))
	}
	return file, nil
}

func openPlain(path string) (*os.File, error) { // O_NONBLOCK is for pipes, which wait for a writer without it
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, notPlain(path)
	}
	return file, err
}

func syncFolder(path string) error {
	folder, err := os.Open(path)
	if err != nil {
		return err
	}
	err = folder.Sync()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) { // some drives cannot do this
		err = nil
	}
	return cmp.Or(err, folder.Close())
}

func tryLock(path string) (unlock func(), err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = errLocked
		}
		return nil, err
	}
	return func() { file.Close() }, nil
}
