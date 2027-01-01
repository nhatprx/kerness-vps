// Package browsers is the list of the browsers that the owner has approved for the dashboard on the internet, and of those
// that wait for it. The address of a network says little about a device: all in a home share it.
package browsers

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
	rememberIn = time.Minute

	// Few, because one place could otherwise hide the browser of the owner among its own. A new one never takes the place of
	// another: then somebody on the same network could push out the request that the owner is about to approve.
	maxWaiting = 12
	maxOfPlace = 4
	waitLife   = 10 * time.Minute
	maxRefused = 50 // only for telling them
)

// InputError is about something that the owner sent.
type InputError string

func (e InputError) Error() string { return string(e) }

const (
	ErrMissing   = InputError("This browser is not in the list")
	ErrEnded     = InputError("This request has ended. Open the address again in the other browser, and compare the new code")
	ErrWrongCode = InputError("The code does not fit this request. Compare it with the one in the other browser")
)

type Store interface {
	Browsers(value any) error
	SetBrowsers(value any) error
}

// Browser is one that was approved. It shows a random token with each request, of which only the hash is here.
type Browser struct {
	ID          string    `json:"id"` // new each time, so what an entry that is gone had allowed stays gone
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Hash        string    `json:"hash"`
	Approved    time.Time `json:"approved"`
	LastSeen    time.Time `json:"lastSeen,omitzero"`
	LastAddress string    `json:"lastAddress,omitempty"`
}

// Request waits for the owner. It is only in memory, and gives no right.
type Request struct {
	ID      string
	Code    string // the owner compares it. Whoever reads it can do nothing with it
	Kind    string
	Address string
	At      time.Time

	hash, place string
	isRefused   bool
}

func (r Request) Until() time.Time { return r.At.Add(waitLife) }

type List struct {
	store Store

	mu       sync.Mutex
	entries  []Browser // replaced as a whole
	requests []Request
	now      func() time.Time
}

func New(store Store) (*List, error) {
	l := &List{store: store, now: time.Now}
	return l, store.Browsers(&l.entries)
}

// Hash is what is kept of a token. The token is random and long, so nothing slower is needed.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (l *List) Approved() []Browser {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.entries)
}

// Waiting are the requests that the owner can still answer, the oldest first.
func (l *List) Waiting() []Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.forget()
	return slices.DeleteFunc(slices.Clone(l.requests), func(r Request) bool { return r.isRefused })
}

// Find tells which approved browser has the token with this hash.
func (l *List) Find(hash string) (id string, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if i := l.index(hash); i >= 0 {
		return l.entries[i].ID, true
	}
	return "", false
}

func (l *List) index(hash string) int {
	return slices.IndexFunc(l.entries, func(b Browser) bool { return b.Hash == hash })
}

// Used remembers when and from where a browser came, to the minute.
func (l *List) Used(id, address string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i, now := slices.IndexFunc(l.entries, func(b Browser) bool { return b.ID == id }), l.now()
	if i < 0 || now.Sub(l.entries[i].LastSeen) < rememberIn {
		return
	}
	next := slices.Clone(l.entries)
	next[i].LastSeen, next[i].LastAddress = now, address
	_ = l.save(next) // only a hint for the owner
}

// State is what an unknown browser gets to know about itself.
type State string

const (
	IsApproved State = "approved"
	IsWaiting  State = "waiting"
	IsRefused  State = "refused"
	IsEnded    State = "ended" // or never was
	IsFull     State = "full"  // too many others wait
)

// Look finds the request of a browser by the hash of its token.
func (l *List) Look(hash string) (State, Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.look(hash)
}

func (l *List) look(hash string) (State, Request) {
	if l.index(hash) >= 0 {
		return IsApproved, Request{}
	}
	l.forget()
	i := slices.IndexFunc(l.requests, func(r Request) bool { return r.hash == hash })
	switch {
	case i < 0:
		return IsEnded, Request{}
	case l.requests[i].isRefused:
		return IsRefused, Request{}
	}
	return IsWaiting, l.requests[i]
}

// Ask makes a request for a browser that has none yet, and a new token for it: one that the browser brings along is never
// taken over. place is what the requests are counted by.
func (l *List) Ask(hash, kind, address, place string) (State, Request, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if state, r := l.look(hash); state != IsEnded {
		return state, r, ""
	}
	all, ofPlace := 0, 0
	for _, r := range l.requests {
		if r.isRefused {
			continue
		}
		if all++; r.place == place {
			ofPlace++
		}
	}
	if all >= maxWaiting || ofPlace >= maxOfPlace {
		return IsFull, Request{}, ""
	}
	token := rand.Text() + rand.Text()
	r := Request{ID: newID(), Code: l.newCode(), Kind: kind, Address: address, At: l.now(), hash: Hash(token), place: place}
	l.requests = append(l.requests, r)
	return IsWaiting, r, token
}

func newID() string { return strings.ToLower(rand.Text()) }

// newCode is one that no other request has.
func (l *List) newCode() string {
	for {
		text := rand.Text()
		code := text[:3] + "-" + text[3:6]
		if !slices.ContainsFunc(l.requests, func(r Request) bool { return r.Code == code }) {
			return code
		}
	}
}

// forget drops the requests that have ended.
func (l *List) forget() {
	now := l.now()
	l.requests = slices.DeleteFunc(l.requests, func(r Request) bool { return !now.Before(r.Until()) })
}

func (l *List) request(id string) int {
	l.forget()
	return slices.IndexFunc(l.requests, func(r Request) bool { return r.ID == id && !r.isRefused })
}

// Approve needs the code of the request, which the owner has compared. Without a name, it is called after its kind.
func (l *List) Approve(id, code, name string) (Browser, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := l.request(id)
	if i < 0 {
		return Browser{}, ErrEnded
	}
	r := l.requests[i]
	if code != r.Code {
		return Browser{}, ErrWrongCode
	}
	if name = strings.TrimSpace(name); name == "" {
		name = r.Kind
	}
	if utf8.RuneCountInString(name) > maxName || strings.ContainsFunc(name, unicode.IsControl) {
		return Browser{}, InputError(fmt.Sprintf("Give the browser a name with at most %d characters, for example My laptop", maxName))
	}
	if len(l.entries) >= most {
		return Browser{}, InputError(fmt.Sprintf("There can be at most %d approved browsers. Remove one first", most))
	}
	now := l.now()
	one := Browser{ID: newID(), Name: name, Kind: r.Kind, Hash: r.hash, Approved: now, LastSeen: now, LastAddress: r.Address}
	if err := l.save(append(slices.Clone(l.entries), one)); err != nil {
		return Browser{}, err
	}
	l.requests = slices.Delete(l.requests, i, i+1)
	return one, nil
}

// Refuse makes room for others, and the browser is told.
func (l *List) Refuse(id string) (Request, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := l.request(id)
	if i < 0 {
		return Request{}, ErrEnded
	}
	l.requests[i].isRefused = true
	gone, refused := l.requests[i], 0
	for _, r := range l.requests {
		if r.isRefused {
			refused++
		}
	}
	if refused > maxRefused {
		first := slices.IndexFunc(l.requests, func(r Request) bool { return r.isRefused })
		l.requests = slices.Delete(l.requests, first, first+1)
	}
	return gone, nil
}

func (l *List) Remove(id string) (Browser, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := slices.IndexFunc(l.entries, func(b Browser) bool { return b.ID == id })
	if i < 0 {
		return Browser{}, ErrMissing
	}
	gone := l.entries[i]
	return gone, l.save(slices.Delete(slices.Clone(l.entries), i, i+1))
}

// RemoveAll also ends what waits.
func (l *List) RemoveAll() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests = nil
	if len(l.entries) == 0 {
		return nil
	}
	return l.save(nil)
}

func (l *List) save(next []Browser) error {
	if err := l.store.SetBrowsers(next); err != nil {
		return err
	}
	l.entries = next
	return nil
}

// KindOf names a browser from what it says about itself. A stranger can send anything there, so the answer only has words
// from here.
func KindOf(userAgent string) string {
	// The first that fits: most browsers also name those that they want to look like.
	first := func(pairs ...[2]string) string {
		for _, one := range pairs {
			if strings.Contains(userAgent, one[0]) {
				return one[1]
			}
		}
		return ""
	}
	name := first([2]string{"Edg", "Edge"}, [2]string{"OPR/", "Opera"}, [2]string{"SamsungBrowser/", "Samsung Internet"}, [2]string{"Firefox/", "Firefox"}, [2]string{"FxiOS/", "Firefox"},
		[2]string{"CriOS/", "Chrome"}, [2]string{"Chrome/", "Chrome"}, [2]string{"Safari/", "Safari"})
	on := first([2]string{"iPhone", "iPhone"}, [2]string{"iPad", "iPad"}, [2]string{"Android", "Android"}, [2]string{"CrOS", "ChromeOS"}, [2]string{"Windows", "Windows"}, [2]string{"Macintosh", "Mac"}, [2]string{"Linux", "Linux"})
	switch {
	case name == "" && on == "":
		return "Unknown browser"
	case on == "":
		return name
	case name == "":
		return "Browser on " + on
	}
	return name + " on " + on
}
