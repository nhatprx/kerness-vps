package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"vps-control/internal/tunnel"
)

const (
	pidFile = "vps-connect.pid"
	// idleWithin is after how long the dashboard hangs up on a connection that is not in use.
	idleWithin = 2 * time.Minute
)

var errLost = errors.New("The connection to the VPS is lost")

// Tests change these. They cannot wait that long, and a real vps-connect may be running on the same computer.
var (
	localHost  = tunnel.LocalHost
	checkEvery = 15 * time.Second
	retryEvery = 5 * time.Second
	// A single lost packet is no reason to start over.
	failuresAllowed = 2
)

// connect serves the dashboard on this computer until ctx ends, the connection is lost, or there is a newVersion.
func connect(ctx context.Context, keyFile string, ready func(), look *lookout) error {
	key, err := tunnel.OpenKeyFile(keyFile)
	if err != nil {
		return err
	}
	conn, err := key.Connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	listeners, err := listen(localHost)
	if err != nil {
		return err
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: tunnel.ServerIP.String()})
			r.Out.Host = r.In.Host // the VPS checks where the request really came from
		},
		Transport: &http.Transport{DialContext: conn.Dial, IdleConnTimeout: time.Minute},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "The connection to the VPS is lost", http.StatusBadGateway)
		},
	}
	srv := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	defer srv.Close()
	served := make(chan error, len(listeners))
	for _, f := range tunnel.Forwards {
		listeners, err := listen(f.Local)
		if err != nil {
			log.Printf("%s does not work yet: %v", f.Name, err) // the dashboard is what matters
			continue
		}
		defer closeAll(listeners)
		for _, listener := range listeners {
			go forward(ctx, listener, conn, f)
		}
	}
	// Last, so that the other ports are open for whoever sees the dashboard.
	for _, listener := range listeners {
		go func() { served <- srv.Serve(listener) }()
	}
	log.Printf("Connected to the VPS through %s", conn.Endpoint)
	ready()

	watching, stop := context.WithCancel(ctx)
	restarted, found := make(chan struct{}), make(chan *newVersion, 1)
	var tasks sync.WaitGroup
	defer func() { // nothing goes on in the background afterwards
		stop()
		tasks.Wait()
		select {
		case version := <-found: // too late, the connection ended for another reason
			_ = os.Remove(version.path)
		default:
		}
	}()
	tasks.Go(func() {
		if watch(watching, conn) {
			close(restarted)
		}
	})
	tasks.Go(func() {
		if version := look.watch(watching, conn); version != nil {
			found <- version
		}
	})
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for failures := 0; failures < failuresAllowed; {
		select {
		case <-ctx.Done():
			return nil
		case err := <-served:
			return err
		case <-restarted:
			return errLost
		case version := <-found:
			return version
		case <-tick.C:
		}
		if conn.Check(ctx) == nil {
			failures = 0
		} else {
			failures++
		}
	}
	return errLost
}

// watch returns true when the dashboard has started again. That can go so fast that Check always finds one that answers.
// But the new one knows nothing of the connections to the old one, and what waits for an answer there waits for ever.
func watch(ctx context.Context, conn *tunnel.Connection) (restarted bool) {
	for ctx.Err() == nil {
		// By the clock on the wall, which goes on while the computer sleeps.
		if last := ask(ctx, conn); !last.IsZero() && ctx.Err() == nil && time.Since(last) < idleWithin {
			return true
		}
		pause(ctx, checkEvery)
	}
	return false
}

// ask sends small requests over one connection until that breaks, and returns when the last answer came.
func ask(ctx context.Context, conn *tunnel.Connection) (last time.Time) {
	link, err := conn.Dial(ctx, "", "")
	if err != nil {
		return last
	}
	defer link.Close()
	defer context.AfterFunc(ctx, func() { link.Close() })()
	answers := bufio.NewReader(link)
	for {
		if _, err := io.WriteString(link, "GET "+tunnel.AddressesPath+" HTTP/1.1\r\nHost: "+tunnel.ServerIP.String()+"\r\n\r\n"); err != nil {
			return last
		}
		res, err := http.ReadResponse(answers, nil)
		if err != nil {
			return last
		}
		_, err = io.Copy(io.Discard, res.Body)
		if err != nil || res.Close {
			return time.Time{} // it does not want to be asked like this
		}
		last = time.Now().Round(0) // without the clock that stops
		pause(ctx, checkEvery)
	}
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func forward(ctx context.Context, listener net.Listener, conn *tunnel.Connection, f tunnel.Forward) {
	for {
		local, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(ctx, retryEvery)
			defer cancel()
			remote, err := conn.DialForward(ctx, f)
			if err != nil {
				local.Close()
				return
			}
			tunnel.Join(local, remote)
		}()
	}
}

// background reconnects for ever: the computer sleeps, moves between networks, and the VPS restarts.
func background(ctx context.Context, keyFile string) error {
	// Lets a later install or uninstall find this process.
	if err := os.WriteFile(filepath.Join(filepath.Dir(keyFile), pidFile), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return err
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	if stepBack(program, keyFile) {
		return nil
	}
	clean(program, ".old", ".new")
	reconnect(ctx, keyFile, "", &lookout{program: program})
	return nil
}

// foreground reconnects too, but not when it never had a connection: then the person at the window has to do something.
func foreground(ctx context.Context, keyFile string, ready func()) error {
	connected, look := false, &lookout{}
	begin := func() error { return connect(ctx, keyFile, func() { connected = true; ready() }, look) }
	err := begin()
	if errors.Is(err, tunnel.ErrNoAnswer) && ctx.Err() == nil {
		err = begin() // the VPS ignores a device that calls twice at the same moment, such as right after a connection has ended
	}
	if err == nil || !connected {
		return err
	}
	log.Print(err)
	pause(ctx, retryEvery)
	reconnect(ctx, keyFile, err.Error(), look)
	return nil
}

// reconnect goes on until ctx ends or a new version has taken over. last is the error that is in the log already.
func reconnect(ctx context.Context, keyFile, last string, look *lookout) {
	for ctx.Err() == nil {
		err := connect(ctx, keyFile, func() { last = "" }, look)
		if version := (*newVersion)(nil); errors.As(err, &version) {
			if look.takeOver(ctx, version, keyFile) {
				return
			}
		} else if err != nil && ctx.Err() == nil && err.Error() != last { // only what is new: this may go on for days
			last = err.Error()
			log.Print(last)
		}
		pause(ctx, retryEvery) // also after a try: the VPS ignores a device that calls twice at the same moment
	}
}
