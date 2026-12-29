package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"vps-control/internal/store"
	"vps-control/internal/system"
)

const (
	writeTimeout = 10 * time.Second
	pingEvery    = 30 * time.Second
)

// accept upgrades the request. Accept itself refuses other origins. The context ends when the request is no longer allowed.
func accept(w http.ResponseWriter, r *http.Request) (*websocket.Conn, context.Context, context.CancelFunc, error) {
	conn, err := websocket.Accept(w, r, nil)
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
		snapshot, err := s.Monitor.Snapshot()
		if err != nil {
			return
		}
		writeCtx, done := context.WithTimeout(ctx, writeTimeout)
		err = wsjson.Write(writeCtx, conn, snapshot)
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
	s.terminal(w, r, " in project "+project, func(ctx context.Context) ([]string, error) { return s.Projects.Shell(ctx, project) })
}

func (s *server) terminal(w http.ResponseWriter, r *http.Request, where string, shell func(context.Context) (command []string, err error)) {
	conn, ctx, cancel, err := accept(w, r)
	if err != nil {
		return
	}
	defer cancel()
	defer conn.CloseNow()

	first, err := readMessage(ctx, conn)
	if err != nil || first.Type != "size" {
		conn.Close(websocket.StatusPolicyViolation, "")
		return
	}
	command, err := shell(ctx)
	var term *system.Terminal
	if err == nil {
		cols, rows := first.size()
		term, err = s.Machine.OpenTerminal(cols, rows, command...)
	}
	if err != nil {
		_ = conn.Write(ctx, websocket.MessageBinary, []byte("\x1b[31m"+err.Error()+"\x1b[0m\r\n"))
		conn.Close(websocket.StatusInternalError, "")
		return
	}
	defer term.Close()
	// A program that stops reading its input blocks term.Write below; closing the terminal unblocks it.
	defer context.AfterFunc(ctx, func() { term.Close() })()
	s.event(r, store.Action, "Opened terminal"+where, true)
	defer s.event(r, store.Action, "Closed terminal"+where, true)

	go func() { // ends when the shell exits or term.Close runs
		defer cancel()
		copyOutput(ctx, conn, term)
	}()
	go keepAlive(ctx, cancel, conn)

	for {
		m, err := readMessage(ctx, conn)
		if err != nil {
			return
		}
		switch m.Type {
		case "size":
			err = term.Resize(m.size())
		case "data":
			_, err = term.Write([]byte(m.Data))
		}
		if err != nil {
			return
		}
	}
}

func readMessage(ctx context.Context, conn *websocket.Conn) (message, error) {
	var m message
	_, raw, err := conn.Read(ctx)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(raw, &m)
}

func copyOutput(ctx context.Context, conn *websocket.Conn, term *system.Terminal) {
	buf := make([]byte, 32<<10)
	for {
		n, err := term.Read(buf)
		if n > 0 {
			writeCtx, done := context.WithTimeout(ctx, writeTimeout)
			writeErr := conn.Write(writeCtx, websocket.MessageBinary, buf[:n])
			done()
			if writeErr != nil {
				return
			}
		}
		if err != nil {
			conn.Close(websocket.StatusNormalClosure, "")
			return
		}
	}
}

// keepAlive notices a laptop that went to sleep, so its shell does not stay open forever.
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
		err := conn.Ping(pingCtx)
		done()
		if err != nil {
			return
		}
	}
}
