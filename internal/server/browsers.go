package server

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"net/http"
	"regexp"
	"sync"
	"time"

	"vps-control/internal/browsers"
	"vps-control/internal/github"
	"vps-control/internal/store"
)

// At the door of the owner, an allowed address is not enough: everybody in the same home has it. So the owner also approves
// each browser there, from a place that is trusted already. Until then, nothing of the dashboard answers it.

const (
	browserCookie = "__Host-vps_browser"
	askPath       = "/api/this-browser"
	askTellEvery  = 10 * time.Minute // strangers must not fill the history
)

// errUnknownBrowser makes a page of the dashboard that is still open load itself again, as the end of a session does.
var errUnknownBrowser = failure{http.StatusUnauthorized, "This browser is not approved. Open this address in it, and approve it on a device that is signed in"}

func browserOf(r *http.Request) (hash string) {
	c, err := r.Cookie(browserCookie)
	if err != nil {
		return ""
	}
	return browsers.Hash(c.Value)
}

func setBrowser(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{Name: browserCookie, Value: token, Path: "/", MaxAge: int(browsers.Life.Seconds()), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

// keepBrowser lets the cookie begin its time again.
func keepBrowser(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(browserCookie); err == nil {
		setBrowser(w, c.Value)
	}
}

// The page needs nothing else from here. Its script and its style are named by their hashes, so nothing else can run in it.
//
//go:embed waiting.html
var waitingPage []byte

var waitingPolicy = "default-src 'none'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; script-src " + hashIn("script") + "; style-src " + hashIn("style")

func hashIn(tag string) string {
	sum := sha256.Sum256(regexp.MustCompile("(?s)<" + tag + ">(.*)</" + tag + ">").FindSubmatch(waitingPage)[1])
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// forUnknown is all that a browser gets that is not approved. A program with a key is no browser and has no cookie: it goes on
// to the routes for keys, where the key is checked before anything else and the cookie of a session never counts.
func (s *server) forUnknown(private http.Handler) http.Handler {
	programs := http.NewServeMux()
	programs.Handle("/api/", private)
	s.serveAgents(programs)
	unknown := http.NewServeMux()
	unknown.Handle("POST "+askPath, api(s.askForBrowser))
	// Also for an approved browser that follows a link from another website: the strict cookie does not come along then. The
	// script asks again from here, where it does, and goes on.
	page := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", waitingPolicy)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(waitingPage) // the client is gone if this fails
	})
	unknown.Handle("GET /{$}", page)
	unknown.Handle("GET "+github.ReturnPath, page)
	unknown.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fail(w, errUnknownBrowser) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, hasKey := secretOf(r); hasKey {
			programs.ServeHTTP(w, r)
			return
		}
		unknown.ServeHTTP(w, r)
	})
}

// askers remembers when the history last said that a browser waits.
type askers struct {
	mu   sync.Mutex
	told time.Time
}

func (a *askers) mayTell() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Since(a.told) < askTellEvery {
		return false
	}
	a.told = time.Now()
	return true
}

// askForBrowser tells a browser how it is with it, and with "ask" makes a request for it. The cookie is set here and not with
// the page, because an approved browser can get the page without its cookie, and would lose it.
func (s *server) askForBrowser(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Ask  bool   `json:"ask"`
		Word string `json:"word"` // from reserveBrowser
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	v, _ := visitOf(r)
	state, one := s.Browsers.Look(v.browser)
	if in.Ask && state == browsers.IsEnded {
		kind, token := browsers.KindOf(r.UserAgent()), ""
		if state, one, token = s.Browsers.Ask(v.browser, kind, v.address.String(), v.place(), in.Word); token != "" {
			setBrowser(w, token)
			if s.askers.mayTell() {
				s.Monitor.Event(store.Auth, one.Kind+" at "+one.Address+" asks to open "+r.Host+". Look at the page Devices", true)
			}
		}
	}
	return map[string]string{"state": string(state), "code": one.Code}, nil
}

// browserView and requestView never have a hash.
type browserView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Approved    int64  `json:"approved"`
	LastSeen    int64  `json:"lastSeen"`
	LastAddress string `json:"lastAddress"`
	IsCurrent   bool   `json:"isCurrent"`
}

type requestView struct {
	ID      string `json:"id"`
	Code    string `json:"code"`
	Kind    string `json:"kind"`
	Address string `json:"address"`
	At      int64  `json:"at"`
	Until   int64  `json:"until"`
}

func (s *server) browsers(_ http.ResponseWriter, r *http.Request) (any, error) {
	current, list, waiting := currentSession(r).from.browser, []browserView{}, []requestView{}
	for _, b := range s.Browsers.Approved() {
		list = append(list, browserView{b.ID, b.Name, b.Kind, b.Approved.UnixMilli(), b.LastSeen.UnixMilli(), b.LastAddress, b.ID == current})
	}
	for _, one := range s.Browsers.Waiting() {
		waiting = append(waiting, requestView{one.ID, one.Code, one.Kind, one.Address, one.At.UnixMilli(), one.Until().UnixMilli()})
	}
	return map[string]any{"approved": list, "waiting": waiting}, nil
}

// reserveBrowser is for the owner who reads on the other device that too many wait.
func (s *server) reserveBrowser(http.ResponseWriter, *http.Request) (any, error) {
	word, until := s.Browsers.Reserve()
	return map[string]any{"word": word, "until": until.UnixMilli()}, nil
}

func (s *server) approveBrowser(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Code string `json:"code"` // the owner has compared it
		Name string `json:"name"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	one, err := s.Browsers.Approve(r.PathValue("id"), in.Code, in.Name)
	if err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Approved the browser "+one.Name+" ("+one.Kind+" at "+one.LastAddress+")", true)
	return nil, nil
}

func (s *server) refuseBrowser(_ http.ResponseWriter, r *http.Request) (any, error) {
	one, err := s.Browsers.Refuse(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Refused "+one.Kind+" at "+one.Address, true)
	return nil, nil
}

// removeBrowser ends its sessions, and what is open in it.
func (s *server) removeBrowser(_ http.ResponseWriter, r *http.Request) (any, error) {
	gone, err := s.Browsers.Remove(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	s.sessions.endWhere(func(one session) bool { return one.from.browser == gone.ID })
	s.requests.checkAgain()
	s.event(r, store.Auth, "Removed the browser "+gone.Name, true)
	return nil, nil
}
