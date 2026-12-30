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
	"strings"
	"time"
	"unicode"
)

// Folder is where the agent and the programs of the administrator leave things for each other, because only the agent has
// a connection to the VPS: next to the installed agent on Windows, and in /var/lib/vps-host-agent on Linux.
//
// It belongs to the administrator, and so do the names in it. An installer makes the files (see FileNames), empty, and
// lets the agent change what is in them, and nobody else read them. The agent can make, delete and rename nothing there.
// So a program with all rights that opens one of them can not be led to another file by an agent that was taken over.
// That is also why an order is not deleted but emptied, and why nothing here may put a new file in the place of an old one.
type Folder string

const (
	ownerFile  = "vps.json"     // an Owner, from the agent
	spareFile  = "vps.json.new" // the same. It is written first, so one of the two is always whole
	orderFile  = "order.json"   // an Order, from the administrator. The agent empties it as soon as it has read it
	answerFile = "answer.json"  // an OrderDone, from the agent
)

// FileNames are the files that have to be there, each with the right of the agent to read and write it.
func FileNames() []string { return []string{ownerFile, spareFile, orderFile, answerFile} }

const (
	maxFile = 16 << 10 // more than anything here needs
	// block is what a disk writes in one go. What is written is filled up with spaces to blocks, and a file never gets
	// shorter, so there is no moment with a new beginning and an old end.
	block = 4 << 10
)

var (
	// ErrNoOwner is for a VPS that has not told the agent anything yet, because it is from before version 1.0.1.
	ErrNoOwner = errors.New("The VPS has not said yet who owns it")
	// ErrNoFolder is for an agent from before version 1.0.1.
	ErrNoFolder = errors.New("The VPS Agent on this computer cannot take orders yet. Update the programs on this computer first")
)

// SaveOwner is for the agent. A power cut leaves the old one or the new one.
func (f Folder) SaveOwner(o Owner) error {
	if err := f.write(spareFile, o, os.O_CREATE); err != nil {
		return err
	}
	return f.write(ownerFile, o, os.O_CREATE)
}

// Owner is what the VPS said last. ErrNoOwner is the only error that means that it never said anything.
func (f Folder) Owner() (Owner, error) {
	var o, spare Owner
	isThere, err := f.read(ownerFile, &o)
	if err != nil || !isThere { // cut off while it was written. Then the other one was complete before
		if isSpare, e := f.read(spareFile, &spare); e == nil && isSpare {
			o, isThere, err = spare, true, nil
		}
	}
	if err != nil {
		return o, err
	}
	if !isThere {
		return o, ErrNoOwner
	}
	o.Version, o.Challenge, o.HostKey = oneLine(o.Version), oneLine(o.Challenge), oneLine(o.HostKey)
	if o.Update != nil {
		o.Update.Version, o.Update.From, o.Update.Error = oneLine(o.Update.Version), oneLine(o.Update.From), oneLine(o.Update.Error)
	}
	return o, nil
}

// PutOrder is for the administrator. An answer from before must not count for this one, so the ID has to be new.
func (f Folder) PutOrder(o Order) error {
	err := f.write(orderFile, o, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNoFolder
	}
	return err
}

// TakeOrder is for the agent. It returns nil when there is none. An order is only returned when it is out of the file, or it
// would come again and again. at is when it was written.
func (f Folder) TakeOrder() (o *Order, at time.Time, err error) {
	info, err := os.Lstat(f.path(orderFile))
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.Size() == 0 {
		return nil, at, nil
	}
	if err != nil {
		return nil, at, err
	}
	if !info.Mode().IsRegular() {
		return nil, at, fmt.Errorf("%s is not a file that belongs here", orderFile)
	}
	var got Order
	isThere, reading := f.read(orderFile, &got)
	if err := os.Truncate(f.path(orderFile), 0); err != nil {
		return nil, at, err
	}
	if reading != nil || !isThere {
		return nil, at, reading
	}
	return &got, info.ModTime(), nil
}

// PutAnswer is for the agent.
func (f Folder) PutAnswer(d OrderDone) error { return f.write(answerFile, d, os.O_CREATE) }

// Answer returns nil as long as there is no answer to the order with this ID.
func (f Folder) Answer(id string) (*OrderDone, error) {
	var d OrderDone
	if isThere, err := f.read(answerFile, &d); err != nil || !isThere || d.ID != id {
		return nil, err
	}
	d.Error = oneLine(d.Error)
	return &d, nil
}

func (f Folder) path(name string) string { return filepath.Join(string(f), name) }

// read leaves value as it is when the file is not there or empty.
func (f Folder) read(name string, value any) (isThere bool, err error) {
	info, err := os.Lstat(f.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return false, fmt.Errorf("%s is not a file that belongs here", name)
	}
	file, err := os.Open(f.path(name))
	if err != nil {
		return false, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxFile))
	if raw = bytes.TrimSpace(raw); err != nil || len(raw) == 0 {
		return false, err
	}
	if err := json.Unmarshal(raw, value); err != nil {
		return false, fmt.Errorf("%s is damaged", name) // nothing of what is in it
	}
	return true, nil
}

// write puts value into the file that is there. With os.O_CREATE it makes one, where the system lets it.
func (f Folder) write(name string, value any, create int) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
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
	if !info.Mode().IsRegular() || len(raw) > maxFile || info.Size() > maxFile {
		return fmt.Errorf("%s would be too long", name)
	}
	size := max((len(raw)+block-1)/block*block, int(info.Size()))
	_, err = file.WriteAt(append(raw, bytes.Repeat([]byte(" "), size-len(raw))...), 0)
	return errors.Join(err, file.Sync(), file.Close())
}

// oneLine leaves out what would let the other computer draw on the screen of this one.
func oneLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, text)
}
