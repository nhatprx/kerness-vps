package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Folder is where the agent and the programs of the administrator leave things for each other: the folder of the installed
// agent on Windows, and one of its own on Linux. This is the side of the agent. The other one is internal/hostkey.
//
// On Windows the agent can make no file there, so that a program with all rights that opens one is never led to another file
// by an agent that was taken over. The installer makes OwnerFiles, and internal/hostkey the other two for each order.
type Folder string

const spareFile = OwnerFile + ".new" // the same Owner. It is written first, so one of the two is always whole

// OwnerFiles are those that the agent has to be able to read and write all the time.
func OwnerFiles() []string { return []string{OwnerFile, spareFile} }

const (
	mostOwnerBytes = 16 << 10
	// block is what a disk writes in one go. What is written is filled up with spaces to blocks, and a file never gets
	// shorter, so there is no moment with a new beginning and an old end.
	block = 4 << 10
)

// SaveOwner leaves the old one or the new one when the power goes, see Repair.
func (f Folder) SaveOwner(o Owner) error {
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	if err := f.write(spareFile, raw, os.O_CREATE); err != nil {
		return err
	}
	return f.write(OwnerFile, raw, os.O_CREATE)
}

// Repair is for the start of the agent. It finishes what a power cut has cut off.
func (f Folder) Repair() error {
	if raw, err := f.read(OwnerFile, mostOwnerBytes); err != nil || json.Valid(raw) {
		return err
	}
	raw, err := f.read(spareFile, mostOwnerBytes)
	if err != nil || !json.Valid(raw) { // nothing was ever written
		return err
	}
	return f.write(OwnerFile, bytes.TrimSpace(raw), 0)
}

// Owner is empty when the VPS has told nothing yet.
func (f Folder) Owner() (o Owner) {
	raw, err := f.read(OwnerFile, mostOwnerBytes)
	if err != nil || json.Unmarshal(raw, &o) != nil {
		return Owner{}
	}
	return o
}

// SpareKey is the public key that somebody has saved a spare one of, or "".
func (f Folder) SpareKey() string {
	raw, err := f.read(SpareFile, block)
	if err != nil {
		return ""
	}
	return string(raw)
}

// Order returns nil when there is none. It stays in its file, see RemoveOrder. at is when it was written.
func (f Folder) Order() (o *Order, at time.Time, err error) {
	info, err := os.Lstat(f.path(OrderFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, at, nil
	}
	if err != nil {
		return nil, at, err
	}
	raw, err := f.read(OrderFile, MaxOrderBytes)
	if err != nil || raw == nil {
		return nil, at, err
	}
	if o = new(Order); json.Unmarshal(raw, o) != nil {
		return nil, at, fmt.Errorf("%s is damaged", OrderFile) // nothing of what is in it
	}
	return o, info.ModTime(), nil
}

// RemoveOrder is for right before an order is sent, so that it can not come again.
func (f Folder) RemoveOrder() error { return os.Remove(f.path(OrderFile)) }

// PutAnswer writes into the file that is there. Without it nobody waits for the answer any more.
func (f Folder) PutAnswer(d OrderDone) error {
	raw, err := json.Marshal(d)
	if err == nil {
		err = f.write(AnswerFile, raw, 0)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (f Folder) path(name string) string { return filepath.Join(string(f), name) }

func (f Folder) read(name string, most int64) ([]byte, error) {
	info, err := os.Lstat(f.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > most {
		return nil, fmt.Errorf("%s is not a file that belongs here", name)
	}
	file, err := os.Open(f.path(name))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, most))
}

// write puts raw into the file that is there. With os.O_CREATE it makes one, where the system lets it.
func (f Folder) write(name string, raw []byte, create int) error {
	if info, err := os.Lstat(f.path(name)); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file that belongs here", name)
	}
	file, err := os.OpenFile(f.path(name), os.O_WRONLY|create, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if len(raw) > mostOwnerBytes || info.Size() > mostOwnerBytes {
		return fmt.Errorf("%s would be too long", name)
	}
	size := max((len(raw)+block-1)/block*block, int(info.Size()))
	_, err = file.WriteAt(append(raw, bytes.Repeat([]byte(" "), size-len(raw))...), 0)
	return errors.Join(err, file.Sync(), file.Close())
}
