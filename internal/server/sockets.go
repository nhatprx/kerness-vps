package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"vps-control/internal/store"
)

const (
	writeTimeout = 10 * time.Second
	pingEvery    = 30 * time.Second
	// Each terminal is a program on the VPS itself, outside of the limits of its project.
	maxTerminals = 10               // of a person at a time
	firstWithin  = 10 * time.Second // for a new terminal to send its size
)

var errTooManyTerminals = failure{http.StatusTooManyRequests, fmt.Sprintf("You can have at most %d terminals open. Close one first", maxTerminals)}

// shells counts the open terminals of each person, and in the same way their uploads.
type shells struct {
	mu   sync.Mutex
	open map[string]int
}

func (s *shells) add(person string) (ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open[person] >= maxTerminals {
		return false
	}
	if s.open == nil {
		s.open = map[string]int{}
	}
	s.open[person]++
	return true
}

func (s *shells) done(person string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open[person]--; s.open[person] == 0 {
		delete(s.open, person)
	}
}

// accept upgrades the request. Accept itself refuses other origins. The context ends when the request is no longer allowed.
func accept(w http.ResponseWriter, r *http.Request) (*websocket.Conn, context.Context, context.CancelFunc, error) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{socketProtocol}})
	if err != nil {
		return nil, nil, nil, err
	}
	conn.SetReadLimit(256 << 10)
	ctx, cancel := context.WithCancel(r.Context())
	return conn, ctx, cancel, nil
}

func (s *server) live(w http.ResponseWriter, r *http.Request) {
	conn, ctx, cancel, err := accept(w, r)
	if err != nil {
		return
	}
	defer cancel()
	defer conn.CloseNow()
	ctx = conn.CloseRead(ctx)
	updates, unsubscribe := s.Monitor.Subscribe()
	defer unsubscribe()
	for {
		now, err := s.overview()
		if err != nil {
			return
		}
		writeCtx, done := context.WithTimeout(ctx, writeTimeout)
		err = wsjson.Write(writeCtx, conn, now)
		done()
		if err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-updates:
		}
	}
}

// message is what the browser sends: {"t":"size",cols,rows} first and on every resize, {"t":"data",d} for keys.
type message struct {
	Type string `json:"t"`
	Data string `json:"d"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

func (m message) size() (cols, rows uint16) {
	return uint16(min(max(m.Cols, 2), 500)), uint16(min(max(m.Rows, 2), 300))
}

// machineTerminal is a shell on the VPS itself, which equals root.
func (s *server) machineTerminal(w http.ResponseWriter, r *http.Request) {
	s.terminal(w, r, "", func(context.Context) ([]string, error) { return nil, nil })
}

// projectTerminal is a root shell inside a project.
func (s *server) projectTerminal(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	s.terminal(w, r, " in instance "+project, func(ctx context.Context) ([]string, error) { return s.Projects.Shell(ctx, project) })
}

// firstMessage has the size of the window.
func (s *server) firstMessage(ctx context.Context, conn *websocket.Conn) (message, bool) {
	firstCtx, done := context.WithTimeout(ctx, s.firstWithin)
	defer done()
	first, err := readMessage(firstCtx, conn)
	if err != nil || first.Type != "size" {
		conn.Close(websocket.StatusPolicyViolation, "")
		return first, false
	}
	return first, true
}

// terminal opens one, or goes on with the one that the page has lost the connection to.
func (s *server) terminal(w http.ResponseWriter, r *http.Request, where string, shell func(context.Context) (command []string, err error)) {
	if r.URL.Query().Has("at") {
		s.comeBack(w, r)
		return
	}
	person := visitor(r).ID
	if !s.shells.add(person) {
		fail(w, errTooManyTerminals)
		return
	}
	defer s.shells.done(person) // after term.Close, which waits for the program
	conn, ctx, cancel, err := accept(w, r)
	if err != nil {
		return
	}
	defer cancel()
	defer conn.CloseNow()

	first, ok := s.firstMessage(ctx, conn)
	if !ok {
		return
	}
	command, err := shell(ctx)
	var term console
	if err == nil {
		cols, rows := first.size()
		term, err = s.openConsole(cols, rows, command...)
	}
	if err != nil {
		_ = conn.Write(ctx, websocket.MessageBinary, []byte("\x1b[31m"+err.Error()+"\x1b[0m\r\n"))
		conn.Close(websocket.StatusInternalError, "")
		return
	}
	t, keep := newScreen(term), time.Duration(0)
	defer s.event(r, store.Action, "Closed terminal"+where, true)
	defer term.Close() // unblocks whoever writes to a program that does not read
	defer t.finish()
	defer context.AfterFunc(ctx, func() { t.finish(); term.Close() })() // at once, whatever the connection does
	if key, ok := screenKeyOf(r); ok {
		if remove, ok := s.screens.add(key, t); ok {
			defer remove() // first, so that nobody comes back to one that ends
			keep = s.keepFor
		}
	}
	s.event(r, store.Action, "Opened terminal"+where, true)
	go t.follow()
	s.watch(ctx, conn, t, -1, keep)
	t.waitForEnd(ctx)
}

func readMessage(ctx context.Context, conn *websocket.Conn) (message, error) {
	var m message
	_, raw, err := conn.Read(ctx)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(raw, &m)
}

// keepAlive notices a laptop that went to sleep, so its shell does not stay open forever. A page sees no pings. So it also
// gets an empty message, and notices when none comes.
func keepAlive(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn) {
	defer cancel()
	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		pingCtx, done := context.WithTimeout(ctx, writeTimeout)
		err := conn.Write(pingCtx, websocket.MessageBinary, nil)
		if err == nil {
			err = conn.Ping(pingCtx)
		}
		done()
		if err != nil {
			return
		}
	}
}
