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

// through leads all requests to a socket file, each on a connection of its own: Agent Pool ends one that waits, and a
// request that is just being sent there would be lost.
func through(socket string) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true, DisableCompression: true, // bodies are passed on as they are
	}
}

// UI passes requests on to the page of Agent Pool. Whoever may open it can do everything there.
func (p *Pool) UI() http.Handler {
	return forward(p.page, func(w http.ResponseWriter) { http.Error(w, ErrOff.Error(), http.StatusBadGateway) })
}

// API passes requests of tools such as Claude Code on. What gets in is decided by Agent Pool, in the same way as for
// devices that come through Cloudflare: see agent-pool/src/server/remote-gateway.mjs.
func (p *Pool) API() http.Handler {
	return forward(p.share, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		// In the words of the model API, which the tools can show.
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": "api_error", "message": "Agent Pool is not running on the VPS."}})
	})
}

func forward(socket string, off func(http.ResponseWriter)) http.Handler {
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
		Transport: through(socket),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				log.Printf("Agent Pool at %s: %v", socket, err)
			}
			off(w)
		},
	}
}
