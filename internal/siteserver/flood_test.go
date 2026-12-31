package siteserver

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Visitors who read slowly or not at all can only keep out others from the same site.
func TestAFloodHurtsOnlyItsSite(t *testing.T) {
	public := t.TempDir()
	sockets, err := os.MkdirTemp("", "s") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockets)
	film := bytes.Repeat([]byte("film"), 4<<20)
	for _, name := range []string{"bad", "good"} {
		files := filepath.Join(public, name, "1", FilesFolder)
		_ = os.MkdirAll(files, 0o750)
		for path, content := range map[string][]byte{filepath.Join(public, name, LiveFile): []byte(`{"deployment":1}`),
			filepath.Join(files, "index.html"): []byte("hello"), filepath.Join(files, "film.mp4"): film, filepath.Join(files, "404.html"): film} {
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	ready, ended := make(chan struct{}), make(chan error, 1)
	go func() { ended <- Serve(ctx, public, sockets, nil, func() { close(ready) }) }()
	<-ready
	defer func() { cancel(); <-ended }()

	open := func(site, path string) net.Conn {
		t.Helper()
		conn, err := net.Dial("unix", filepath.Join(sockets, site+".sock"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
		fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", path)
		return conn
	}
	answer := func(conn io.Reader) (int, []byte) {
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			return 0, []byte(err.Error())
		}
		body, err := io.ReadAll(res.Body)
		if err != nil {
			return 0, []byte(err.Error())
		}
		return res.StatusCode, body
	}

	// Two normal downloads began before the flood, and take longer than it.
	type result struct {
		status int
		body   []byte
	}
	downloads := make(chan result, 2)
	for _, site := range []string{"bad", "good"} {
		conn := open(site, "/film.mp4")
		go func() {
			status, body := answer(slowly{conn})
			downloads <- result{status, body}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	var flood []net.Conn
	for i := range 499 {
		flood = append(flood, open("bad", []string{"/film.mp4", "/missing"}[i%2])) // and nobody reads
	}
	status, body := 0, []byte(nil)
	for end := time.Now().Add(10 * time.Second); status != 503 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		status, body = answer(open("bad", "/"))
	}
	if status != 503 || !strings.Contains(string(body), "Too many visitors") {
		t.Errorf("a site that is full: %d %.100q", status, body)
	}
	for range 20 {
		start := time.Now()
		if status, body := answer(open("good", "/")); status != 200 || string(body) != "hello" || time.Since(start) > 2*time.Second {
			t.Fatalf("the other site: %d %.100q after %v", status, body, time.Since(start))
		}
	}
	if status, body := answer(open("good", "/missing")); status != 404 || !bytes.Equal(body, film) {
		t.Errorf("a large page for what is missing: %d, %d bytes", status, len(body))
	}
	for range 2 {
		if got := <-downloads; got.status != 200 || !bytes.Equal(got.body, film) {
			t.Errorf("a normal download: %d, %d bytes", got.status, len(got.body))
		}
	}
	for _, conn := range flood {
		conn.Close()
	}
	for end := time.Now().Add(10 * time.Second); status != 200 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		status, body = answer(open("bad", "/"))
	}
	if status != 200 {
		t.Errorf("after the flood: %d %.100q", status, body)
	}
}

// slowly takes about two seconds for the film.
type slowly struct{ io.Reader }

func (s slowly) Read(p []byte) (int, error) {
	time.Sleep(500 * time.Microsecond)
	return s.Reader.Read(p)
}
