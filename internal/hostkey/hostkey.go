// Package hostkey is for the administrator of the computer that runs the VPS. It keeps the SSH key that the VPS obeys, checks
// the password of the dashboard while the VPS is off, and gives orders to the VPS through files in the folder of the agent.
// It knows files, and no services or screens.
package hostkey

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"vps-control/internal/host"
)

// SpareName is the file with the spare key. It is a normal private key of OpenSSH.
const SpareName = "vps-spare-key.txt"

// These are in Store.Folder.
const (
	keyFile    = "host-key"
	keyBefore  = "host-key.before" // one that does not work, kept in case somebody still needs it
	triesFile  = "tries.json"
	spareSaved = "spare-saved" // the public key of which there was a spare one
	keyLock    = "host-key.lock"
	triesLock  = "tries.lock"
	ordersLock = "orders.lock"

	newFile = ".new" // the end of a file that is not complete yet
)

const (
	maxKeyBytes = 16 << 10 // a normal one has 400
	maxBytes    = 64 << 10 // of all other files
)

var (
	ErrNoKey    = errors.New("No SSH key detected on this computer, so this cannot be done here. Plug in the USB stick with " + SpareName + " and try again")
	ErrHasKey   = errors.New("This computer has an SSH key for the VPS already. Nothing was changed")
	ErrOtherKey = errors.New("The SSH key on this computer is not the one that the VPS obeys. Plug in the USB stick with the right " + SpareName + " and try again")
	ErrNotYet   = errors.New("The VPS has not told this computer yet what this needs. Update the VPS with the button in its dashboard, wait until it runs again, then try again")
	// ErrNotGiven is for before Offer.
	ErrNotGiven = errors.New("The VPS does not know the SSH key of this computer yet")

	errDamaged = errors.New("The SSH key on this computer is damaged, or it is from another Windows")
)

// Store is where the files are.
type Store struct {
	// Folder belongs to administrators, and nobody else may change anything in it. Who calls this makes certain of that. When
	// it is not there, it is made.
	Folder string
	Agent  string // the folder of the agent
	Spare  string // the name of the file with the spare key, or "" for SpareName. Several VPSs have several names
}

// SpareFile is the name of the file with the spare key.
func (s Store) SpareFile() string { return cmp.Or(s.Spare, SpareName) }

func (s Store) own(name string) string     { return filepath.Join(s.Folder, name) }
func (s Store) ofAgent(name string) string { return filepath.Join(s.Agent, name) }

// KeyFile is where the hidden key is, for whoever wants to know. Only administrators can open it.
func (s Store) KeyFile() string { return s.own(keyFile) }

// Found is the key of this computer.
type Found struct {
	Public string // as a line of authorized_keys
	From   string // the spare key that has just been put back, or "" when the key was where it belongs
}

// Make makes the key, and returns the public part as a line of authorized_keys. There may be none yet.
func (s Store) Make() (public string, err error) {
	unlock, err := s.lock(keyLock)
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, err := s.key(); err == nil {
		return "", ErrHasKey
	} else if !errors.Is(err, ErrNoKey) && !errors.Is(err, errDamaged) {
		return "", err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	return publicOf(key), s.keep(key)
}

// Find returns the key of this computer. When it is gone, or is not the one that the VPS obeys, Find looks for a spare one in
// places, which are folders, and puts it back when the VPS obeys it. It also cleans up after an order that was cut off.
func (s Store) Find(places []string) (Found, error) {
	if err := s.cleanOrders(); err != nil {
		return Found{}, err
	}
	owner, err := s.Owner()
	if err != nil && !errors.Is(err, ErrNotYet) {
		return Found{}, err
	}
	key, err := s.fittingKey(owner)
	switch {
	case err == nil:
		_ = s.TellSpare()
		return Found{Public: publicOf(key)}, nil
	case !errors.Is(err, ErrNoKey) && !errors.Is(err, ErrOtherKey) && !errors.Is(err, errDamaged):
		return Found{}, err
	case owner.HostKey == "": // nobody can say whether a spare one is the right one
		return Found{}, withoutKey(err, "")
	}
	spare, from, other := s.findSpare(places, owner.HostKey)
	if from == "" {
		return Found{}, withoutKey(err, other)
	}
	unlock, err := s.lock(keyLock)
	if err != nil {
		return Found{}, err
	}
	defer unlock()
	err = s.keep(spare)
	if err == nil {
		s.noteSpare(publicOf(spare))
	}
	return Found{publicOf(spare), from}, err
}

// noteSpare remembers that there is a spare key. Without that, the home screen only goes on asking for one, so it is no failure.
func (s Store) noteSpare(public string) {
	_ = s.replace(s.own(spareSaved), []byte(public), forAdministrators)
	_ = s.TellSpare()
}

// TellSpare lets the agent know whether there is a spare key, for the home screen. The key can be older than the agent, so this has
// to come once after an installation. It does nothing without an agent.
func (s Store) TellSpare() error {
	public, err := readSmall(s.own(spareSaved), maxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if told, err := readSmall(s.ofAgent(host.SpareFile), maxBytes); err == nil && string(told) == string(public) {
		return nil
	}
	if _, err := os.Lstat(s.Agent); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return s.replace(s.ofAgent(host.SpareFile), public, agentTakes)
}

// withoutKey says the whole of it. other is a spare key of another VPS.
func withoutKey(err error, other string) error {
	if errors.Is(err, errDamaged) {
		err = fmt.Errorf("%w. %w", errDamaged, ErrNoKey)
	}
	if other != "" {
		err = fmt.Errorf("%w. The one in %s is for another VPS", err, other)
	}
	return err
}

// SaveSpare writes a copy of the key into a new file, and reads it back.
func (s Store) SaveSpare(file string) error {
	owner, err := s.Owner()
	if err != nil && !errors.Is(err, ErrNotYet) {
		return err
	}
	key, err := s.fittingKey(owner)
	if err != nil {
		return err
	}
	if !filepath.IsLocal(filepath.Base(file)) { // on Windows also names such as NUL, which take everything and keep nothing
		return fmt.Errorf("%s cannot be the name of a file", file)
	}
	text, err := textOf(key)
	if err != nil {
		return err
	}
	quiet()
	err = s.write(file, text, forPerson)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("There is a file %s already, and it was not changed. Move it away or choose another folder, then try again", file)
	}
	if err != nil {
		return fmt.Errorf("Could not save the spare key: %w", err)
	}
	if again, err := readKey(file); err != nil || !again.Equal(key) {
		_ = remove(file)
		return fmt.Errorf("The spare key in %s was not the same when it was read again, so it was deleted. Choose another drive, then try again", file)
	}
	s.noteSpare(publicOf(key))
	return nil
}

// Owner is what the VPS has told the agent. The agent may be writing it right now, so half a file gets a second look. One that
// stays like that is as good as none: the agent writes it again at its next connection.
func (s Store) Owner() (owner host.Owner, err error) {
	for range 10 {
		raw, err := readSmall(s.ofAgent(host.OwnerFile), maxBytes)
		if errors.Is(err, fs.ErrNotExist) {
			return host.Owner{}, ErrNotYet
		}
		if err != nil {
			return host.Owner{}, fmt.Errorf("Could not read what the VPS has told this computer: %w", err)
		}
		if owner = (host.Owner{}); json.Unmarshal(raw, &owner) == nil {
			owner.Version, owner.HostKey = printable(owner.Version), printable(owner.HostKey)
			if u := owner.Update; u != nil {
				u.Version, u.From, u.Error = printable(u.Version), printable(u.From), printable(u.Error)
			}
			return owner, nil
		}
		time.Sleep(lookEvery / 4)
	}
	return host.Owner{}, ErrNotYet
}

// key opens the hidden key.
func (s Store) key() (ed25519.PrivateKey, error) {
	sealed, err := readSmall(s.own(keyFile), maxKeyBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoKey
	}
	if err != nil {
		return nil, fmt.Errorf("Could not read the SSH key of this computer: %w", err)
	}
	text, err := unseal(sealed)
	if err != nil {
		return nil, errDamaged
	}
	defer clear(text)
	key, err := parseKey(text)
	if err != nil {
		return nil, errDamaged
	}
	return key, nil
}

// fittingKey is the hidden key when the VPS obeys it, or when nobody knows yet what the VPS obeys.
func (s Store) fittingKey(owner host.Owner) (ed25519.PrivateKey, error) {
	key, err := s.key()
	if err == nil && owner.HostKey != "" && !fits(key, owner.HostKey) {
		return nil, ErrOtherKey
	}
	return key, err
}

// keep is for who holds the lock. It deletes no key.
func (s Store) keep(key ed25519.PrivateKey) error {
	text, err := textOf(key)
	if err != nil {
		return err
	}
	defer clear(text)
	sealed, err := seal(text)
	if err != nil {
		return fmt.Errorf("Could not protect the SSH key: %w", err)
	}
	if old, err := readSmall(s.own(keyFile), maxKeyBytes); err == nil {
		if err := s.replace(s.own(keyBefore), old, forAdministrators); err != nil {
			return err
		}
	}
	if err := s.replace(s.own(keyFile), sealed, forAdministrators); err != nil {
		return fmt.Errorf("Could not save the SSH key: %w", err)
	}
	if again, err := s.key(); err != nil || !again.Equal(key) {
		return errors.New("Could not save the SSH key: it was not the same when it was read again")
	}
	return nil
}

func textOf(key ed25519.PrivateKey) ([]byte, error) {
	block, err := ssh.MarshalPrivateKey(key, "VPS Control")
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(block), nil
}

func parseKey(text []byte) (ed25519.PrivateKey, error) {
	raw, err := ssh.ParseRawPrivateKey(text)
	if err != nil {
		return nil, err
	}
	key, ok := raw.(*ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("not an ed25519 key")
	}
	return *key, nil
}

func readKey(file string) (ed25519.PrivateKey, error) {
	text, err := readSmall(file, maxKeyBytes)
	if err != nil {
		return nil, err
	}
	defer clear(text)
	return parseKey(text)
}

func publicOf(key ed25519.PrivateKey) string {
	public, err := ssh.NewPublicKey(key.Public())
	if err != nil { // only for keys of a wrong length
		panic(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(public)))
}

func fits(key ed25519.PrivateKey, line string) bool {
	public, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	return err == nil && strings.TrimSpace(string(ssh.MarshalAuthorizedKey(public))) == publicOf(key)
}

// lookWithin is for all places together. A drive that sleeps needs some seconds, and one that is broken may never answer.
var lookWithin = 15 * time.Second

var readSpare = readKey // a test can change it

// findSpare returns the first key in places that the VPS obeys. from is "" without one, and then other can be one that the VPS
// does not obey.
func (s Store) findSpare(places []string, hostKey string) (key ed25519.PrivateKey, from, other string) {
	quiet()
	read := readSpare // one that never answers may still be at it when a test puts the old one back
	var files []string
	for _, place := range places {
		files = append(files, filepath.Join(place, s.SpareFile()))
		if s.SpareFile() != SpareName { // somebody can have given it the usual name
			files = append(files, filepath.Join(place, SpareName))
		}
	}
	answers := make([]chan ed25519.PrivateKey, len(files))
	for i, file := range files {
		answers[i] = make(chan ed25519.PrivateKey, 1)
		go func() {
			var key ed25519.PrivateKey
			if isLocal(filepath.Dir(file)) {
				key, _ = read(file)
			}
			answers[i] <- key
		}()
	}
	timeout, cancel := context.WithTimeout(context.Background(), lookWithin)
	defer cancel()
	for i, file := range files {
		var key ed25519.PrivateKey
		select {
		case key = <-answers[i]:
		case <-timeout.Done():
			select { // it can have answered all the same, while another one was waited for
			case key = <-answers[i]:
			default:
			}
		}
		switch {
		case key == nil:
		case fits(key, hostKey):
			return key, file, ""
		case other == "":
			other = file
		}
	}
	return nil, "", other
}
