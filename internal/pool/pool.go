// Package pool talks to Agent Pool, which runs as a service of its own on the VPS and listens on loopback only.
package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

const (
	// Where Agent Pool listens; see internal/poolsetup/agent-pool.service.
	UIAddress  = "127.0.0.1:4747"
	APIAddress = "127.0.0.1:3466"
	// codexAddress is only open while Agent Pool waits for a Codex sign-in. OpenAI accepts no other port.
	codexAddress = "127.0.0.1:1455"
	codexPath    = "/auth/callback"

	answerWithin = 20 * time.Second
)

var (
	ErrOff        = errors.New("Agent Pool is not running on the VPS")
	ErrNoSignIn   = errors.New("Agent Pool is not waiting for a Codex sign-in. Click Add account, then Codex, sign in again, and paste the address within 2 minutes")
	ErrBadAddress = errors.New("This is not the right address. Copy the whole address of the page that did not open. It starts with http://localhost:1455/auth/callback")
	ErrOldAddress = errors.New("This address is from another sign-in. Open the sign-in link in Agent Pool again")
)

// RefusedError is Agent Pool's own reason, in its own words.
type RefusedError struct{ Reason string }

func (e RefusedError) Error() string { return "Agent Pool said no: " + e.Reason }

type Pool struct {
	ui, api, codex string
	client         *http.Client
}

func New(uiAddress, apiAddress string) *Pool {
	return &Pool{ui: uiAddress, api: apiAddress, codex: codexAddress, client: &http.Client{Transport: transport(), Timeout: answerWithin}}
}

// transport never takes a proxy from the environment, and passes bodies on as they are.
func transport() *http.Transport {
	return &http.Transport{DisableCompression: true, IdleConnTimeout: time.Minute}
}

func (p *Pool) Running(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", p.ui)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// pageToken is in the page of Agent Pool, new at each start, and its API asks for it.
var pageToken = regexp.MustCompile(`const TOKEN = '([\w-]+)'`)

// AddKey makes the key of one device. Agent Pool shows it only this once.
func (p *Pool) AddKey(ctx context.Context, name string) (key string, err error) {
	page, _, err := p.do(ctx, http.MethodGet, "/", "", nil)
	if err != nil {
		return "", err
	}
	token := pageToken.FindSubmatch(page)
	if token == nil {
		return "", errors.New("The dashboard cannot read the page of Agent Pool")
	}
	in, err := json.Marshal(map[string]string{"name": name})
	if err != nil {
		return "", err
	}
	raw, status, err := p.do(ctx, http.MethodPost, "/api/remote/device-add", string(token[1]), in)
	if err != nil {
		return "", err
	}
	var out struct{ Key, Error string }
	if err := json.Unmarshal(raw, &out); err != nil || status != http.StatusOK || out.Key == "" {
		if out.Error == "" {
			out.Error = fmt.Sprintf("error %d", status)
		}
		return "", RefusedError{out.Error}
	}
	return out.Key, nil
}

func (p *Pool) do(ctx context.Context, method, path, token string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://"+p.ui+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	if token != "" {
		req.Header.Set("X-Ui-Token", token)
	}
	res, err := p.client.Do(req)
	if err != nil {
		return nil, 0, ErrOff
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return raw, res.StatusCode, err
}

// FinishCodex hands over the address at which a Codex sign-in ended. OpenAI sends the browser to localhost, which is
// the owner's computer and not the VPS. The address holds a one-time code, so no error may quote it.
func (p *Pool) FinishCodex(ctx context.Context, address string) error {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") { // some browsers hide it
		address = "http://" + address
	}
	u, err := url.Parse(address)
	if err != nil || u.Host != "localhost:1455" || u.Path != codexPath || !u.Query().Has("state") {
		return ErrBadAddress
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+p.codex+codexPath+"?"+u.Query().Encode(), nil)
	if err != nil {
		return ErrBadAddress
	}
	res, err := p.client.Do(req)
	if err != nil {
		return ErrNoSignIn
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ErrOldAddress
	}
	return nil
}

// UI passes requests on to the page of Agent Pool. Whoever may open it can do everything there.
func (p *Pool) UI() http.Handler {
	return forward(p.ui, func(w http.ResponseWriter) { http.Error(w, ErrOff.Error(), http.StatusBadGateway) })
}

// API passes requests of tools such as Claude Code on to the proxy of Agent Pool. The proxy trusts callers from its own
// machine without a key, unless a header says that the request was forwarded. So that header is always set, and a
// request without a key does not get that far. Its control routes stay on the VPS.
func (p *Pool) API() http.Handler {
	next := forward(p.api, func(w http.ResponseWriter) {
		refuse(w, http.StatusServiceUnavailable, "Agent Pool: the proxy on the VPS is off.")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("X-Api-Key") == "":
			refuse(w, http.StatusUnauthorized, "Agent Pool: this device has no key (x-api-key).")
		case r.Method == http.MethodConnect || !strings.HasPrefix(r.URL.Path, "/"):
			refuse(w, http.StatusBadRequest, "Agent Pool: the address must be a path.")
		case isControl(r.URL.Path):
			refuse(w, http.StatusForbidden, "Agent Pool: control routes are only available on the VPS.")
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func isControl(route string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(path.Clean(strings.ToLower(route)), "/"), "/")
	return first == "teamclaude" || first == "teamrouter"
}

// refuse answers in the words of the model API, which the tools can show.
func refuse(w http.ResponseWriter, status int, message string) {
	kind := "api_error"
	if status == http.StatusUnauthorized {
		kind = "authentication_error"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": message}})
}

func forward(address string, off func(http.ResponseWriter)) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: address})
			r.SetXForwarded()
			// Browsers send the session of the dashboard to every port of localhost. Agent Pool must not see it.
			r.Out.Header.Del("Cookie")
		},
		ModifyResponse: func(r *http.Response) error {
			r.Header.Del("Set-Cookie") // and for the same reason it must not replace it
			return nil
		},
		Transport: transport(),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				log.Printf("Agent Pool at %s: %v", address, err)
			}
			off(w)
		},
	}
}
