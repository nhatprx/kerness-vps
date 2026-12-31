package siteserver

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-control/internal/handover"
	"vps-control/internal/traffic"
	"vps-control/internal/unixtest"
)

func TestCaching(t *testing.T) {
	for name, forever := range map[string]bool{
		"/assets/index-B7f_x2Qa.js": true, "/en/assets/index-D4f-_x9Z.css": true, "/_astro/hoisted.B7f.js": true, "/static/js/main.3f9a1c02.js": true, "/static/js/2.3f9a1c02.chunk.js": true,
		"/index.html": false, "/index-B7f_x2Qa.js": false, "/assets/main-overview.css": false, "/assets/photo-20260101.jpg": false, "/assets/Overview.png": false,
		"/report.20260101.pdf": false, "/x/_astro/a.js": false, "/assets/hero-iPhone15.png": false, "/assets/hero-15iPhone.jpg": false, "/assets/player-Version2.js": false,
	} {
		if got := strings.Contains(caching(name), "immutable"); got != forever {
			t.Errorf("%s is kept for ever: %v", name, got)
		}
	}
}

func TestServerFollowsTheFolders(t *testing.T) {
	public := t.TempDir()
	sockets, err := os.MkdirTemp("", "s") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockets)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error)
	go func() { ended <- Serve(ctx, public, sockets, nil, nil) }()
	socket := filepath.Join(sockets, "blog.sock")
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) { return net.Dial("unix", socket) }}}
	wait := func(want bool) {
		t.Helper()
		for range 50 {
			res, err := client.Get("http://x/")
			if err == nil {
				res.Body.Close()
			}
			if (err == nil) == want {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("never became %v", want)
	}
	_ = os.Mkdir(filepath.Join(public, "blog"), 0o750)
	wait(true)
	if info, err := os.Stat(socket); err != nil || !unixtest.HasMode(info, 0o660) {
		t.Errorf("%v, %v", info, err)
	}
	_ = os.Remove(filepath.Join(public, "blog"))
	wait(false)
	cancel()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

// An update starts the new server next to the old one. No visitor may notice.
func TestTwoServersTakeTurns(t *testing.T) {
	public := t.TempDir()
	sockets, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockets)
	for file, content := range map[string]string{LiveFile: `{"deployment":1}`, "1/" + FilesFolder + "/index.html": "hello"} {
		path := filepath.Join(public, "blog", file)
		_ = os.MkdirAll(filepath.Dir(path), 0o750)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	socket := filepath.Join(sockets, "blog.sock")
	start := func() (stop func()) {
		ctx, cancel := context.WithCancel(context.Background())
		ready, ended := make(chan struct{}), make(chan error, 1)
		go func() { ended <- serve(ctx, public, sockets, nil, traffic.RoomForSites(1e6), func() { close(ready) }) }()
		select {
		case <-ready:
		case err := <-ended:
			t.Fatal(err)
		}
		return func() {
			cancel()
			if err := <-ended; err != nil {
				t.Error(err)
			}
		}
	}
	stop := start()

	// Somebody loads something large all the time that the servers change.
	large, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer large.Close()
	if _, err := io.WriteString(large, "GET / HTTP/1.1\r\n"); err != nil {
		t.Fatal(err)
	}

	var visits, lost atomic.Int64
	end := make(chan struct{})
	var visitors sync.WaitGroup
	for i := range 6 {
		visitors.Go(func() {
			// Half of them come with a new connection each, as cloudflared does it when it has none.
			client := http.Client{Transport: &http.Transport{DisableKeepAlives: i%2 == 0, DialContext: func(context.Context, string, string) (net.Conn, error) { return net.Dial("unix", socket) }}}
			for {
				select {
				case <-end:
					return
				default:
				}
				res, err := client.Get("http://x/")
				visits.Add(1)
				if err != nil {
					lost.Add(1)
					t.Log(err)
					continue
				}
				body, err := io.ReadAll(res.Body)
				res.Body.Close()
				if err != nil || string(body) != "hello" {
					lost.Add(1)
					t.Logf("%d %q %v", res.StatusCode, body, err)
				}
			}
		})
	}
	time.AfterFunc(100*time.Millisecond, func() { _, _ = io.WriteString(large, "Host: x\r\nConnection: close\r\n\r\n") })
	// Enough of them have to come while the servers change, also on a computer that is busy.
	more := func() {
		t.Helper()
		enough := visits.Load() + 30
		for wait := time.Now().Add(20 * time.Second); visits.Load() < enough; time.Sleep(time.Millisecond) {
			if time.Now().After(wait) {
				t.Fatal("the visitors get no answers")
			}
		}
	}
	for range 3 {
		more()
		next := start()
		more()
		stop()
		stop = next
	}
	if answer, err := io.ReadAll(large); err != nil || !strings.HasSuffix(string(answer), "hello") {
		t.Errorf("the slow visitor got %q, %v", answer, err)
	}
	close(end)
	visitors.Wait()
	if lost.Load() > 0 || visits.Load() < 100 {
		t.Errorf("%d of %d visits were lost", lost.Load(), visits.Load())
	}
	stop()
	if _, err := os.Lstat(socket); err == nil {
		t.Error("the last one leaves its socket behind")
	}
}

// The server of version 1.0.0 deletes the socket of its site when it ends, whoever it belongs to by then.
func TestSocketComesBack(t *testing.T) {
	public := t.TempDir()
	sockets, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockets)
	if err := os.Mkdir(filepath.Join(public, "blog"), 0o750); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(sockets, "blog.sock")
	ctx, cancel := context.WithCancel(t.Context())
	ready, ended := make(chan struct{}), make(chan error, 1)
	go func() { ended <- Serve(ctx, public, sockets, nil, func() { close(ready) }) }()
	<-ready
	comesBack := func(what string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !handover.Answers(socket); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: nobody answers", what)
			}
		}
	}
	if err := os.Remove(socket); err != nil {
		t.Fatal(err)
	}
	comesBack("deleted")
	dead, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket + ".x", Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	dead.SetUnlinkOnClose(false)
	dead.Close()
	if err := os.Rename(socket+".x", socket); err != nil {
		t.Fatal(err)
	}
	comesBack("left over from a server that has crashed")
	cancel()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}
