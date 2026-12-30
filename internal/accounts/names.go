package accounts

import (
	"strings"
	"time"
)

// nobody is a hash that no password fits.
const nobody = "argon2id:00000000000000000000000000000000:0000000000000000000000000000000000000000000000000000000000000000"

// VerifyMember is for a sign-in through the internet, where only the name tells who it is. A name that does not exist, the
// one of the owner included, takes as long as a wrong password and gets the same answer.
func (m *Manager) VerifyMember(name, password string) (Person, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	found := account{PasswordHash: nobody}
	m.mu.Lock()
	for _, a := range m.members {
		if a.Name == name {
			found = a
		}
	}
	m.mu.Unlock()
	isPassword := m.verify(password, found.PasswordHash)
	switch {
	case !isPassword || found.ID == "" || found.Disabled:
		return Person{}, ErrWrongPassword
	case found.MustChoosePassword() && time.Now().After(found.Temporary):
		return Person{}, ErrExpired
	}
	return found.Person, nil
}
