package siteserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Two of these servers can run at the same time, while an update brings a new one: see sites() in deploy/install.sh. The one
// that started last answers. It puts its sockets in the place of those of the other from one moment to the next, and then
// the other one ends, after the visitors that it still has. So nobody finds a closed door.

const (
	// Whoever has just found the old socket is still on the way in.
	lastVisitorsWithin = 300 * time.Millisecond
	// largeFileWithin is for a download that goes on while another server answers all others. An update waits for it.
	largeFileWithin = 30 * time.Second
	// closesWithin is for the end of everything, when nobody answers after this one.
	closesWithin = 3 * time.Second
)

type site struct {
	srv    *http.Server
	socket string
	listen net.Listener
	file   fs.FileInfo // of the socket, to know it from that of another server
}

// Serve answers for all sites until ctx ends, and calls ready when it does so for the first time. It runs as a user of its
// own that can read their files and nothing else, and follows the folders in public, so that nobody has to give it orders.
func Serve(ctx context.Context, public, sockets string, ready func()) error {
	open := map[string]*site{}
	defer func() { closeAll(open) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		folders, err := os.ReadDir(public)
		if err != nil {
			return err
		}
		found := map[string]bool{}
		for _, f := range folders {
			name := f.Name()
			if !f.IsDir() || !ValidName.MatchString(name) {
				continue
			}
			found[name] = true
			s := open[name]
			if s == nil {
				s = &site{socket: filepath.Join(sockets, name+".sock")}
				s.srv = &http.Server{Handler: Handler(filepath.Join(public, name)), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
			} else if s.isMine() || answers(s.socket) {
				continue
			}
			if err := s.takeOver(); err != nil {
				return err
			}
			open[name] = s
		}
		for name, s := range open {
			if !found[name] {
				s.remove()
				s.srv.Close()
				delete(open, name)
			}
		}
		if ready != nil {
			ready()
			ready = nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// takeOver begins to answer at the socket, whoever did so until now.
func (s *site) takeOver() error {
	fresh := fmt.Sprintf("%s.%d", s.socket, os.Getpid())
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
	if err := os.Rename(fresh, s.socket); err != nil {
		return err
	}
	before := s.listen
	s.listen, s.file = listener, file
	if before != nil {
		before.Close()
	}
	go func() { _ = s.srv.Serve(listener) }()
	return nil
}

func (s *site) isMine() bool {
	now, err := os.Lstat(s.socket)
	return err == nil && os.SameFile(now, s.file)
}

// answers is false for a socket that is left over from a server that is gone.
func answers(socket string) bool {
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, fs.ErrNotExist)
	}
	conn.Close()
	return true
}

func (s *site) remove() {
	if s.isMine() {
		_ = os.Remove(s.socket)
	}
}

func closeAll(open map[string]*site) {
	wait := closesWithin
	for _, s := range open {
		if !s.isMine() {
			wait = largeFileWithin
		}
		s.remove()
	}
	if len(open) > 0 {
		time.Sleep(lastVisitorsWithin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	var closing sync.WaitGroup
	for _, s := range open {
		closing.Go(func() {
			if s.srv.Shutdown(ctx) != nil {
				s.srv.Close()
			}
		})
	}
	closing.Wait()
}
