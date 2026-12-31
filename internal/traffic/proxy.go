package traffic

import (
	"context"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"vps-control/internal/handover"
)

const (
	// cloudflared keeps a connection for 90 seconds. It has to be the one that ends it, or a request could meet the end.
	idleFor = 3 * time.Minute
	// goneFor is how long the proxy still answers for a socket that is gone. The one of a project that is off is gone too.
	goneFor = time.Hour
)

// Serve stands between cloudflared and the sockets of the projects in behind, until ctx ends. For each of them it opens one
// of the same name in folder, and calls ready when it has done so for the first time.
func Serve(ctx context.Context, behind, folder string, counter *Counter, ready func()) error {
	type gate struct {
		*handover.Door
		seen time.Time
	}
	open := map[string]*gate{}
	defer func() {
		handover.Close(slices.Collect(func(yield func(*handover.Door) bool) {
			for g := range maps.Values(open) {
				if !yield(g.Door) {
					return
				}
			}
		}))
	}()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		files, err := os.ReadDir(behind)
		if err != nil {
			return err
		}
		now := time.Now()
		for _, f := range files {
			name, port, ok := parse(f.Name())
			if !ok {
				continue
			}
			g := open[f.Name()]
			if g == nil {
				proxy := counter.Count(Target{Kind: OfProject, Name: name, Port: port}, false, Proxy(filepath.Join(behind, f.Name())))
				g = &gate{Door: &handover.Door{Socket: filepath.Join(folder, f.Name())}}
				g.Server = &http.Server{Handler: leaving(ctx, proxy), ReadHeaderTimeout: time.Minute, IdleTimeout: idleFor}
				open[f.Name()] = g
			}
			g.seen = now
		}
		for name, g := range open {
			if now.Sub(g.seen) > goneFor {
				g.Remove()
				delete(open, name)
				continue
			}
			// One that fails must not take the others with it.
			if err := g.Keep(); err != nil {
				log.Printf("%s: %v", name, err)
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

// leaving asks cloudflared for a new connection when another server takes over, so that it leads there.
func leaving(ctx context.Context, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ctx.Err() != nil {
			w.Header().Set("Connection", "close")
		}
		next.ServeHTTP(w, r)
	})
}

type buffers struct{ pool sync.Pool }

func (b *buffers) Get() []byte {
	if found, ok := b.pool.Get().(*[]byte); ok {
		return *found
	}
	return make([]byte, 32<<10)
}
func (b *buffers) Put(used []byte) { b.pool.Put(&used) }

var shared buffers

// Proxy passes everything on as it came. The app must not notice that there is something between.
func Proxy(socket string) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", "project"
			r.Out.URL.RawQuery = r.In.URL.RawQuery // also one that Go cannot read
			for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				if value, ok := r.In.Header[name]; ok { // Go takes them out, and cloudflared can be believed
					r.Out.Header[name] = value
				}
			}
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, "unix", socket)
			},
			DisableCompression:    true,
			MaxIdleConnsPerHost:   100,
			IdleConnTimeout:       90 * time.Second,
			ExpectContinueTimeout: time.Second,
		},
		FlushInterval: -1, // an app may send its answer little by little
		BufferPool:    &shared,
		ErrorLog:      log.New(io.Discard, "", 0), // of every visitor who goes away
		// Cloudflare then shows its own page, as it does when nobody is between.
		ErrorHandler: func(http.ResponseWriter, *http.Request, error) { panic(http.ErrAbortHandler) },
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex() // an app may answer while it still reads
		proxy.ServeHTTP(w, r)
	})
}
