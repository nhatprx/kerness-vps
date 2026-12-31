package traffic

import (
	"context"
	"errors"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
	return serve(ctx, behind, folder, counter, normalLimits(), ready)
}

func serve(ctx context.Context, behind, folder string, counter *Counter, most limits, ready func()) error {
	type gate struct {
		*handover.Door
		seen    time.Time
		project string
	}
	all, shares := &room{limits: most}, map[string]*share{}
	open := map[string]*gate{}
	always := &gate{Door: handover.New(filepath.Join(folder, readyFile), &http.Server{ReadHeaderTimeout: time.Second, Handler: http.NotFoundHandler()})}
	open[readyFile] = always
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
	for tries := 0; ; tries++ {
		files, err := os.ReadDir(behind)
		if err != nil {
			return err
		}
		now, failed := time.Now(), false
		always.seen = now
		for _, f := range files {
			name, port, ok := parse(f.Name())
			if !ok {
				continue
			}
			g := open[f.Name()]
			if g == nil {
				s := shares[name]
				if s == nil {
					s = all.share(behind, name)
					shares[name] = s
				}
				s.ports++
				// The limit of time for a head is in meter. One here would also end connections that nobody has used yet, while
				// cloudflared may be about to.
				server := &http.Server{Handler: counter.Count(Target{Kind: OfProject, Name: name, Port: port}, false, s.guard(s.proxy(port))),
					ReadHeaderTimeout: idleFor, IdleTimeout: idleFor, MaxHeaderBytes: mostHead}
				watch(server)
				g = &gate{Door: handover.New(filepath.Join(folder, f.Name()), server), project: name}
				g.Wrap = func(l net.Listener) net.Listener { return listener{l, s} }
				open[f.Name()] = g
			}
			g.seen = now
		}
		for name, g := range open {
			if now.Sub(g.seen) > goneFor {
				g.Remove()
				delete(open, name)
				s := shares[g.project]
				if s.ports--; s.ports == 0 {
					s.transport.CloseIdleConnections()
					delete(shares, g.project)
				}
				continue
			}
			// One that fails must not take the others with it.
			if err := g.Keep(); err != nil {
				failed = true
				log.Printf("%s: %v", name, err)
			}
		}
		// The one from before ends then, so it waits for one that fails, but not for ever.
		if ready != nil && (!failed || tries >= 10) {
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

type buffers struct{ pool sync.Pool }

func (b *buffers) Get() []byte {
	if found, ok := b.pool.Get().(*[]byte); ok {
		return *found
	}
	return make([]byte, 32<<10)
}
func (b *buffers) Put(used []byte) { b.pool.Put(&used) }

var shared buffers

func transportTo(s *share, behind, name string) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			port, _, _ := net.SplitHostPort(address)
			conn, err := (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, "unix", filepath.Join(behind, name+"."+port+".sock"))
			if err != nil {
				return nil, err
			}
			m := &meter{Conn: conn, share: s}
			m.shrink()
			return m, nil
		},
		DisableCompression:     true,
		MaxIdleConns:           mostIdle,
		MaxIdleConnsPerHost:    mostIdle,
		MaxResponseHeaderBytes: mostHead,
		IdleConnTimeout:        90 * time.Second,
		ExpectContinueTimeout:  time.Second,
	}
}

// passing is a request on its way.
type passing struct {
	app             *meter
	isLong, isLarge bool
}

type passingKey struct{}

// proxy passes everything on as it came. The app must not notice that there is something between.
func (s *share) proxy(port int) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", strconv.Itoa(port)
			r.Out.URL.RawQuery = r.In.URL.RawQuery // also one that Go cannot read
			for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				if value, ok := r.In.Header[name]; ok { // Go takes them out, and cloudflared can be believed
					r.Out.Header[name] = value
				}
			}
		},
		Transport: s.transport,
		ModifyResponse: func(res *http.Response) error {
			p := res.Request.Context().Value(passingKey{}).(*passing)
			p.isLarge = p.app.handOver()
			if res.StatusCode < 100 { // nothing can be done with that
				return errors.New("The app answers with a status that does not exist")
			}
			kind, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
			if res.StatusCode == http.StatusSwitchingProtocols || strings.EqualFold(strings.TrimSpace(kind), "text/event-stream") {
				if !s.take(&s.room.long, &s.long) {
					return errFull
				}
				p.isLong = true
			}
			return nil
		},
		FlushInterval: -1, // an app may send its answer little by little
		BufferPool:    &shared,
		ErrorLog:      log.New(io.Discard, "", 0), // of every visitor who goes away
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, errFull) {
				sayFull(w)
				return
			}
			// Cloudflare then shows its own page, as it does when nobody is between.
			panic(http.ErrAbortHandler)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex() // an app may answer while it still reads
		p := &passing{}
		defer func() {
			if p.isLarge {
				s.giveBack(&s.room.heads, &s.heads)
			}
			if p.isLong {
				s.giveBack(&s.room.long, &s.long)
			}
		}()
		ctx := httptrace.WithClientTrace(context.WithValue(r.Context(), passingKey{}, p), &httptrace.ClientTrace{GotConn: func(got httptrace.GotConnInfo) {
			p.app = got.Conn.(*meter)
			p.app.expectHead()
		}, Got1xxResponse: func(int, textproto.MIMEHeader) error { // the real answer comes after it
			p.app.expectHead()
			return nil
		}})
		proxy.ServeHTTP(w, r.WithContext(ctx))
	})
}
