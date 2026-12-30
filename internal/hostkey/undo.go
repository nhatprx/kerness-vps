package hostkey

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// For an installation that ends before there is a VPS.

// IsSpare says whether this file is a copy of the key of this computer.
func (s Store) IsSpare(file string) bool {
	quiet()
	key, err := s.key()
	if err != nil {
		return false
	}
	spare, err := readKey(file)
	return err == nil && spare.Equal(key)
}

// RemoveSpare deletes a copy of the key of this computer. A file with another key stays: somebody can have put another stick
// into the PC. When the folder is not there, nobody knows, and that is an error.
func (s Store) RemoveSpare(file string) error {
	if s.IsSpare(file) {
		return remove(file)
	}
	if _, err := os.Stat(filepath.Dir(file)); err != nil {
		return fmt.Errorf("Could not delete %s: %w", file, err)
	}
	return nil
}

// Remove deletes the key that Make has made. One that is kept for somebody stays.
func (s Store) Remove() error {
	unlock, err := s.lock(keyLock)
	if err != nil {
		return err
	}
	err = errors.Join(remove(s.own(keyFile)), remove(s.own(spareSaved)))
	unlock()
	for _, name := range []string{keyLock, triesLock, ordersLock} {
		err = errors.Join(err, remove(s.own(name)))
	}
	return err
}
