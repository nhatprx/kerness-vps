// Package secondstep checks the codes of authenticator apps (TOTP, RFC 6238), and the recovery codes for whoever has lost
// the app. Everybody who comes through a door to the internet needs one after the password.
package secondstep

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	period        = 30 // seconds
	tolerated     = 1  // steps before and after now, for clocks that are not exact
	recoveryCodes = 10
	issuer        = "VPS Control"
)

var (
	ErrWrongCode = errors.New("Wrong code")
	ErrIsOn      = errors.New("The second step is on already. Turn it off first")
	ErrIsOff     = errors.New("The second step is not set up")
)

type Store interface {
	SecondSteps(value any) error
	SetSecondSteps(value any) error
}

// step is what is kept of one person. The secret has to be readable, because the codes are made from it.
type step struct {
	Secret string `json:"secret"`
	// Used is the newest time step whose code was taken. That one and all before it are worth nothing any more.
	Used     int64    `json:"used"`
	Recovery []string `json:"recovery"` // hashes of the codes that are left
}

type Manager struct {
	store Store
	now   func() time.Time

	mu    sync.Mutex
	steps map[string]step // by the ID of the person; replaced as a whole
}

func New(store Store) (*Manager, error) {
	m := &Manager{store: store, now: time.Now}
	return m, store.SecondSteps(&m.steps)
}

func (m *Manager) IsOn(person string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.steps[person].Secret != ""
}

// Left is how many recovery codes a person still has.
func (m *Manager) Left(person string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.steps[person].Recovery)
}

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret is for TurnOn. Nothing is kept of it before that.
func NewSecret() string {
	raw := make([]byte, sha1.Size)
	rand.Read(raw)
	return encoding.EncodeToString(raw)
}

// Address is what the QR code for the app contains.
func Address(secret, account string) string {
	q := url.Values{"secret": {secret}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	// Some apps show a plus sign where a space is meant.
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
}

// TurnOn keeps a secret once a code shows that the app has it. The recovery codes are given out only here.
func (m *Manager) TurnOn(person, secret, code string) (recovery []string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.steps[person].Secret != "" {
		return nil, ErrIsOn
	}
	next := step{Secret: secret}
	if !next.takeCode(code, m.now()) {
		return nil, ErrWrongCode
	}
	for range recoveryCodes {
		text := rand.Text()[:16]
		next.Recovery = append(next.Recovery, hash(text))
		recovery = append(recovery, strings.Join([]string{text[:4], text[4:8], text[8:12], text[12:]}, "-"))
	}
	if err := m.save(person, next); err != nil {
		return nil, err
	}
	return recovery, nil
}

// Check takes a code of the app, or a recovery code. Each works once.
func (m *Manager) Check(person, code string) (isRecovery bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now, ok := m.steps[person]
	if !ok {
		return false, ErrIsOff
	}
	switch {
	case now.takeCode(code, m.now()):
	case now.takeRecovery(code):
		isRecovery = true
	default:
		return false, ErrWrongCode
	}
	return isRecovery, m.save(person, now) // a code that could not be marked as used does not count
}

// takeCode expects the lock of the manager.
func (s *step) takeCode(code string, now time.Time) bool {
	code = plain(code)
	secret, err := encoding.DecodeString(s.Secret)
	if len(code) != 6 || err != nil {
		return false
	}
	at := now.Unix() / period
	found := int64(0)
	for t := at - tolerated; t <= at+tolerated; t++ {
		if subtle.ConstantTimeCompare([]byte(code), []byte(codeAt(secret, t))) == 1 && t > s.Used {
			found = t
		}
	}
	if found == 0 {
		return false
	}
	s.Used = found
	return true
}

func (s *step) takeRecovery(code string) bool {
	i := slices.Index(s.Recovery, hash(plain(code))) // comparing hashes tells nothing about the codes
	if i < 0 {
		return false
	}
	s.Recovery = slices.Delete(slices.Clone(s.Recovery), i, i+1)
	return true
}

// plain leaves out what people add to a code so that they can read it.
func plain(code string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, code))
}

// hash is a fast one, because nobody can try 80 random bits.
func hash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func codeAt(secret []byte, step int64) string {
	mac := hmac.New(sha1.New, secret)
	_ = binary.Write(mac, binary.BigEndian, step)
	sum := mac.Sum(nil)
	at := sum[len(sum)-1] & 0xf
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[at:])&0x7fffffff%1_000_000)
}

// Remove turns the second step of a person off. There may be none.
func (m *Manager) Remove(person string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.steps[person]; !ok {
		return nil
	}
	next := maps.Clone(m.steps)
	delete(next, person)
	return m.keep(next)
}

// Restore brings back those of the people who come back from a backup, or their passwords alone would let them set up a new
// one. isHere tells who is on this VPS already: what the owner has decided about them since then counts.
func (m *Manager) Restore(backup Store, isHere func(person string) bool) error {
	var old map[string]step
	if err := backup.SecondSteps(&old); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := maps.Clone(m.steps)
	if next == nil {
		next = map[string]step{}
	}
	for person, s := range old {
		if !isHere(person) {
			next[person] = s
		}
	}
	return m.keep(next)
}

func (m *Manager) save(person string, s step) error {
	next := maps.Clone(m.steps)
	if next == nil {
		next = map[string]step{}
	}
	next[person] = s
	return m.keep(next)
}

func (m *Manager) keep(next map[string]step) error {
	if err := m.store.SetSecondSteps(next); err != nil {
		return err
	}
	m.steps = next
	return nil
}
