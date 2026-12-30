package hostkey

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// audience is who may use a file that this package makes. Administrators always may, and nobody who is not named here.
type audience int

const (
	forAdministrators audience = iota
	agentTakes                 // the agent reads and deletes it
	agentWrites                // the agent reads and writes it
	forPerson                  // also the person who runs this program, without administrator rights
)

// replace leaves the old file or the new one, also when the power goes. It writes into no file that is there already, because
// that keeps its owner and its rights.
func (s Store) replace(path string, content []byte, who audience) error {
	if err := remove(path + newFile); err != nil {
		return err
	}
	if err := s.write(path+newFile, content, who); err != nil {
		return err
	}
	if err := patiently(func() error { return os.Rename(path+newFile, path) }); err != nil {
		return errors.Join(err, remove(path+newFile))
	}
	return syncFolder(filepath.Dir(path))
}

// write makes a new file, and has it on the disk before it returns. It leaves no half of one.
func (s Store) write(path string, content []byte, who audience) error {
	file, err := s.create(path, who)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err := errors.Join(err, file.Sync(), file.Close(), syncFolder(filepath.Dir(path))); err != nil {
		return errors.Join(err, remove(path))
	}
	return nil
}

// readSmall reads a plain file, and follows no link to it. Others may write in some of these folders, and a device or a pipe
// could keep an administrator waiting for ever.
func readSmall(path string, most int64) ([]byte, error) {
	var file *os.File
	err := patiently(func() (err error) { file, err = openPlain(path); return err })
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, notPlain(path)
	}
	raw, err := io.ReadAll(io.LimitReader(file, most+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > most {
		return nil, fmt.Errorf("%s is too large", path)
	}
	return raw, nil
}

func notPlain(path string) error { return fmt.Errorf("%s is not a plain file", path) }

func remove(path string) error {
	err := patiently(func() error { return os.Remove(path) })
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// patiently tries again on Windows, where a file cannot be renamed or deleted while somebody else reads it, such as a
// virus scanner.
func patiently(work func() error) (err error) {
	for range 20 {
		if err = work(); err == nil || runtime.GOOS != "windows" || !isInUse(err) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

var errLocked = errors.New("Another window of VPS Control is doing this right now. Wait until it is done, then try again")

var lockWithin = 5 * time.Second // a test can change it

// lock keeps other programs out until unlock is called or this program ends. A check of a password takes a moment, so it waits
// a little for one.
func (s Store) lock(name string) (unlock func(), err error) {
	if err := makeFolder(s.Folder); err != nil {
		return nil, err
	}
	for end := time.Now().Add(lockWithin); ; time.Sleep(50 * time.Millisecond) {
		if unlock, err = tryLock(s.own(name)); !errors.Is(err, errLocked) || time.Now().After(end) {
			return unlock, err
		}
	}
}
