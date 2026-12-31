package traffic

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

// All projects share this program, and neither their visitors nor the programs in them can be trusted. So each project
// gets a part of it, whatever number of ports it has: with that it can only keep out its own visitors. Everything that a
// connection can take is bounded, so that all of them together fit into MemoryMax of vps-control-traffic.service.
type limits struct {
	conns, long, heads pot
	// perSecond is how many requests begin, and burst how many may do so at once.
	perSecond, burst float64
	headWithin       time.Duration
}

// pot is something that all share. One project gets at most most, and never more than what is still free. So several that
// want everything leave room for the others.
type pot struct{ total, most, used int }

func normalLimits() limits {
	return limits{
		conns: pot{total: 3000, most: 1000},
		// WebSockets and events stay open for hours. They must leave room for the other requests of the same project.
		long: pot{total: 2250, most: 750},
		// Few heads are this large, see largeHead.
		heads:     pot{total: 256, most: 64},
		perSecond: 2000, burst: 4000,
		headWithin: 10 * time.Second,
	}
}

const (
	largeHead, largeLines = 16 << 10, 100
	// mostHead is a little more than what Cloudflare lets through. More lines than that are too many for Go as well.
	mostHead, mostLines = 160 << 10, 500
	// sendBuffer is for what Linux keeps while the other side does not read. It takes twice that, from the memory of
	// whoever sends.
	sendBuffer = 16 << 10
	// atRefusal is how many visitors of one project are told at a time that there is no room. All others wait outside,
	// where they take no memory from here.
	atRefusal = 16
	// refusedWithin is for who does not even ask.
	refusedWithin = 2 * time.Second
	// refusalTakes slows down who asks again and again.
	refusalTakes = 100 * time.Millisecond
	// mostIdle are the connections to a project that wait for the next request.
	mostIdle = 32
)

const fullText = "Too many visitors at once. Try again in a moment"

var errFull = errors.New(fullText)

type room struct {
	mu sync.Mutex
	limits
}

// share is what one project has of the room.
type share struct {
	room               *room
	conns, long, heads int
	tokens             float64
	counted            time.Time // when tokens was right
	refusals           chan struct{}
	transport          *http.Transport // to all ports of the project
	ports              int             // that are open
}

func (r *room) share(behind, name string) *share {
	s := &share{room: r, tokens: r.burst, counted: time.Now(), refusals: make(chan struct{}, atRefusal)}
	s.transport = transportTo(s, behind, name)
	return s
}

func (s *share) take(p *pot, mine *int) bool {
	s.room.mu.Lock()
	defer s.room.mu.Unlock()
	if *mine >= min(p.most, p.total-p.used) {
		return false
	}
	*mine++
	p.used++
	return true
}

func (s *share) giveBack(p *pot, mine *int) {
	s.room.mu.Lock()
	defer s.room.mu.Unlock()
	*mine--
	p.used--
}

// mayBegin says whether one more request fits into this second.
func (s *share) mayBegin(now time.Time) bool {
	s.room.mu.Lock()
	defer s.room.mu.Unlock()
	s.tokens = min(s.room.burst, s.tokens+now.Sub(s.counted).Seconds()*s.room.perSecond)
	s.counted = now
	if s.tokens < 1 {
		return false
	}
	s.tokens--
	return true
}

// listener hands out connections that count for a project.
type listener struct {
	net.Listener
	share *share
}

func (l listener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	s := l.share
	m := &meter{Conn: conn, share: s, isHead: true, isVisitor: true}
	m.shrink()
	if s.take(&s.room.conns, &s.conns) {
		return m, nil
	}
	s.refusals <- struct{}{} // nobody else is let in until then
	if s.take(&s.room.conns, &s.conns) {
		<-s.refusals
		return m, nil
	}
	m.isRefused = true
	m.mu.Lock()
	defer m.mu.Unlock()
	m.slow = time.AfterFunc(refusedWithin, func() { m.Conn.Close() })
	return m, nil
}

// meter is a connection from a visitor or to a project. It looks after the heads of requests and answers: Go keeps them
// in memory while they come in.
type meter struct {
	net.Conn
	share     *share
	isVisitor bool
	isRefused bool // only gets to hear that there is no room

	mu       sync.Mutex
	isHead   bool // comes next
	head     int  // bytes of it so far, and lines
	lines    int
	isBlank  bool   // the line that has begun
	rest     []byte // came after the head
	isLarge  bool
	isClosed bool
	slow     *time.Timer
}

func (m *meter) shrink() {
	if conn, ok := m.Conn.(*net.UnixConn); ok {
		_ = conn.SetWriteBuffer(sendBuffer)
	}
}

func (m *meter) Read(p []byte) (int, error) {
	n, err := m.next(p)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.isHead || n == 0 {
		return n, err
	}
	// A connection may wait for its first request, or the next one. But what has begun has to come.
	if m.isVisitor && m.slow == nil && !m.isClosed {
		m.slow = time.AfterFunc(m.share.room.headWithin, func() { m.Conn.Close() })
	}
	if end := m.headIn(p[:n]); end < n {
		m.rest = append([]byte(nil), p[end:n]...)
		n = end
	}
	if m.lines > mostLines {
		m.refuse("431 Request Header Fields Too Large", "Too many headers")
		return 0, errors.New("Too many headers")
	}
	if m.isLarge || m.head <= largeHead && m.lines <= largeLines {
		return n, err
	}
	if m.isClosed || m.isRefused || !m.share.take(&m.share.room.heads, &m.share.heads) {
		m.refuse("503 Service Unavailable", fullText)
		return 0, errFull
	}
	m.isLarge = true
	return n, err
}

// next is what headIn has left over, or what comes in.
func (m *meter) next(p []byte) (int, error) {
	m.mu.Lock()
	if len(m.rest) > 0 {
		defer m.mu.Unlock()
		n := copy(p, m.rest)
		if m.rest = m.rest[n:]; len(m.rest) == 0 {
			m.rest = nil
		}
		return n, nil
	}
	m.mu.Unlock()
	return m.Conn.Read(p)
}

// headIn measures the head, and returns where it ends in p. Many short lines take far more memory than their bytes.
func (m *meter) headIn(p []byte) int {
	for i, c := range p {
		m.head++
		switch c {
		case '\r':
		case '\n':
			if m.isBlank {
				m.isHead = false
				return i + 1
			}
			m.lines++
			m.isBlank = true
		default:
			m.isBlank = false
		}
	}
	return len(p)
}

// refuse answers a visitor before the server knows what the request is.
func (m *meter) refuse(status, text string) {
	if m.isVisitor {
		_ = m.Conn.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = fmt.Fprintf(m.Conn, "HTTP/1.1 %s\r\nContent-Type: text/plain\r\nRetry-After: 5\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s\n", status, len(text)+1, text)
	}
}

// expectHead is called when what comes next is a head, and hasHead when it is there. A large one of a visitor counts until
// the next one.
func (m *meter) expectHead() {
	m.free()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.isHead, m.head, m.lines, m.isBlank = true, 0, 0, false
}

func (m *meter) hasHead() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.isHead = false
	m.stopTimer()
}

// handOver is hasHead for an answer. Its connection can be in use again before the visitor has got everything, so a large
// head counts for the request from here on.
func (m *meter) handOver() (isLarge bool) {
	m.hasHead()
	m.mu.Lock()
	defer m.mu.Unlock()
	isLarge, m.isLarge = m.isLarge, false
	return isLarge
}

func (m *meter) stopTimer() {
	if m.slow != nil {
		m.slow.Stop()
		m.slow = nil
	}
}

func (m *meter) free() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopTimer()
	if m.isLarge {
		m.isLarge = false
		m.share.giveBack(&m.share.room.heads, &m.share.heads)
	}
}

func (m *meter) Close() error {
	err := m.Conn.Close()
	m.free()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.isClosed {
		return err
	}
	m.isClosed = true
	switch {
	case m.isRefused:
		<-m.share.refusals
	case m.isVisitor:
		m.share.giveBack(&m.share.room.conns, &m.share.conns)
	}
	return err
}

// CloseRead is for the end of the server, see handover.
func (m *meter) CloseRead() error {
	if half, ok := m.Conn.(interface{ CloseRead() error }); ok {
		return half.CloseRead()
	}
	return nil
}

// CloseWrite is for WebSockets, see connection.
func (m *meter) CloseWrite() error {
	if half, ok := m.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return m.Close()
}

type meterKey struct{}

// watch has a server tell the meters of its connections what comes next.
func watch(server *http.Server) {
	server.ConnContext = func(ctx context.Context, conn net.Conn) context.Context {
		return context.WithValue(ctx, meterKey{}, conn)
	}
	server.ConnState = func(conn net.Conn, state http.ConnState) {
		if m, ok := conn.(*meter); ok && state == http.StateIdle {
			m.expectHead()
		}
	}
}

// guard lets a request through when there is room for it.
func (s *share) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, _ := r.Context().Value(meterKey{}).(*meter)
		if m != nil {
			m.hasHead()
		}
		if m != nil && m.isRefused {
			sayFull(w)
			return
		}
		if !s.mayBegin(time.Now()) {
			select {
			case <-r.Context().Done():
			case <-time.After(refusalTakes):
			}
			sayFull(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sayFull(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	w.Header().Set("Connection", "close")
	http.Error(w, fullText, http.StatusServiceUnavailable)
}
