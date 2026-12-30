// Package allowed is the list of the addresses on the internet from which the owner may open the dashboard.
package allowed

import (
	"crypto/rand"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	most       = 50
	maxName    = 40
	widest4    = 24 // a whole network of a provider would let in thousands of strangers
	widest6    = 48
	network6   = 64 // what one home gets. The devices in it change their addresses all the time
	rememberIn = time.Minute
)

// InputError is about something that the owner typed.
type InputError string

func (e InputError) Error() string { return string(e) }

const ErrMissing = InputError("This address is not in the list")

type Store interface {
	AllowedAddresses(value any) error
	SetAllowedAddresses(value any) error
}

type Entry struct {
	ID       string       `json:"id"` // new each time, so what was allowed by an entry that is gone stays gone
	Name     string       `json:"name"`
	Range    netip.Prefix `json:"range"`
	LastUsed time.Time    `json:"lastUsed,omitzero"`
}

// Text is the address, or the range with its size.
func (e Entry) Text() string {
	if e.Range.IsSingleIP() {
		return e.Range.Addr().String()
	}
	return e.Range.String()
}

type List struct {
	store Store

	mu      sync.Mutex
	entries []Entry // replaced as a whole
}

func New(store Store) (*List, error) {
	l := &List{store: store}
	return l, store.AllowedAddresses(&l.entries)
}

func (l *List) Entries() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.entries)
}

// Find tells by which entry an address is allowed.
func (l *List) Find(address netip.Addr) (id string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if i := l.index(address); i >= 0 {
		return l.entries[i].ID, true
	}
	return "", false
}

func (l *List) index(address netip.Addr) int {
	return slices.IndexFunc(l.entries, func(e Entry) bool { return e.Range.Contains(address) })
}

// Used remembers when somebody came from an address, to the minute.
func (l *List) Used(address netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i, now := l.index(address), time.Now()
	if i < 0 || now.Sub(l.entries[i].LastUsed) < rememberIn {
		return
	}
	next := slices.Clone(l.entries)
	next[i].LastUsed = now
	_ = l.save(next) // only a hint for the owner
}

func (l *List) Add(name, text string) error {
	r, err := Parse(text)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxName || strings.ContainsFunc(name, unicode.IsControl) {
		return InputError(fmt.Sprintf("Give the address a name with at most %d characters, for example Home", maxName))
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if slices.ContainsFunc(l.entries, func(e Entry) bool { return e.Range == r }) {
		return InputError(r.String() + " is in the list already")
	}
	if len(l.entries) >= most {
		return InputError(fmt.Sprintf("There can be at most %d addresses", most))
	}
	return l.save(append(slices.Clone(l.entries), Entry{ID: strings.ToLower(rand.Text()), Name: name, Range: r}))
}

func (l *List) Remove(id string) (Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := slices.IndexFunc(l.entries, func(e Entry) bool { return e.ID == id })
	if i < 0 {
		return Entry{}, ErrMissing
	}
	gone := l.entries[i]
	return gone, l.save(slices.Delete(slices.Clone(l.entries), i, i+1))
}

func (l *List) save(next []Entry) error {
	if err := l.store.SetAllowedAddresses(next); err != nil {
		return err
	}
	l.entries = next
	return nil
}

var shared = netip.MustParsePrefix("100.64.0.0/10") // between a provider and its customers

// Parse reads an address or a range. An IPv6 address stands for the network that it is in.
func Parse(text string) (netip.Prefix, error) {
	text = strings.TrimSpace(text)
	r, err := netip.ParsePrefix(text)
	if err != nil {
		address, failed := netip.ParseAddr(text)
		if failed != nil || address.Zone() != "" {
			return r, InputError("This is not an address. Valid examples: 203.0.113.7, 203.0.113.0/24, 2001:db8:1:2::/64")
		}
		address = address.Unmap()
		size := address.BitLen()
		if address.Is6() {
			size = network6
		}
		r, _ = address.Prefix(size)
	}
	r = r.Masked()
	at := r.Addr()
	switch {
	case at.Is4In6(), at.Is4() && r.Bits() < widest4, at.Is6() && r.Bits() < widest6:
		return r, InputError(fmt.Sprintf("This range is too wide. At most /%d for IPv4 and /%d for IPv6", widest4, widest6))
	case !at.IsGlobalUnicast() || at.IsPrivate() || shared.Contains(at):
		return r, InputError("This address is only used inside a network. Enter the one that websites see")
	}
	return r, nil
}
