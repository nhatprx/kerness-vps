package traffic

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// two has a project that is under attack, or attacks by itself, and one that has nothing to do with it.
func two(t *testing.T, bad http.Handler) vps {
	v := newVPS(t)
	v.most.conns = pot{total: 60, most: 30}
	v.most.long = pot{total: 40, most: 20}
	v.most.heads = pot{total: 8, most: 4}
	v.most.headWithin = time.Second
	v.app("bad.3000.sock", bad)
	v.app("bad.4000.sock", bad)
	v.app("good.3000.sock", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			echo(w, r)
			return
		}
		fmt.Fprint(w, "hello")
	}))
	t.Cleanup(v.proxy())
	return v
}

func echo(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	for {
		kind, text, err := conn.Read(r.Context())
		if err != nil || conn.Write(r.Context(), kind, text) != nil {
			return
		}
	}
}

// ask sends one request on a connection of its own.
func (v vps) ask(file, path string) (int, string) {
	v.t.Helper()
	conn := v.dial(file)
	defer conn.Close()
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", path)
	return answerOn(conn)
}

func answerOn(conn net.Conn) (int, string) {
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	text, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(text)
}

func (v vps) goodAnswers() {
	v.t.Helper()
	for range 10 {
		start := time.Now()
		if status, text := v.ask("good.3000.sock", "/"); status != 200 || text != "hello" || time.Since(start) > 2*time.Second {
			v.t.Fatalf("the other project: %d %q after %v", status, text, time.Since(start))
		}
	}
}

func (v vps) isFull(file string) {
	v.t.Helper()
	if status, text := v.ask(file, "/"); status != 503 || !strings.Contains(text, "Too many visitors") {
		v.t.Errorf("a project that is full: %d %q", status, text)
	}
}

func (v vps) recovers(file string) {
	v.t.Helper()
	status, text := 0, ""
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if status, text = v.ask(file, "/"); status == 200 {
			return
		}
	}
	v.t.Errorf("after the attack: %d %q", status, text)
}

func okay(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") }

func TestManyConnectionsHurtOnlyTheirProject(t *testing.T) {
	stuck := make(chan struct{})
	for name, begin := range map[string]string{
		"nothing":     "",
		"no answer":   "GET /stuck HTTP/1.1\r\nHost: x\r\n\r\n",
		"a slow body": "POST /stuck HTTP/1.1\r\nHost: x\r\nContent-Length: 1000000\r\n\r\nx",
	} {
		t.Run(name, func(t *testing.T) {
			v := two(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/stuck" {
					_, _ = io.Copy(io.Discard, r.Body)
					select {
					case <-stuck:
					case <-r.Context().Done():
					}
					return
				}
				okay(w, r)
			}))
			var flood []net.Conn
			for i := range 30 { // over both ports, which have one limit together
				conn := v.dial([]string{"bad.3000.sock", "bad.4000.sock"}[i%2])
				fmt.Fprint(conn, begin)
				flood = append(flood, conn)
			}
			time.Sleep(200 * time.Millisecond)
			v.isFull("bad.3000.sock")
			v.isFull("bad.4000.sock")
			for range 200 { // these wait outside
				conn, err := net.DialTimeout("unix", filepath.Join(v.folder, "bad.3000.sock"), time.Second)
				if err != nil {
					break
				}
				flood = append(flood, conn)
			}
			v.goodAnswers()
			for _, conn := range flood {
				conn.Close()
			}
			v.recovers("bad.3000.sock")
		})
	}
}

func lines(n, size int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "X-%d: %s\r\n", i, strings.Repeat("v", size))
	}
	return b.String()
}

// isRefused is for a visitor who still sends when the answer comes. Windows then throws the answer away.
func isRefused(status, want int) bool {
	return status == want || runtime.GOOS == "windows" && status == 0
}

func TestHeadsOfVisitors(t *testing.T) {
	v := two(t, http.HandlerFunc(okay))
	send := func(head string) (int, string) {
		conn := v.dial("bad.3000.sock")
		defer conn.Close()
		go io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n"+head)
		return answerOn(conn)
	}
	if status, text := send(lines(450, 320) + "\r\n"); status != 200 {
		t.Errorf("a large head: %d %q", status, text)
	}
	if status, _ := send(lines(2000, 1)); !isRefused(status, 431) {
		t.Errorf("too many headers: %d", status)
	}
	if status, _ := send("X: " + strings.Repeat("v", 1<<20)); !isRefused(status, 431) {
		t.Errorf("a head without end: %d", status)
	}
	// One line at a time would hold a connection for ever.
	slow := v.dial("bad.3000.sock")
	fmt.Fprint(slow, "GET / HTTP/1.1\r\nHost: x\r\n")
	start := time.Now()
	if _, err := slow.Read(make([]byte, 1)); err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("a slow head: %v after %v", err, time.Since(start))
	}
	// As many large ones as fit, and one more.
	for range 4 {
		fmt.Fprint(v.dial("bad.3000.sock"), "GET / HTTP/1.1\r\nHost: x\r\n"+lines(200, 1))
	}
	time.Sleep(100 * time.Millisecond)
	if status, text := send(lines(200, 1) + "\r\n"); !isRefused(status, 503) {
		t.Errorf("too many large heads: %d %q", status, text)
	}
	if status, _ := v.ask("bad.3000.sock", "/"); status != 200 {
		t.Errorf("a small head next to them: %d", status)
	}
	v.goodAnswers()
	time.Sleep(time.Second)
	if status, text := send(lines(200, 1) + "\r\n"); status != 200 {
		t.Errorf("a large head after them: %d %q", status, text)
	}
}

// Requests that come together must not hide a head in what the one before has read.
func TestHeadsThatFollowAtOnce(t *testing.T) {
	v := two(t, http.HandlerFunc(okay))
	conn := v.dial("bad.3000.sock")
	go fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\nGET / HTTP/1.1\r\nHost: x\r\n\r\nGET / HTTP/1.1\r\nHost: x\r\n"+lines(1500, 0))
	reader := bufio.NewReader(conn)
	for i, want := range []int{200, 200, 431} {
		res, err := http.ReadResponse(reader, nil)
		if err != nil && want == 431 && isRefused(0, want) {
			return
		}
		if err != nil || res.StatusCode != want {
			t.Fatalf("answer %d: %v %v", i, res, err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
	}
}

// A program in a project can answer as it likes, and visit its own address.
func TestHeadsOfApps(t *testing.T) {
	v := two(t, http.HandlerFunc(okay))
	listener, err := net.Listen("unix", filepath.Join(v.behind, "evil.3000.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				switch req.URL.Path {
				case "/endless":
					fmt.Fprint(conn, "HTTP/1.1 200 OK\r\n")
					for err == nil {
						_, err = io.WriteString(conn, "A: b\r\n")
					}
				case "/hints":
					for range 1500 {
						fmt.Fprint(conn, "HTTP/1.1 103 Early Hints\r\nLink: </a.css>\r\n\r\n")
					}
					fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
				case "/large", "/hold":
					fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n"+lines(450, 320)+"\r\n")
					if req.URL.Path == "/hold" {
						_, _ = io.Copy(io.Discard, conn)
					}
					fmt.Fprint(conn, "ok")
				default:
					fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
				}
			}()
		}
	}()
	time.Sleep(700 * time.Millisecond) // the proxy finds it
	if status, text := v.ask("evil.3000.sock", "/large"); status != 200 || text != "ok" {
		t.Errorf("a large head: %d %q", status, text)
	}
	for range 10 {
		if status, _ := v.ask("evil.3000.sock", "/endless"); status != 0 { // Cloudflare then shows its own page
			t.Errorf("a head without end: %d", status)
		}
	}
	conn := v.dial("evil.3000.sock")
	fmt.Fprint(conn, "GET /hints HTTP/1.1\r\nHost: x\r\n\r\n")
	reader, hints := bufio.NewReader(conn), 0
	for {
		res, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode == 200 {
			break
		}
		hints++
	}
	if hints != 1500 {
		t.Errorf("%d of 1500 hints", hints)
	}
	for range 4 {
		held := v.dial("evil.3000.sock")
		fmt.Fprint(held, "GET /hold HTTP/1.1\r\nHost: x\r\n\r\n")
		if _, err := held.Read(make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
	}
	if status, text := v.ask("evil.3000.sock", "/hold"); status != 503 {
		t.Errorf("too many large heads: %d %q", status, text)
	}
	if status, _ := v.ask("evil.3000.sock", "/"); status != 200 {
		t.Errorf("a small head next to them: %d", status)
	}
	v.goodAnswers()
}

func TestLongConnectionsStay(t *testing.T) {
	v := two(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ws":
			echo(w, r)
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			for i := 0; r.Context().Err() == nil; i++ {
				fmt.Fprintf(w, "data: %d\n\n", i)
				w.(http.Flusher).Flush()
				time.Sleep(50 * time.Millisecond)
			}
		default:
			okay(w, r)
		}
	}))
	var sockets []*websocket.Conn
	open := func(file string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(t.Context(), "ws://x/ws", &websocket.DialOptions{HTTPClient: v.client(file)})
	}
	var events []*bufio.Reader
	for range 10 {
		conn, _, err := open("bad.3000.sock")
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		sockets = append(sockets, conn)
		stream := v.dial("bad.4000.sock")
		fmt.Fprint(stream, "GET /events HTTP/1.1\r\nHost: x\r\n\r\n")
		events = append(events, bufio.NewReader(stream))
	}
	for _, reader := range events {
		if _, err := reader.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	if _, res, err := open("bad.3000.sock"); err == nil || res == nil || res.StatusCode != 503 {
		t.Errorf("one more WebSocket: %v %v", res, err)
	}
	if status, _ := v.ask("bad.4000.sock", "/events"); status != 503 {
		t.Errorf("one more for events: %d", status)
	}
	if status, text := v.ask("bad.3000.sock", "/"); status != 200 {
		t.Errorf("a normal request next to them: %d %q", status, text)
	}
	other, _, err := open("good.3000.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer other.CloseNow()
	v.goodAnswers()
	time.Sleep(3 * v.most.headWithin) // longer than any limit of time for a head
	for _, conn := range append(sockets, other) {
		if err := conn.Write(t.Context(), websocket.MessageText, []byte("hi")); err != nil {
			t.Fatal(err)
		}
		if _, text, err := conn.Read(t.Context()); err != nil || string(text) != "hi" {
			t.Fatalf("a WebSocket that was open: %q %v", text, err)
		}
	}
	for _, reader := range events {
		for last := 0; last < 40; {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("events that were open: %v", err)
			}
			if number, ok := strings.CutPrefix(strings.TrimSpace(line), "data: "); ok {
				last, _ = strconv.Atoi(number)
			}
		}
	}
	sockets[0].CloseNow()
	time.Sleep(200 * time.Millisecond)
	conn, _, err := open("bad.3000.sock")
	if err != nil {
		t.Fatalf("after one has gone: %v", err)
	}
	conn.CloseNow()
}

func TestTooManyRequestsInASecond(t *testing.T) {
	r := &room{limits: normalLimits()}
	bad, good := r.share(t.TempDir(), "bad"), r.share(t.TempDir(), "good")
	now := time.Now()
	bad.counted, good.counted = now, now
	for i := range int(r.burst) {
		if !bad.mayBegin(now) {
			t.Fatalf("request %d has to wait", i)
		}
	}
	if bad.mayBegin(now) || !good.mayBegin(now) {
		t.Error("the limit is not for the one project")
	}
	if !bad.mayBegin(now.Add(time.Second)) {
		t.Error("it does not end")
	}
}

// Several projects that want everything leave some for the others.
func TestSharesOfTheRoom(t *testing.T) {
	r := &room{limits: normalLimits()}
	var all []*share
	for i := range 6 {
		s := r.share(t.TempDir(), strconv.Itoa(i))
		all = append(all, s)
		if i == 5 {
			break
		}
		for s.take(&r.conns, &s.conns) {
		}
	}
	if all[0].conns != r.conns.most {
		t.Errorf("the first one gets %d", all[0].conns)
	}
	for range 40 {
		if !all[5].take(&r.conns, &all[5].conns) {
			t.Fatalf("no room for the last one, %d are in use", r.conns.used)
		}
	}
	if r.conns.used > r.conns.total {
		t.Errorf("%d are in use", r.conns.used)
	}
	for _, s := range all {
		for s.conns > 0 {
			s.giveBack(&r.conns, &s.conns)
		}
	}
	if r.conns.used != 0 {
		t.Errorf("%d are left", r.conns.used)
	}
}

// What is kept for a project does not depend on how many visitors it has, or what they ask for.
func TestCountsStaySmall(t *testing.T) {
	c := NewCounter(t.TempDir())
	handler := c.Count(shop, false, http.HandlerFunc(okay))
	size := func() int {
		c.mu.Lock()
		defer c.mu.Unlock()
		total := 0
		for _, counts := range c.minutes {
			raw, err := json.Marshal(Minute{Counts: []Count{*counts[shop]}})
			if err != nil || len(counts) != 1 {
				t.Fatalf("%d targets, %v", len(counts), err)
			}
			total = max(total, len(raw))
		}
		return total
	}
	for i := range 50_000 {
		r := httptest.NewRequest("GET", fmt.Sprintf("/%d?%d", i, i), nil)
		r.Header.Set(visitorHeader, fmt.Sprintf("10.%d.%d.%d", i>>16, i>>8&255, i&255))
		handler.ServeHTTP(httptest.NewRecorder(), r)
	}
	if got := size(); got > 4096 {
		t.Errorf("%d bytes for one project in one minute", got)
	}
}
