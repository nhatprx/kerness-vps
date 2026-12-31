package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// echo is a program in a terminal that says again what it is told.
type echo struct {
	out    *io.PipeReader
	in     *io.PipeWriter
	closed chan struct{}
	once   sync.Once
}

func newEcho() *echo {
	e := &echo{closed: make(chan struct{})}
	e.out, e.in = io.Pipe()
	return e
}

func (e *echo) Read(p []byte) (int, error)  { return e.out.Read(p) }
func (e *echo) Write(p []byte) (int, error) { return e.in.Write(p) }
func (e *echo) Resize(_, _ uint16) error    { return nil }
func (e *echo) Close() error {
	e.once.Do(func() { close(e.closed); e.in.Close() })
	return nil
}

func (e *echo) hasEnded(within time.Duration) bool {
	select {
	case <-e.closed:
		return true
	case <-time.After(within):
		return false
	}
}

const screenID = "0123456789abcdef0123456789abcdef"

type page struct {
	*fixture
	ctx context.Context
	at  int64 // how much output has arrived
}

// openScreen gives the page of a terminal of the VPS, and the program in it.
func openScreen(t *testing.T, keep time.Duration) (*page, *websocket.Conn, *echo) {
	f := newLoggedInServer(t)
	program := newEcho()
	f.server.keepFor = keep
	f.server.openConsole = func(uint16, uint16, ...string) (console, error) { return program, nil }
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	p := &page{fixture: f, ctx: ctx}
	conn := f.mustDial("/ws/terminal?id=" + screenID)
	write(t, ctx, conn, message{Type: "size", Cols: 80, Rows: 24})
	return p, conn, program
}

func (p *page) types(conn *websocket.Conn, text string) {
	p.t.Helper()
	write(p.t, p.ctx, conn, message{Type: "data", Data: text})
}

// sees reads until text has arrived.
func (p *page) sees(conn *websocket.Conn, text string) {
	p.t.Helper()
	conn.SetReadLimit(-1)
	for all := ""; all != text; {
		kind, raw, err := conn.Read(p.ctx)
		if err != nil || kind != websocket.MessageBinary || !strings.HasPrefix(text, all+string(raw)) {
			p.t.Fatalf("%.100q and then %.100q, %v, want %.100q", all, raw, err, text)
		}
		all += string(raw)
		p.at += int64(len(raw))
	}
}

// back opens the connection again, and tells where the output goes on.
func (p *page) back() (*websocket.Conn, int64) {
	p.t.Helper()
	conn := p.mustDial(fmt.Sprintf("/ws/terminal?id=%s&at=%d", screenID, p.at))
	write(p.t, p.ctx, conn, message{Type: "size", Cols: 80, Rows: 24})
	_, raw, err := conn.Read(p.ctx)
	var start struct{ At int64 }
	if err != nil || json.Unmarshal(raw, &start) != nil {
		p.t.Fatalf("%q, %v", raw, err)
	}
	return conn, start.At
}

func (p *page) isGone() {
	p.t.Helper()
	conn := p.mustDial(fmt.Sprintf("/ws/terminal?id=%s&at=0", screenID))
	if _, err := readAll(p.ctx, conn); websocket.CloseStatus(err) != statusGone {
		p.t.Errorf("the terminal is still there: %v", err)
	}
}

func TestATerminalOutlivesItsConnection(t *testing.T) {
	p, conn, program := openScreen(t, keepFor)
	p.types(conn, "one ")
	p.sees(conn, "one ")
	conn.CloseNow() // as when the tunnel breaks
	_, _ = program.Write([]byte("meanwhile "))
	conn, at := p.back()
	if at != 4 {
		t.Errorf("goes on at %d", at)
	}
	p.sees(conn, "meanwhile ")
	p.types(conn, "two")
	p.sees(conn, "two")

	// The page notices a loss earlier than the VPS, and comes back while the old connection still counts.
	next, at := p.back()
	if at != 17 {
		t.Errorf("goes on at %d", at)
	}
	if _, err := readAll(p.ctx, conn); err == nil || p.ctx.Err() != nil {
		t.Error("two connections at a time")
	}
	conn.CloseNow()
	next.Close(statusLost, "")
	next, _ = p.back()
	p.types(next, "three")
	p.sees(next, "three")
	if program.hasEnded(0) {
		t.Error("the program has ended")
	}
	if events := p.expect(200, "GET", "/api/events", ""); strings.Count(events, "Opened terminal") != 1 || strings.Contains(events, "Closed terminal") {
		t.Errorf("events: %s", events)
	}

	// Somebody who leaves the page does not come back.
	next.Close(websocket.StatusGoingAway, "")
	if !program.hasEnded(5 * time.Second) {
		t.Error("the program goes on after somebody has left")
	}
	p.isGone()
}

func TestALostTerminalEnds(t *testing.T) {
	for name, tc := range map[string]struct {
		keep   time.Duration
		change func(p *page)
	}{
		"nobody comes back": {300 * time.Millisecond, func(*page) {}},
		"signed out":        {time.Hour, func(p *page) { p.expect(200, "POST", "/api/logout", "") }},
	} {
		t.Run(name, func(t *testing.T) {
			p, conn, program := openScreen(t, tc.keep)
			p.types(conn, "x")
			p.sees(conn, "x")
			conn.CloseNow()
			tc.change(p)
			if !program.hasEnded(5 * time.Second) {
				t.Error("the program goes on")
			}
		})
	}
}

func TestATerminalWithoutANameEndsWithItsConnection(t *testing.T) {
	p, conn, program := openScreen(t, keepFor)
	conn.Close(websocket.StatusNormalClosure, "")
	program.hasEnded(5 * time.Second)
	program = newEcho()
	p.server.openConsole = func(uint16, uint16, ...string) (console, error) { return program, nil }
	conn = p.mustDial("/ws/terminal")
	write(t, p.ctx, conn, message{Type: "size", Cols: 80, Rows: 24})
	p.types(conn, "x")
	p.sees(conn, "x")
	conn.CloseNow()
	if !program.hasEnded(5 * time.Second) {
		t.Error("the program goes on, and nobody can come back to it")
	}
}

// The terminal of one session is nothing for another one, also of the same person, and one address nothing for another.
func TestOnlyTheSameSessionComesBack(t *testing.T) {
	p, conn, _ := openScreen(t, keepFor)
	p.types(conn, "x")
	p.sees(conn, "x")
	conn.CloseNow()
	other := *p
	otherServer := *p.fixture
	other.fixture = &otherServer
	conn = p.mustDial(fmt.Sprintf("/ws/projects/shop/terminal?id=%s&at=0", screenID))
	if _, err := readAll(p.ctx, conn); websocket.CloseStatus(err) != statusGone {
		t.Errorf("at another address: %v", err)
	}
	other.expect(200, "POST", "/api/login", loginBody(password))
	other.isGone()
}

// What nobody sees is limited, and what somebody sees arrives in full, however slow they are.
func TestLongOutput(t *testing.T) {
	p, conn, program := openScreen(t, keepFor)
	text := func(from, to int) string {
		var all strings.Builder
		for i := from; i < to; i++ {
			fmt.Fprintf(&all, "%07d\n", i)
		}
		return all.String()
	}
	go func() { _, _ = program.Write([]byte(text(0, 200_000))) }()
	p.sees(conn, text(0, 200_000)) // 1.6 MB
	conn.CloseNow()
	time.Sleep(100 * time.Millisecond) // until the server has noticed
	_, _ = program.Write([]byte(text(0, 100_000)))
	_, _ = program.Write([]byte("end"))
	time.Sleep(100 * time.Millisecond)
	conn, at := p.back()
	if at != p.at+800_003-maxShown {
		t.Errorf("goes on at %d after %d", at, p.at)
	}
	p.sees(conn, (text(0, 100_000) + "end")[800_003-maxShown:])
}

// The output does not wait for somebody who comes back.
func TestComingBackToABusyTerminal(t *testing.T) {
	p, conn, program := openScreen(t, keepFor)
	go func() {
		block := bytes.Repeat([]byte("x"), 4095)
		for {
			if _, err := program.Write(block); err != nil {
				return
			}
		}
	}()
	for range 30 {
		conn.CloseNow()
		time.Sleep(5 * time.Millisecond)
		conn, p.at = p.back()
		conn.SetReadLimit(-1)
		for range 3 {
			_, raw, err := conn.Read(p.ctx)
			if err != nil {
				t.Fatal(err)
			}
			p.at += int64(len(raw))
		}
		p.at = 0 // has fallen far behind
	}
	conn.Close(websocket.StatusNormalClosure, "")
	if !program.hasEnded(5 * time.Second) {
		t.Error("the program goes on")
	}
}

// Who may not have the terminal any more hears that it is closed. After a lost connection the page would try again for long.
func TestThePageHearsThatItsRightsAreOver(t *testing.T) {
	for _, isBack := range []bool{false, true} {
		p, conn, program := openScreen(t, time.Hour)
		p.types(conn, "x")
		p.sees(conn, "x")
		if isBack {
			conn.CloseNow()
			conn, _ = p.back()
		}
		p.expect(200, "POST", "/api/logout", "")
		if _, err := readAll(p.ctx, conn); websocket.CloseStatus(err) != statusGone && websocket.CloseStatus(err) != websocket.StatusNormalClosure {
			t.Errorf("after coming back: %v: %v", isBack, err)
		}
		if !program.hasEnded(5 * time.Second) {
			t.Error("the program goes on")
		}
	}
}
