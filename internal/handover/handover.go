// Package handover lets a web server on sockets be exchanged for a new one without closing its door. Two of them can run at
// the same time, while an update brings a new one: see serve_on() in deploy/install.sh. The one that started last answers.
// It puts its sockets in the place of those of the other from one moment to the next, and then the other one ends, after
// the visitors that it still has. So nobody finds a closed door.
package handover

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// Whoever has just found the old socket is still on the way in.
	lastVisitorsWithin = 300 * time.Millisecond
	// largeFileWithin is for a download that goes on while another server answers all others. An update waits for it.
	largeFileWithin = 30 * time.Second
	// closesWithin is for the end of everything, when nobody answers after this one.
	closesWithin = 3 * time.Second
)

// Whoever keeps a connection is asked for a new one with the next answer. Closing it from here could meet a request.
var keptWithin = 3 * time.Second

// Door is one socket with the server behind it.
type Door struct {
	Server *http.Server
	Socket string

	// Wrap may stand between the socket and the server. It is set before the first Keep.
	Wrap func(net.Listener) net.Listener

	listen net.Listener
	file   fs.FileInfo // of the socket, to know it from that of another server

	serving   sync.WaitGroup // lets visitors in
	isLeaving atomic.Bool

	mu   sync.Mutex
	kept map[net.Conn]bool // connections
}

// New makes a door that does not answer yet.
func New(socket string, server *http.Server) *Door {
	d := &Door{Server: server, Socket: socket, kept: map[net.Conn]bool{}}
	next := server.Handler
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.isLeaving.Load() {
			w.Header().Set("Connection", "close")
		}
		next.ServeHTTP(w, r)
	})
	// Whoever has made the server knows the connections as Wrap returns them.
	if with := server.ConnContext; with != nil {
		server.ConnContext = func(ctx context.Context, conn net.Conn) context.Context { return with(ctx, conn.(*visitor).Conn) }
	}
	tell := server.ConnState
	server.ConnState = func(conn net.Conn, state http.ConnState) {
		v := conn.(*visitor)
		if tell != nil {
			tell(v.Conn, state)
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		switch state {
		case http.StateNew:
			d.kept[conn] = true
		case http.StateIdle:
			v.wait()
		case http.StateClosed, http.StateHijacked:
			delete(d.kept, conn)
		}
	}
	return d
}

// Keep makes sure that this server answers, or a newer one that has taken over.
func (d *Door) Keep() error {
	if d.listen != nil && (d.isMine() || Answers(d.Socket)) {
		return nil
	}
	return d.takeOver()
}

// takeOver begins to answer at the socket, whoever did so until now.
func (d *Door) takeOver() error {
	fresh := fmt.Sprintf("%s.%d", d.Socket, os.Getpid())
	if err := os.Remove(fresh); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: fresh, Net: "unix"})
	if err != nil {
		return err
	}
	listener.SetUnlinkOnClose(false) // by then, the name can belong to another server
	if err := os.Chmod(fresh, 0o660); err != nil {
		return err
	}
	file, err := os.Lstat(fresh)
	if err != nil {
		return err
	}
	if err := os.Rename(fresh, d.Socket); err != nil {
		return err
	}
	before := d.listen
	d.listen, d.file = listener, file
	if before != nil {
		before.Close()
	}
	var door net.Listener = listener
	if d.Wrap != nil {
		door = d.Wrap(door)
	}
	d.serving.Go(func() { _ = d.Server.Serve(visitors{door}) })
	return nil
}

func (d *Door) isMine() bool {
	now, err := os.Lstat(d.Socket)
	return err == nil && os.SameFile(now, d.file)
}

// Answers is false for a socket that is not there, or that is left over from a server that is gone.
func Answers(socket string) bool {
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, fs.ErrNotExist)
	}
	conn.Close()
	return true
}

func (d *Door) hasVisitors() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.kept) > 0
}

// end waits for the visitors who are being answered. Shutdown of the server would close connections that a request has just
// reached, see visitor.
func (d *Door) end(by time.Time) {
	if d.listen != nil {
		d.listen.Close()
	}
	// Somebody can be between the door and kept.
	allIn := make(chan struct{})
	go func() { defer close(allIn); d.serving.Wait() }()
	select {
	case <-allIn:
	case <-time.After(time.Until(by)):
	}
	for d.hasVisitors() && time.Now().Before(by) {
		d.mu.Lock()
		for conn := range d.kept {
			conn.(*visitor).leave()
		}
		d.mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	d.Server.Close()
}

// Remove ends the server at once, and takes its socket away if no newer one has it.
func (d *Door) Remove() {
	d.remove()
	d.Server.Close()
}

func (d *Door) remove() {
	if d.isMine() {
		_ = os.Remove(d.Socket)
	}
}

// Close ends all of them. Who is still being answered gets a moment, and more of it when a newer server is there.
func Close(doors []*Door) {
	wait, isReplaced := closesWithin, false
	for _, d := range doors {
		d.isLeaving.Store(true)
		if !d.isMine() {
			wait, isReplaced = largeFileWithin, true
		}
		d.remove()
	}
	if len(doors) > 0 {
		time.Sleep(lastVisitorsWithin)
	}
	for end := time.Now().Add(keptWithin); isReplaced && slices.ContainsFunc(doors, (*Door).hasVisitors) && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	by := time.Now().Add(wait)
	var closing sync.WaitGroup
	for _, d := range doors {
		closing.Go(func() { d.end(by) })
	}
	closing.Wait()
}
