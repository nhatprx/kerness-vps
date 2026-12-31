package traffic

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Counter keeps the counts of the minutes that are not written yet. It never keeps anybody from an answer: when it cannot
// write, counts are lost.
type Counter struct {
	folder string
	self   string // tells the files of two servers apart that take turns

	mu      sync.Mutex
	minutes map[int64]map[Target]*Count
	day     int64
	salt    []byte
}

func NewCounter(folder string) *Counter {
	return &Counter{folder: folder, self: rand.Text(), minutes: map[int64]map[Target]*Count{}}
}

// Run writes each minute when it is over, and the rest at the end.
func (c *Counter) Run(ctx context.Context) {
	if err := os.Mkdir(c.folder, 0o750); err != nil && !errors.Is(err, fs.ErrExist) {
		log.Printf("Requests are not counted: %v", err)
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			c.write(time.Now().Add(time.Minute))
			return
		case <-tick.C:
			c.write(time.Now())
		}
	}
}

// write saves the minutes that are over at now.
func (c *Counter) write(now time.Time) {
	current := now.Unix() / 60
	c.mu.Lock()
	var done []Minute
	for minute, counts := range c.minutes {
		if minute < current {
			m := Minute{Minute: minute}
			for _, one := range counts {
				m.Counts = append(m.Counts, *one)
			}
			done = append(done, m)
			delete(c.minutes, minute)
		}
	}
	c.mu.Unlock()
	if len(done) == 0 {
		return
	}
	for _, m := range done {
		if err := c.save(m); err != nil {
			log.Printf("Could not save how many requests there were: %v", err)
		}
	}
	c.clean(now)
}

func (c *Counter) save(m Minute) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	// A server can write a minute twice: what came while it was ending.
	name := filepath.Join(c.folder, strconv.FormatInt(m.Minute, 10)+"-"+c.self+rand.Text()[:6])
	if err := os.WriteFile(name+".new", raw, 0o640); err != nil {
		return err
	}
	return os.Rename(name+".new", name+".json")
}

func (c *Counter) clean(now time.Time) {
	files, _ := os.ReadDir(c.folder)
	for _, f := range files {
		minute, _, _ := strings.Cut(f.Name(), "-")
		if n, err := strconv.ParseInt(minute, 10, 64); err == nil && n < now.Add(-KeptFor).Unix()/60 {
			_ = os.Remove(filepath.Join(c.folder, f.Name()))
		}
	}
}

func (c *Counter) change(of Target, how func(*Count)) {
	minute := time.Now().Unix() / 60
	c.mu.Lock()
	defer c.mu.Unlock()
	counts := c.minutes[minute]
	if counts == nil {
		counts = map[Target]*Count{}
		c.minutes[minute] = counts
	}
	if counts[of] == nil {
		counts[of] = &Count{Target: of}
	}
	how(counts[of])
}

const visitorHeader = "CF-Connecting-IP"

// answered counts a request when its answer begins, because some never end. A status of 0 is for one without an answer.
func (c *Counter) answered(of Target, visitor string, status int, took time.Duration) {
	hash, isKnown := c.hash(visitor)
	class := status / 100
	if class < 1 || class > 5 {
		class = 0
	}
	c.change(of, func(n *Count) {
		n.Requests++
		n.Status[class]++
		n.Millis += float64(took) / float64(time.Millisecond)
		n.Slow[step(took)]++
		if isKnown {
			n.Visitors.Add(hash)
		}
	})
}

func (c *Counter) moved(of Target, in, out int64) {
	if in > 0 || out > 0 {
		c.change(of, func(n *Count) { n.In += in; n.Out += out })
	}
}

// hash is another one every day and on every VPS, so that nobody can follow a visitor or find the address by trying all.
func (c *Counter) hash(visitor string) (uint64, bool) {
	address, err := netip.ParseAddr(visitor)
	if err != nil {
		return 0, false
	}
	address = address.Unmap()
	if address.Is6() { // a computer changes the second half all the time
		network, _ := address.WithZone("").Prefix(64)
		address = network.Addr()
	}
	mac := hmac.New(sha256.New, c.saltOf(time.Now().Unix()/86400))
	mac.Write(address.AsSlice())
	return binary.LittleEndian.Uint64(mac.Sum(nil)), true
}

// saltOf is a secret for one day. It is in a file, so that two servers that take turns have the same, and gone after that.
func (c *Counter) saltOf(day int64) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.day == day {
		return c.salt
	}
	old, _ := filepath.Glob(filepath.Join(c.folder, "salt-*"))
	path := filepath.Join(c.folder, "salt-"+strconv.FormatInt(day, 10))
	for _, file := range old {
		if file != path {
			_ = os.Remove(file)
		}
	}
	_ = os.Mkdir(c.folder, 0o750) // the first visitor can be faster than Run
	salt := make([]byte, 32)
	rand.Read(salt)
	c.day, c.salt = day, salt
	if file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		_, _ = file.Write(salt)
		file.Close()
		return salt
	}
	for range 20 { // the other server may still be writing it
		if found, err := os.ReadFile(path); err == nil && len(found) == len(salt) {
			c.salt = found
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return c.salt
}

// Count counts what somebody gets from next. With onlyVisitors it leaves out requests that did not come through Cloudflare.
func (c *Counter) Count(of Target, onlyVisitors bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visitor := r.Header.Get(visitorHeader)
		if onlyVisitors && visitor == "" {
			next.ServeHTTP(w, r)
			return
		}
		seen := &answer{ResponseWriter: w, counter: c, of: of, visitor: visitor, start: time.Now()}
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = &body{r.Body, seen}
		}
		defer seen.end(r)
		next.ServeHTTP(seen, r)
	})
}

// answer notes what goes to the visitor. http.ResponseController finds the rest through Unwrap.
type answer struct {
	http.ResponseWriter
	counter   *Counter
	of        Target
	visitor   string
	start     time.Time
	isCounted bool
}

func (a *answer) Unwrap() http.ResponseWriter { return a.ResponseWriter }

func (a *answer) count(status int) {
	if !a.isCounted {
		a.isCounted = true
		a.counter.answered(a.of, a.visitor, status, time.Since(a.start))
	}
}

func (a *answer) WriteHeader(status int) {
	if status >= 200 {
		if a.of.Kind == OfProject { // Go would add these two when the app has not sent them
			for _, name := range []string{"Content-Type", "Date"} {
				if _, ok := a.Header()[name]; !ok {
					a.Header()[name] = nil
				}
			}
		}
		a.count(status)
	}
	a.ResponseWriter.WriteHeader(status)
}

func (a *answer) Write(p []byte) (int, error) {
	a.count(http.StatusOK)
	n, err := a.ResponseWriter.Write(p)
	a.counter.moved(a.of, 0, int64(n))
	return n, err
}

// Hijack is for WebSockets.
func (a *answer) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, buffer, err := http.NewResponseController(a.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	a.count(http.StatusSwitchingProtocols)
	return &connection{conn, a}, buffer, nil
}

// end counts a request that nobody has answered: the app broke off, or the visitor.
func (a *answer) end(r *http.Request) {
	switch {
	case a.isCounted:
	case r.Context().Err() != nil:
		a.count(0)
	default:
		a.count(http.StatusBadGateway)
	}
}

type body struct {
	io.ReadCloser
	to *answer
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.to.counter.moved(b.to.of, int64(n), 0)
	return n, err
}

type connection struct {
	net.Conn
	to *answer
}

func (c *connection) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.to.counter.moved(c.to.of, int64(n), 0)
	return n, err
}

func (c *connection) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.to.counter.moved(c.to.of, 0, int64(n))
	return n, err
}

// CloseWrite tells the other side that nothing more comes, and still hears its answer.
func (c *connection) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Close()
}
