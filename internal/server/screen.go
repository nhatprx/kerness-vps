package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// keepFor is how long a terminal goes on after its connection was lost, so that the page can come back to it.
	keepFor = 10 * time.Minute
	// maxShown is how much output waits for a connection that is slow, when the program waits too, and how much of the last
	// output one gets that comes back.
	maxShown = 256 << 10
	// maxKept has room for that and one more read.
	maxKept = maxShown + 64<<10

	statusGone = websocket.StatusCode(4404) // the terminal that the page wants back has ended
	statusLost = websocket.StatusCode(4000) // from the page, when it gives up a connection that does not answer
)

var validScreen = regexp.MustCompile(`^[0-9a-f]{32}$`)

// screenKey names a terminal. Only the session that opened it can come back to it, at the same address.
type screenKey struct{ session, path, id string }

func screenKeyOf(r *http.Request) (screenKey, bool) {
	id := r.URL.Query().Get("id")
	return screenKey{currentSession(r).key, r.URL.Path, id}, validScreen.MatchString(id)
}

type screens struct {
	mu   sync.Mutex
	open map[screenKey]*screen
}

func (s *screens) add(key screenKey, t *screen) (remove func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open[key] != nil {
		return nil, false
	}
	if s.open == nil {
		s.open = map[screenKey]*screen{}
	}
	s.open[key] = t
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.open, key)
	}, true
}

func (s *screens) find(key screenKey) *screen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open[key]
}

// console is a system.Terminal.
type console interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
}

// screen is a terminal with its last output. At most one connection shows it at a time. The request that opened it stays
// until it ends, also without a connection, and with that request go the rights to it.
type screen struct {
	term console
	// input is held while something is written to the program, which can block until the terminal closes.
	input chan struct{}

	mu      sync.Mutex
	changed *sync.Cond
	kept    []byte
	end     int64 // how much output there was in all, so kept begins at end-len(kept)
	isOver  bool  // the program has ended, or has to: somebody has left for good, or nobody has come back in time
	viewer  *viewer
	losses  int
}

type viewer struct {
	at     int64 // how much of the output it has
	cancel context.CancelFunc
}

func newScreen(term console) *screen {
	t := &screen{term: term, input: make(chan struct{}, 1)}
	t.changed = sync.NewCond(&t.mu)
	return t
}

// follow keeps the output until the program ends or the terminal closes.
func (t *screen) follow() {
	buf := make([]byte, 32<<10)
	for {
		n, err := t.term.Read(buf)
		t.mu.Lock()
		t.kept = append(t.kept, buf[:n]...)
		if more := len(t.kept) - maxKept; more > 0 {
			t.kept = append(t.kept[:0], t.kept[more:]...)
		}
		t.end += int64(n)
		t.isOver = t.isOver || err != nil
		t.changed.Broadcast()
		for !t.isOver && t.viewer != nil && t.end-t.viewer.at > maxShown {
			t.changed.Wait()
		}
		isOver := t.isOver
		t.mu.Unlock()
		if isOver {
			return
		}
	}
}

func (t *screen) finish() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.isOver = true
	t.changed.Broadcast()
}

func (t *screen) wake() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.changed.Broadcast()
}

// waitForEnd returns when the program has ended or has to, or ctx is over.
func (t *screen) waitForEnd(ctx context.Context) {
	defer context.AfterFunc(ctx, t.wake)()
	t.mu.Lock()
	defer t.mu.Unlock()
	for !t.isOver && ctx.Err() == nil {
		t.changed.Wait()
	}
}

// attach takes the place of the connection before, which may not have noticed yet that it is lost.
func (t *screen) attach(at int64, cancel context.CancelFunc) *viewer {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.viewer != nil {
		t.viewer.cancel()
	}
	// Not from the oldest: what the program says next would push that out before it is sent.
	if start := t.end - min(int64(len(t.kept)), maxShown); at < start || at > t.end {
		at = start
	}
	t.viewer = &viewer{at, cancel}
	t.changed.Broadcast()
	return t.viewer
}

// detach ends the terminal after some time, or at once when somebody has left it for good.
func (t *screen) detach(v *viewer, hasLeft bool, within time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.viewer != v {
		return
	}
	t.viewer = nil
	t.isOver = t.isOver || hasLeft || within == 0
	t.losses++
	loss := t.losses
	t.changed.Broadcast()
	if !t.isOver {
		time.AfterFunc(within, func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.viewer == nil && t.losses == loss {
				t.isOver = true
				t.changed.Broadcast()
			}
		})
	}
}

// next waits for output that v does not have yet. There is none after the end, or when v is not shown any more.
func (t *screen) next(ctx context.Context, v *viewer) (output []byte, isOver bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for v.at == t.end && !t.isOver && t.viewer == v && ctx.Err() == nil {
		t.changed.Wait()
	}
	if t.viewer != v || ctx.Err() != nil {
		return nil, false
	}
	v.at = max(v.at, t.end-int64(len(t.kept))) // it never lags so much, but a mistake here would end the dashboard
	output = append(output, t.kept[len(t.kept)-int(t.end-v.at):]...)
	return output[:min(len(output), 32<<10)], t.isOver
}

func (t *screen) shown(v *viewer, size int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v.at += int64(size)
	t.changed.Broadcast()
}

// show sends the output until the connection or the terminal ends.
func (t *screen) show(ctx context.Context, conn *websocket.Conn, v *viewer) {
	defer context.AfterFunc(ctx, t.wake)()
	for {
		output, isOver := t.next(ctx, v)
		if len(output) == 0 {
			if isOver {
				conn.Close(websocket.StatusNormalClosure, "")
			}
			return
		}
		writeCtx, done := context.WithTimeout(ctx, writeTimeout)
		err := conn.Write(writeCtx, websocket.MessageBinary, output)
		done()
		if err != nil {
			return
		}
		t.shown(v, len(output))
	}
}

// listen passes on what somebody types. It says whether they have left, and not only lost the connection.
func (t *screen) listen(ctx, allowed context.Context, conn *websocket.Conn) (hasLeft bool) {
	for {
		m, err := readMessage(ctx, conn)
		if allowed.Err() != nil {
			return true
		}
		if err != nil {
			status := websocket.CloseStatus(err)
			return status != -1 && status != statusLost || isBroken(err)
		}
		switch m.Type {
		case "size":
			err = t.term.Resize(m.size())
		case "data":
			select {
			case t.input <- struct{}{}:
			case <-ctx.Done():
				return false
			}
			_, err = t.term.Write([]byte(m.Data))
			<-t.input
		}
		if err != nil {
			return true
		}
	}
}

// isBroken is about a message that no page of ours sends.
func isBroken(err error) bool {
	return errors.As(err, new(*json.SyntaxError)) || errors.As(err, new(*json.UnmarshalTypeError))
}

// watch connects somebody with a terminal, until one of the two ends, or allowed is over.
func (s *server) watch(allowed context.Context, conn *websocket.Conn, t *screen, at int64, within time.Duration) {
	// A context that is over cuts the connection. The page would take that for a lost one, and try again.
	ctx, cancel := context.WithCancel(context.WithoutCancel(allowed))
	defer cancel()
	defer context.AfterFunc(allowed, func() {
		conn.Close(statusGone, "")
		cancel()
	})()
	v := t.attach(at, cancel)
	if at >= 0 { // the page has to know where the output goes on
		raw, _ := json.Marshal(map[string]int64{"at": v.at})
		writeCtx, done := context.WithTimeout(ctx, writeTimeout)
		_ = conn.Write(writeCtx, websocket.MessageText, raw) // the next one fails too
		done()
	}
	left := make(chan bool, 1)
	go func() {
		defer cancel()
		left <- t.listen(ctx, allowed, conn)
	}()
	go func() {
		defer cancel()
		t.show(ctx, conn, v)
	}()
	go keepAlive(ctx, cancel, conn)
	<-ctx.Done()
	hasLeft := false
	select {
	case hasLeft = <-left:
	case <-time.After(time.Second): // it hangs in a program that does not read
	}
	t.detach(v, hasLeft, within)
}

// comeBack continues a terminal whose connection was lost.
func (s *server) comeBack(w http.ResponseWriter, r *http.Request) {
	key, _ := screenKeyOf(r)
	t := s.screens.find(key)
	conn, ctx, cancel, err := accept(w, r)
	if err != nil {
		return
	}
	defer cancel()
	defer conn.CloseNow()
	if t == nil {
		conn.Close(statusGone, "")
		return
	}
	first, ok := s.firstMessage(ctx, conn)
	if !ok {
		return
	}
	at, err := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
	if err != nil || at < 0 {
		at = 0
	}
	_ = t.term.Resize(first.size()) // it fails when the terminal has just ended, which show finds out
	s.watch(ctx, conn, t, at, s.keepFor)
}
