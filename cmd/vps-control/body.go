package main

import (
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	// bodyWithin is how long a request may keep the dashboard waiting for its body. Each second more takes bodyRate bytes,
	// so that also a slow phone can send something long to Agent Pool.
	bodyWithin = 30 * time.Second
	bodyRate   = 4 << 10
	// The usual megabyte of headers would wait in memory for as long as the body. Agent Pool takes only 16 KB.
	mostHeaders = 64 << 10
)

// inTime gives up a request whose body does not come. The ReadTimeout of http.Server is no help: it would also end a long
// answer, because the server goes on reading during that to notice when the other side leaves.
func inTime(next http.Handler, within time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody {
			next.ServeHTTP(w, r)
			return
		}
		b := &body{ReadCloser: r.Body, conn: http.NewResponseController(w), left: within}
		_ = b.conn.SetReadDeadline(time.Now().Add(within))
		// A copy, because the server looks at its own request to find out whether the body was read to the end.
		mine := r.WithContext(r.Context())
		mine.Body = b
		next.ServeHTTP(w, mine)
		b.wait(within, true) // the server reads some of the rest
	})
}

type body struct {
	io.ReadCloser
	conn   *http.ResponseController
	left   time.Duration // only the time counts that somebody waits here, not what Agent Pool needs in between
	mu     sync.Mutex
	isOver bool // it was read to the end, did not come in time, or the handler has returned
}

// wait sets the deadline. After the last time the connection may already belong to the next request, and a proxy can
// still read here.
func (b *body) wait(d time.Duration, isLast bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.isOver {
		_ = b.conn.SetReadDeadline(time.Now().Add(d))
	}
	b.isOver = b.isOver || isLast
}

func (b *body) Read(p []byte) (int, error) {
	began := time.Now()
	b.wait(b.left, false)
	size, err := b.ReadCloser.Read(p)
	b.left += time.Duration(size)*time.Second/bodyRate - time.Since(began)
	if err != nil {
		b.mu.Lock()
		defer b.mu.Unlock()
		if err == io.EOF && !b.isOver {
			_ = b.conn.SetReadDeadline(time.Time{})
		}
		b.isOver = true
	}
	return size, err
}
