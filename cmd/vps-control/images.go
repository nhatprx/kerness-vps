package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"vps-control/internal/imagecache"
)

// imagesIdle is how long the cache of images stays without work. systemd keeps its address open, and starts it again for
// the next project that asks, so it uses no memory in between.
const imagesIdle = 3 * time.Minute

func serveImages(ctx context.Context, dir string) error {
	if dir == "" || os.Getenv("LISTEN_FDS") != "1" {
		return errors.New("Only systemd can start this")
	}
	const first = 3 // the number of the socket that systemd gives
	listener, err := net.FileListener(os.NewFile(first, "socket"))
	if err != nil {
		return err
	}
	cache, err := imagecache.Open(dir)
	if err != nil {
		return err
	}
	return untilIdle(ctx, imagecache.Limit(listener), cache, imagesIdle)
}

// untilIdle answers until nobody has asked for some time.
func untilIdle(ctx context.Context, listener net.Listener, handler http.Handler, idle time.Duration) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var mu sync.Mutex
	count := 0
	timer := time.AfterFunc(idle, stop)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		count++
		timer.Stop()
		mu.Unlock()
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			if count--; count == 0 {
				timer.Reset(idle)
			}
		}()
		handler.ServeHTTP(w, r)
	})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		<-ctx.Done()
		last, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(last)
	}()
	err := srv.Serve(listener)
	stop()
	<-finished
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
