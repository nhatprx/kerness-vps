package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func serveInTime(t *testing.T, within time.Duration, handler http.HandlerFunc) (dial func() net.Conn) {
	t.Helper()
	srv := httptest.NewServer(inTime(handler, within))
	t.Cleanup(srv.Close)
	return func() net.Conn {
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		return conn
	}
}

const posted = "POST / HTTP/1.1\r\nHost: dashboard\r\nContent-Length: 1000\r\n\r\n"

// It must also end for a handler that has refused the request without a look at the body, and for one byte after the other.
func TestABodyThatDoesNotComeEnds(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"read":    func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) },
		"refused": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) },
	} {
		const within = 1500 * time.Millisecond
		conn := serveInTime(t, within, handler)()
		_, _ = io.WriteString(conn, posted)
		go func() {
			for err := error(nil); err == nil; time.Sleep(100 * time.Millisecond) {
				_, err = io.WriteString(conn, "x")
			}
		}()
		began := time.Now()
		_, _ = io.Copy(io.Discard, conn)
		if took := time.Since(began); took > within+1100*time.Millisecond { // the server itself waits for 500 ms at the end
			t.Errorf("%s: open for %s", name, took)
		}
	}
}

// Agent Pool takes a long time for its answers, also between two parts of a question.
func TestOnlyWaitingForTheBodyCounts(t *testing.T) {
	const within = 300 * time.Millisecond
	dial := serveInTime(t, within, func(w http.ResponseWriter, r *http.Request) {
		part := make([]byte, 500)
		for range 2 {
			if _, err := io.ReadFull(r.Body, part); err != nil {
				t.Error(err)
			}
			time.Sleep(2 * within)
		}
		_, _ = io.WriteString(w, "begun ")
		_ = http.NewResponseController(w).Flush()
		time.Sleep(2 * within)
		if err := r.Context().Err(); err != nil {
			t.Error("the request ended during the answer: ", err)
		}
		_, _ = io.WriteString(w, "done")
	})
	conn := dial()
	answers := bufio.NewReader(conn)
	for range 2 { // the second one is on the same connection
		_, _ = io.WriteString(conn, posted+strings.Repeat("x", 1000))
		res, err := http.ReadResponse(answers, nil)
		if err != nil {
			t.Fatal(err)
		}
		if text, err := io.ReadAll(res.Body); string(text) != "begun done" {
			t.Errorf("%q, %v", text, err)
		}
	}
}

// A phone with a bad connection sends for longer than bodyWithin.
func TestASlowBodyThatGoesOnIsRead(t *testing.T) {
	const within = 300 * time.Millisecond
	got := make(chan int64, 1)
	conn := serveInTime(t, within, func(_ http.ResponseWriter, r *http.Request) {
		size, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			t.Error(err)
		}
		got <- size
	})()
	_, _ = io.WriteString(conn, strings.Replace(posted, "1000", "8000", 1))
	for range 8 { // 10 KB in a second
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(conn, strings.Repeat("x", 1000))
	}
	if size := <-got; size != 8000 {
		t.Error(size)
	}
}

type deadlines struct {
	*httptest.ResponseRecorder
	count int
}

func (d *deadlines) SetReadDeadline(time.Time) error { d.count++; return nil }

// A proxy can go on reading after the handler has returned. By then the connection may belong to the next request.
func TestNoDeadlineAfterTheHandler(t *testing.T) {
	var late io.Reader
	w := &deadlines{ResponseRecorder: httptest.NewRecorder()}
	r := httptest.NewRequest("POST", "/", strings.NewReader("some text"))
	inTime(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { late = r.Body }), time.Minute).ServeHTTP(w, r)
	before := w.count
	if text, err := io.ReadAll(late); string(text) != "some text" || err != nil {
		t.Errorf("%q, %v", text, err)
	}
	if before == 0 || w.count != before {
		t.Errorf("%d deadlines during the handler, %d after it", before, w.count-before)
	}
}
