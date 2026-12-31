package handover

import (
	"errors"
	"net"
	"os"
	"sync"
	"time"
)

// drainsWithin is enough to read what has already come.
const drainsWithin = 10 * time.Millisecond

// visitor is a connection that ends without losing a request. http.Server.Shutdown closes one that it takes for idle, also
// when a request has just come in, and then the visitor gets no answer.
type visitor struct {
	net.Conn

	mu        sync.Mutex
	isWaiting bool // for a request
	isLeaving bool
}

type visitors struct{ net.Listener }

func (l visitors) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &visitor{Conn: conn, isWaiting: true}, nil
}

func (v *visitor) Read(p []byte) (int, error) {
	if !v.hasToEnd() {
		n, err := v.Conn.Read(p)
		if n > 0 || !errors.Is(err, os.ErrDeadlineExceeded) || !v.hasToEnd() {
			return v.got(n), err
		}
	}
	// Only this goroutine reads, so nothing gets lost between the steps. First comes what is already there.
	_ = v.Conn.SetReadDeadline(time.Now().Add(drainsWithin))
	n, err := v.Conn.Read(p)
	if n == 0 && errors.Is(err, os.ErrDeadlineExceeded) {
		// From here on, the other side cannot send, and notices that. What came in the last moment can still be read.
		if half, ok := v.Conn.(interface{ CloseRead() error }); ok {
			_ = half.CloseRead()
			_ = v.Conn.SetReadDeadline(time.Now().Add(drainsWithin))
			n, err = v.Conn.Read(p)
		}
	}
	return v.got(n), err
}

// hasToEnd is true when the connection only waits, and the server is leaving.
func (v *visitor) hasToEnd() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.isWaiting && v.isLeaving
}

func (v *visitor) got(n int) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if n > 0 && v.isWaiting {
		v.isWaiting = false
		if v.isLeaving {
			_ = v.Conn.SetReadDeadline(time.Time{}) // the one of leave
		}
	}
	return n
}

func (v *visitor) wait() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.isWaiting = true
}

// leave ends the connection as soon as no request is on its way.
func (v *visitor) leave() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.isWaiting && !v.isLeaving {
		_ = v.Conn.SetReadDeadline(time.Now()) // wakes Read
	}
	v.isLeaving = true
}

// CloseWrite is for WebSockets: nothing more comes from here, but the other side may still send.
func (v *visitor) CloseWrite() error {
	if half, ok := v.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return v.Close()
}
