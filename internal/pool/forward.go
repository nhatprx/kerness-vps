package pool

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
)

// pageHost is one of the two names that the page of Agent Pool answers to. Nothing listens there.
const pageHost = "127.0.0.1:4747"

// errClosed says that nobody answers at a socket, or somebody else than Agent Pool.
type errClosed struct{ error }

func (e errClosed) Unwrap() error { return e.error }

// dial makes sure that Agent Pool itself is at the other end. The folder of its sockets is its own, and the dashboard may
// use Docker and Incus: a link to one of theirs would let somebody who has taken over Agent Pool become root. Its unit
// forbids links, and this is for the case that a way around that is found.
func (p *Pool) dial(ctx context.Context, socket string) (net.Conn, error) {
	conn, err := new(net.Dialer).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, errClosed{err}
	}
	if err := answeredBy(conn.(*net.UnixConn), p.user); err != nil {
		conn.Close()
		return nil, errClosed{err}
	}
	return conn, nil
}

// through leads all requests to a socket file, each on a connection of its own: Agent Pool ends one that waits, and a
// request that is just being sent there would be lost.
func (p *Pool) through(socket func() string) *http.Transport {
	return &http.Transport{
		DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return p.dial(ctx, socket()) },
		DisableKeepAlives: true, DisableCompression: true, // bodies are passed on as they are
	}
}

// UI passes requests on to the page of Agent Pool. Whoever may open it can do everything there.
func (p *Pool) UI() http.Handler {
	return p.forward(p.page, func(w http.ResponseWriter) { http.Error(w, ErrOff.Error(), http.StatusBadGateway) })
}

// API passes requests of tools such as Claude Code on. What gets in is decided by Agent Pool, in the same way as for
// devices that come through Cloudflare: see agent-pool/src/server/remote-gateway.mjs.
func (p *Pool) API() http.Handler {
	return p.forward(p.share, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		// In the words of the model API, which the tools can show.
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": "api_error", "message": "Agent Pool is not running on the VPS."}})
	})
}

func (p *Pool) forward(socket string, off func(http.ResponseWriter)) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: pageHost})
			// Browsers send the session of the dashboard to every port of localhost. Agent Pool must not see it.
			r.Out.Header.Del("Cookie")
		},
		ModifyResponse: func(r *http.Response) error {
			r.Header.Del("Set-Cookie") // and for the same reason it must not replace it
			return nil
		},
		Transport: p.through(func() string { return socket }),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				log.Printf("Agent Pool at %s: %v", socket, err)
			}
			off(w)
		},
	}
}
