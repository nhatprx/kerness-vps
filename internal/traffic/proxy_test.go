package traffic

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vps-control/internal/unixtest"
)

// vps has the sockets of projects in one folder and those of the proxy in another one.
type vps struct {
	t                      *testing.T
	behind, folder, counts string
	most                   limits
}

func newVPS(t *testing.T) vps {
	t.Helper()
	top, err := os.MkdirTemp("", "t") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(top) })
	v := vps{t, filepath.Join(top, "a"), filepath.Join(top, "b"), filepath.Join(top, "b", "counts"), normalLimits()}
	if err := os.Mkdir(v.behind, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(v.folder, 0o700); err != nil {
		t.Fatal(err)
	}
	return v
}

// app answers as a project does.
func (v vps) app(file string, handler http.Handler) (stop func()) {
	v.t.Helper()
	listener, err := net.Listen("unix", filepath.Join(v.behind, file))
	if err != nil {
		v.t.Fatal(err)
	}
	srv := &http.Server{Handler: handler, ErrorLog: log.New(io.Discard, "", 0)}
	go srv.Serve(listener)
	stop = func() { srv.Close() }
	v.t.Cleanup(stop)
	return stop
}

// proxy starts the proxy, and returns when it answers.
func (v vps) proxy() (stop func()) {
	v.t.Helper()
	counter := NewCounter(v.counts)
	counting, end := context.WithCancel(context.Background())
	written := make(chan struct{})
	go func() { defer close(written); counter.Run(counting) }()
	ctx, cancel := context.WithCancel(context.Background())
	ready, ended := make(chan struct{}), make(chan error, 1)
	go func() { ended <- serve(ctx, v.behind, v.folder, counter, v.most, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-ended:
		v.t.Fatal(err)
	}
	return sync.OnceFunc(func() {
		cancel()
		if err := <-ended; err != nil {
			v.t.Error(err)
		}
		end()
		<-written
	})
}

func (v vps) dial(file string) net.Conn {
	v.t.Helper()
	conn, err := net.Dial("unix", filepath.Join(v.folder, file))
	if err != nil {
		v.t.Fatal(err)
	}
	v.t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	return conn
}

func (v vps) client(file string) *http.Client {
	transport := &http.Transport{DisableCompression: true, DialContext: func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("unix", filepath.Join(v.folder, file))
	}}
	v.t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// counted puts all files together.
func (v vps) counted() map[Target]Count {
	v.t.Helper()
	files, err := filepath.Glob(filepath.Join(v.counts, "*.json"))
	if err != nil {
		v.t.Fatal(err)
	}
	all := map[Target]Count{}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			v.t.Fatal(err)
		}
		var m Minute
		if err := json.Unmarshal(raw, &m); err != nil {
			v.t.Fatal(err)
		}
		for _, one := range m.Counts {
			sum := all[one.Target]
			sum.Target = one.Target
			sum.Requests += one.Requests
			for i := range one.Status {
				sum.Status[i] += one.Status[i]
			}
			sum.In, sum.Out = sum.In+one.In, sum.Out+one.Out
			sum.Visitors.Merge(one.Visitors)
			all[one.Target] = sum
		}
	}
	return all
}

var shop = Target{Kind: OfProject, Name: "shop", Port: 3000}

// raw sends the same bytes to the app and to the proxy, and returns what the app saw and what came back.
func TestTheAppDoesNotNotice(t *testing.T) {
	v := newVPS(t)
	// The app writes down every byte of the head, and answers with an unusual one.
	listener, err := net.Listen("unix", filepath.Join(v.behind, "shop.3000.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	heads := make(chan http.Header, 10)
	lines := make(chan string, 10)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				line, _ := reader.ReadString('\n')
				head := http.Header{}
				for {
					text, err := reader.ReadString('\n')
					if err != nil || text == "\r\n" {
						break
					}
					name, value, _ := strings.Cut(strings.TrimSpace(text), ": ")
					head[name] = append(head[name], value)
				}
				if line == "" {
					return
				}
				lines <- line
				heads <- head
				fmt.Fprint(conn, "HTTP/1.1 201 Created\r\nSet-Cookie: a=1\r\nSet-Cookie: b=2\r\nX-Own: yes\r\nContent-Encoding: br\r\nContent-Length: 3\r\n\r\nabc")
			}()
		}
	}()
	defer v.proxy()()
	conn := v.dial("shop.3000.sock")
	fmt.Fprint(conn, "GET //a%2Fb/../c?x=1;y=%zz&z HTTP/1.1\r\nHost: shop.example.com\r\nUser-Agent: \r\nCf-Connecting-Ip: 203.0.113.9\r\nX-Forwarded-For: 203.0.113.9\r\n"+
		"X-Forwarded-Proto: https\r\nX-Forwarded-Host: other\r\nForwarded: for=x\r\nAccept-Encoding: br\r\nCookie: k=v\r\nX-Two: 1\r\nX-Two: 2\r\n\r\n")
	if got := <-lines; got != "GET //a%2Fb/../c?x=1;y=%zz&z HTTP/1.1\r\n" {
		t.Errorf("the app gets %q", got)
	}
	want := http.Header{"Host": {"shop.example.com"}, "Cf-Connecting-Ip": {"203.0.113.9"}, "X-Forwarded-For": {"203.0.113.9"}, "X-Forwarded-Proto": {"https"}, "X-Forwarded-Host": {"other"},
		"Forwarded": {"for=x"}, "Accept-Encoding": {"br"}, "Cookie": {"k=v"}, "X-Two": {"1", "2"}}
	got := <-heads
	delete(got, "User-Agent") // empty, and so is the one without
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the app gets %q", got)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil || string(body) != "abc" || res.StatusCode != 201 || res.ContentLength != 3 {
		t.Errorf("%d %q %v", res.StatusCode, body, err)
	}
	if want := (http.Header{"Set-Cookie": {"a=1", "b=2"}, "X-Own": {"yes"}, "Content-Encoding": {"br"}, "Content-Length": {"3"}}); !reflect.DeepEqual(res.Header, want) {
		t.Errorf("the visitor gets %q", res.Header)
	}
}

func TestProxyPassesEverythingOn(t *testing.T) {
	v := newVPS(t)
	hold := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: 1\n\n")
		w.(http.Flusher).Flush()
		<-hold
		fmt.Fprint(w, "data: 2\n\n")
	})
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		hash := sha256.New()
		n, err := io.Copy(hash, r.Body)
		fmt.Fprintf(w, "%d %x %v %d", n, hash.Sum(nil), err, r.ContentLength)
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) { // answers while it still reads
		control := http.NewResponseController(w)
		_ = control.EnableFullDuplex()
		w.WriteHeader(200)
		_ = control.Flush()
		buffer := make([]byte, 100)
		for {
			n, err := r.Body.Read(buffer)
			_, _ = w.Write(buffer[:n])
			_ = control.Flush()
			if err != nil {
				return
			}
		}
	})
	mux.HandleFunc("/refuse", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "too large", 413) })
	mux.HandleFunc("/hint", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", "</a.css>; rel=preload")
		w.WriteHeader(103)
		w.WriteHeader(204)
	})
	mux.HandleFunc("/break", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		fmt.Fprint(w, "half")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	mux.HandleFunc("/socket", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"own"}, InsecureSkipVerify: true})
		if err != nil {
			return
		}
		for {
			kind, text, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			_ = conn.Write(r.Context(), kind, append([]byte("got "), text...))
		}
	})
	v.app("shop.3000.sock", mux)
	stop := v.proxy()
	defer stop()
	client := v.client("shop.3000.sock")

	res, err := client.Get("http://x/events")
	if err != nil {
		t.Fatal(err)
	}
	events := bufio.NewReader(res.Body)
	if line, err := events.ReadString('\n'); line != "data: 1\n" { // before the app has ended
		t.Errorf("%q %v", line, err)
	}
	close(hold)
	if rest, _ := io.ReadAll(events); string(rest) != "\ndata: 2\n\n" {
		t.Errorf("%q", rest)
	}

	large := bytes.Repeat([]byte("0123456789abcdef"), 4<<20) // 64 MB
	for _, length := range []int64{int64(len(large)), -1} {
		req, _ := http.NewRequest("POST", "http://x/upload", io.MultiReader(bytes.NewReader(large)))
		req.ContentLength = length
		res, err = client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(res.Body)
		if want := fmt.Sprintf("%d %x <nil> %d", len(large), sha256.Sum256(large), length); string(text) != want {
			t.Errorf("%s, want %s", text, want)
		}
	}

	reader, writer := io.Pipe()
	req, _ := http.NewRequest("POST", "http://x/echo", reader)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"one", "two"} {
		fmt.Fprint(writer, word)
		buffer := make([]byte, 3)
		if _, err := io.ReadFull(res.Body, buffer); err != nil || string(buffer) != word {
			t.Errorf("%q %v", buffer, err)
		}
	}
	writer.Close()

	res, err = client.Post("http://x/refuse", "", bytes.NewReader(large[:1<<20]))
	if err != nil || res.StatusCode != 413 {
		t.Errorf("%v %v", res, err)
	}
	res, err = client.Get("http://x/hint")
	if err != nil || res.StatusCode != 204 {
		t.Errorf("%v %v", res, err)
	}
	if res, err = client.Get("http://x/break"); err == nil {
		if text, err := io.ReadAll(res.Body); err == nil {
			t.Errorf("a broken answer looks complete: %q", text)
		}
	}

	conn, res, err := websocket.Dial(t.Context(), "ws://x/socket", &websocket.DialOptions{HTTPClient: client, Subprotocols: []string{"own"}})
	if err != nil {
		t.Fatal(err)
	}
	if conn.Subprotocol() != "own" || res.StatusCode != 101 {
		t.Errorf("%v", res)
	}
	for range 3 {
		if err := conn.Write(t.Context(), websocket.MessageText, []byte("hi")); err != nil {
			t.Fatal(err)
		}
		if _, text, err := conn.Read(t.Context()); err != nil || string(text) != "got hi" {
			t.Errorf("%q %v", text, err)
		}
	}
	conn.Close(websocket.StatusNormalClosure, "")
	stop()
	got := v.counted()[shop]
	if got.Requests != 8 || got.Status != [6]int64{0, 1, 6, 0, 1, 0} {
		t.Errorf("counted %+v", got)
	}
	if got.In < 2*int64(len(large)) || got.In > 2*int64(len(large))+3<<20 || got.Out < 200 {
		t.Errorf("%d bytes in and %d out", got.In, got.Out)
	}
}

func TestAnAppThatDoesNotAnswer(t *testing.T) {
	v := newVPS(t)
	stopApp := v.app("shop.3000.sock", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "hello") }))
	stop := v.proxy()
	defer stop()
	client := v.client("shop.3000.sock")
	get := func() (string, error) {
		req, _ := http.NewRequest("GET", "http://x/", nil)
		req.Header.Set("CF-Connecting-IP", "203.0.113.9")
		res, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		text, err := io.ReadAll(res.Body)
		return string(text), err
	}
	if text, err := get(); text != "hello" {
		t.Fatalf("%q %v", text, err)
	}
	stopApp()
	if text, err := get(); err == nil {
		t.Errorf("without the app there is %q", text) // cloudflared has to see the same as without the proxy
	}
	time.Sleep(700 * time.Millisecond) // it looks at the folder again, where the socket is gone
	_ = os.Remove(filepath.Join(v.behind, "shop.3000.sock"))
	v.app("shop.3000.sock", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "again") }))
	if text, err := get(); text != "again" {
		t.Errorf("after a restart of the project: %q %v", text, err)
	}
	stop()
	got := v.counted()[shop]
	// Go tries a request again when the connection ends without an answer.
	if got.Status[2] != 2 || got.Status[5] < 1 || got.Visitors.Estimate() != 1 {
		t.Errorf("counted %+v", got)
	}
}

// fixSecret keeps chance out of a test: two visitors sometimes look like one, with six of them in 15 of 1000 runs.
func fixSecret(t *testing.T, folder string) {
	t.Helper()
	if err := os.Mkdir(folder, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("salt-%d", time.Now().Unix()/86400)), bytes.Repeat([]byte{1}, 32), 0o600); err != nil {
		t.Fatal(err)
	}
}

// An update starts the new proxy next to the old one. No visitor may notice, and nobody is counted twice or not at all.
func TestTwoProxiesTakeTurns(t *testing.T) {
	v := newVPS(t)
	v.most.perSecond, v.most.burst = 1e6, 1e6
	fixSecret(t, v.counts)
	var asked atomic.Int64
	v.app("shop.3000.sock", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { asked.Add(1); fmt.Fprint(w, "hello") }))
	stop := v.proxy()
	if info, err := os.Stat(filepath.Join(v.folder, "shop.3000.sock")); err != nil || !unixtest.HasMode(info, 0o660) {
		t.Errorf("%v, %v", info, err)
	}
	var visits, lost atomic.Int64
	end := make(chan struct{})
	var visitors sync.WaitGroup
	for i := range 6 {
		visitors.Go(func() {
			client := v.client("shop.3000.sock")
			client.Transport.(*http.Transport).DisableKeepAlives = i%2 == 0
			for {
				select {
				case <-end:
					return
				default:
				}
				visits.Add(1)
				req, _ := http.NewRequest("GET", "http://x/", nil)
				req.Header.Set("CF-Connecting-IP", fmt.Sprintf("203.0.113.%d", i))
				res, err := client.Do(req)
				if err != nil {
					lost.Add(1)
					t.Log(err)
					continue
				}
				if body, err := io.ReadAll(res.Body); err != nil || string(body) != "hello" {
					lost.Add(1)
					t.Logf("%d %q %v", res.StatusCode, body, err)
				}
				res.Body.Close()
			}
		})
	}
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
		next := v.proxy()
		more()
		stop()
		stop = next
	}
	close(end)
	visitors.Wait()
	stop()
	if lost.Load() > 0 || visits.Load() < 100 {
		t.Errorf("%d of %d visits were lost", lost.Load(), visits.Load())
	}
	got := v.counted()[shop]
	if runtime.GOOS == "windows" {
		// When Go ends its own read there, Windows sometimes reports a broken connection in place of a timeout. net/http then
		// cancels the next request on it, which the client sends again. Some of these reach the app and others do not. The proxy
		// runs only on Linux.
		if missing := asked.Load() - (got.Requests - got.Status[0]); missing >= 0 && missing <= got.Status[0] {
			got.Requests = asked.Load()
		}
	}
	if got.Requests != asked.Load() || got.Visitors.Estimate() != 6 {
		t.Errorf("counted %d of %d requests, %v, and %d visitors", got.Requests, asked.Load(), got.Status, got.Visitors.Estimate())
	}
	if _, err := os.Lstat(filepath.Join(v.folder, "shop.3000.sock")); err == nil {
		t.Error("the last one leaves its socket behind")
	}
}

func TestNothingAboutAVisitorIsWritten(t *testing.T) {
	c := NewCounter(filepath.Join(t.TempDir(), "counts"))
	fixSecret(t, c.folder)
	for _, visitor := range []string{"203.0.113.9", "::ffff:203.0.113.9", "2001:db8:1:2::1", "2001:db8:1:2:3:4:5:6", "2001:db8:1:3::1", "no address", ""} {
		c.answered(shop, visitor, 200, time.Millisecond)
	}
	c.write(time.Now().Add(time.Minute))
	files, _ := filepath.Glob(filepath.Join(c.folder, "*.json"))
	if len(files) != 1 {
		t.Fatalf("%q", files)
	}
	raw, _ := os.ReadFile(files[0])
	var m Minute
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if got := m.Counts[0]; got.Requests != 7 || got.Visitors.Estimate() != 3 || strings.Contains(string(raw), "203.0") {
		t.Errorf("%s", raw)
	}
	// The next day, the same address is somebody else, also for somebody who has the files.
	before, _ := os.ReadFile(filepath.Join(c.folder, fmt.Sprintf("salt-%d", time.Now().Unix()/86400)))
	if len(before) != 32 || bytes.Equal(before, c.saltOf(time.Now().Unix()/86400+1)) {
		t.Error("the secret does not change")
	}
	if left, _ := filepath.Glob(filepath.Join(c.folder, "salt-*")); len(left) != 1 {
		t.Errorf("the old secret is still there: %q", left)
	}
	if other := NewCounter(c.folder); !bytes.Equal(other.saltOf(c.day), c.salt) {
		t.Error("two that take turns count a visitor twice")
	}
	c.clean(time.Now().Add(KeptFor + 2*time.Minute))
	if left, _ := filepath.Glob(filepath.Join(c.folder, "*.json")); len(left) != 0 {
		t.Errorf("old files stay: %q", left)
	}
}
