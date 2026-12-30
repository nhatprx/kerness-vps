package host

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"
)

// These files are next to the settings of the agent. The programs of the administrator on that computer talk with the VPS
// through them, because only the agent has a connection.
const (
	OwnerFile  = "vps.json"    // an Owner. The agent writes it
	OrderFile  = "order.json"  // an Order. The administrator writes it, and the agent takes it away
	AnswerFile = "answer.json" // an OrderDone. The agent writes it
	SpareFile  = "spare-saved" // the public key of which somebody has saved a spare one. The administrator writes it
)

// MaxOrderBytes is more than any order needs.
const MaxOrderBytes = 8 << 10

// Owner is what the host has to know while the VPS is off: how to check the password of the dashboard, and which key the
// VPS obeys. The agent only stores it.
type Owner struct {
	PasswordHash string `json:"passwordHash"` // see config.HashPassword
	HostKey      string `json:"hostKey"`      // public, as a line of authorized_keys. "" when the VPS has none yet
	Challenge    string `json:"challenge"`    // the next order has to be signed with it. Each one works once
	Version      string `json:"version"`      // of the VPS
	// Update is how the last update of the VPS went, or how far the one is that goes on. While that is not at its end, Version
	// can still go back.
	Update *UpdateStatus `json:"update,omitempty"`
}

// What an Order can ask for.
const (
	OrderPassword = "password" // the body is the new hash
	OrderUpdate   = "update"   // the body is the version
	OrderKey      = "key"      // the body is the new public key, as a line of authorized_keys
)

// Order is something that the administrator of the host wants of the VPS. The agent passes it on and cannot make one,
// because it does not have the key.
type Order struct {
	ID        string `json:"id"` // made up by who writes it, and comes back in the answer
	Action    string `json:"action"`
	Body      string `json:"body"`
	Challenge string `json:"challenge"`
	Signature []byte `json:"signature,omitempty"` // ed25519 of SignedText. Only the first key comes without one
}

// OrderDone answers an Order.
type OrderDone struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"` // "" when it is done
}

// SignedText is what the signature of an order is for. Challenge and action never have a line break in an order that is
// obeyed, so two different orders never have the same text.
func (o Order) SignedText() []byte {
	return []byte(strings.Join([]string{"vps-control order v1", o.Challenge, o.Action, o.Body}, "\n"))
}

// IsSignedBy says whether the order comes from who has the private part of key.
func (o Order) IsSignedBy(key ed25519.PublicKey) bool {
	return len(key) == ed25519.PublicKeySize && ed25519.Verify(key, o.SignedText(), o.Signature)
}

// maxKeyLine is far more than an ed25519 key needs.
const maxKeyLine = 400

// ErrBadKey is for a key that is not one of the kind that all of this uses.
var ErrBadKey = errors.New("This is not a public ed25519 key of SSH")

// ParseKey reads a public key as it is in authorized_keys: one line, without options, and of the kind ed25519.
func ParseKey(line string) (ed25519.PublicKey, error) {
	if len(line) > maxKeyLine || strings.ContainsFunc(line, func(r rune) bool { return !unicode.IsPrint(r) }) || !strings.HasPrefix(line, ssh.KeyAlgoED25519+" ") {
		return nil, ErrBadKey
	}
	parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return nil, ErrBadKey
	}
	key, ok := parsed.(ssh.CryptoPublicKey)
	if !ok {
		return nil, ErrBadKey
	}
	public, ok := key.CryptoPublicKey().(ed25519.PublicKey)
	if !ok {
		return nil, ErrBadKey
	}
	return public, nil
}
