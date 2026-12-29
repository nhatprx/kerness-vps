package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"vps-control/internal/tunnel"
)

const (
	pidFile = "vps-connect.pid"

	checkEvery = 15 * time.Second
	retryEvery = 5 * time.Second
	// A single lost packet is no reason to start over.
	failuresAllowed = 2
)

// connect serves the dashboard on this computer until ctx ends or the connection is lost.
func connect(ctx context.Context, keyFile string, ready func()) error {
	key, err := tunnel.OpenKeyFile(keyFile)
	if err != nil {
		return err
	}
	conn, err := key.Connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	listeners, err := listen(tunnel.LocalHost)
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
	for _, listener := range listeners {
		go func() { served <- srv.Serve(listener) }()
	}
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
	log.Printf("Connected to the VPS through %s", conn.Endpoint)
	ready()

	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for failures := 0; failures < failuresAllowed; {
		select {
		case <-ctx.Done():
			return nil
		case err := <-served:
			return err
		case <-tick.C:
		}
		if conn.Check(ctx) == nil {
			failures = 0
		} else {
			failures++
		}
	}
	return errors.New("The connection to the VPS is lost")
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
	last := ""
	for ctx.Err() == nil {
		err := connect(ctx, keyFile, func() { last = "" })
		if err != nil && ctx.Err() == nil && err.Error() != last { // only what is new: this may go on for days
			last = err.Error()
			log.Print(last)
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryEvery):
		}
	}
	return nil
}
