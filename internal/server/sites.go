package server

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"

	"vps-control/internal/domains"
	"vps-control/internal/sites"
	"vps-control/internal/siteserver"
	"vps-control/internal/store"
	"vps-control/internal/tunnel"
)

// StaticSites are websites that are published from GitHub.
type StaticSites interface {
	List() []sites.View
	Exists(name string) bool
	IsBuilding() bool
	Create(ctx context.Context, c sites.Config, env map[string]*string) error
	Update(ctx context.Context, c sites.Config, env map[string]*string) error
	Delete(ctx context.Context, name string) error
	Deploy(ctx context.Context, name string) error
	GoTo(name string, deployment int) error
	Log(name string, deployment int) (string, error)
}

func (s *server) listSites(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.viewSites(r.Context()), nil
}

type siteInput struct {
	sites.Config
	Env map[string]*string `json:"env"` // null keeps the stored value
}

func (s *server) createSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in siteInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.logged(r, "Add site "+in.Name, func(ctx context.Context) error { return s.StaticSites.Create(ctx, in.Config, in.Env) }); err != nil {
		return nil, err
	}
	return s.newSite(r, in.Name), nil
}

func (s *server) updateSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in siteInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.Name = r.PathValue("name")
	return nil, s.logged(r, "Change site "+in.Name, func(ctx context.Context) error { return s.StaticSites.Update(ctx, in.Config, in.Env) })
}

func (s *server) deleteSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name := r.PathValue("name")
	if in.Confirm != name {
		return nil, badRequest("The site name you typed does not match")
	}
	if err := s.logged(r, "Delete site "+name, func(ctx context.Context) error { return s.StaticSites.Delete(ctx, name) }); err != nil {
		return nil, err
	}
	// The site is gone either way, so this is reported on its own.
	if err := s.Domains.RemoveAll(context.WithoutCancel(r.Context()), domains.Domain{Site: name}); err != nil {
		s.event(r, store.Alert, "Domains of "+name+": "+err.Error(), false)
	}
	return nil, nil
}

func (s *server) deploySite(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("name")
	return nil, s.logged(r, "Deploy site "+name, func(ctx context.Context) error { return s.StaticSites.Deploy(ctx, name) })
}

func (s *server) goToDeployment(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Deployment int `json:"deployment"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name := r.PathValue("name")
	return nil, s.logged(r, fmt.Sprintf("Switch site %s to deployment %d", name, in.Deployment), func(context.Context) error {
		return s.StaticSites.GoTo(name, in.Deployment)
	})
}

func (s *server) siteLog(_ http.ResponseWriter, r *http.Request) (any, error) {
	number, _ := strconv.Atoi(r.FormValue("deployment")) // 0 does not exist
	text, err := s.StaticSites.Log(r.PathValue("name"), number)
	return logText{text}, err
}

// previews let the owner see a site without a domain. The scripts of a site are not to be trusted with the dashboard,
// so each site has an address like http://blog.localhost:8791. To a browser that is another website than localhost:
// it does not even send along the cookie of the dashboard, which it would for another port of the same name. A pass
// takes over: it opens one site, for as long as the session is good that it was made in.
type previews struct {
	mu     sync.Mutex
	passes map[string]pass
}

type pass struct {
	site    string // "" for the page of Agent Pool
	session session
	isLink  bool // in an address, so it works only once and not for long
}

const (
	previewCookie = "vps_preview"
	previewPath   = "/.vps-control/open"
	linkWithin    = time.Minute
)

func (p *previews) add(new pass) string {
	token := rand.Text()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.passes == nil {
		p.passes = map[string]pass{}
	}
	p.passes[token] = new
	forget := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.passes, token)
	}
	context.AfterFunc(new.session.ctx, forget)
	if new.isLink {
		time.AfterFunc(linkWithin, forget)
	}
	return token
}

func (p *previews) find(token, site string, isLink bool) (pass, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	found, ok := p.passes[token]
	if !ok || found.site != site || found.isLink != isLink {
		return pass{}, false
	}
	if isLink {
		delete(p.passes, token)
	}
	return found, true
}

func previewHost(site string) string { return site + "." + tunnel.LocalSites }

// openSite gives the address that opens a site in this browser. It works once.
func (s *server) openSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("name")
	switch {
	case !s.StaticSites.Exists(name):
		return nil, sites.ErrMissing
	case r.Host != tunnel.LocalHost:
		return nil, badRequest("A site without a domain opens only on a computer with vps-connect, at http://" + tunnel.LocalHost)
	}
	token := s.previews.add(pass{name, currentSession(r), true})
	return map[string]string{"url": "http://" + previewHost(name) + previewPath + "?pass=" + token}, nil
}

func (s *server) preview(w http.ResponseWriter, r *http.Request) {
	name, _, _ := strings.Cut(r.Host, ".")
	if r.Host != previewHost(name) || !s.StaticSites.Exists(name) { // blocks DNS rebinding
		fail(w, errBadAddress)
		return
	}
	if r.URL.Path == previewPath {
		if link, ok := s.previews.find(r.FormValue("pass"), name, true); ok {
			link.isLink = false
			http.SetCookie(w, &http.Cookie{Name: previewCookie, Value: s.previews.add(link), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	s.whileAllowed(s.withPass(name), previewProxy(name)).ServeHTTP(w, r)
}

// withPass asks for a pass, and for all that the session behind it needs at the dashboard.
func (s *server) withPass(site string) check {
	return func(r *http.Request) (session, error) {
		caller, err := s.caller(r)
		if err != nil {
			return session{}, errBadDevice
		}
		var found pass
		var ok bool
		if cookie, err := r.Cookie(previewCookie); err == nil {
			found, ok = s.previews.find(cookie.Value, site, false)
		}
		if !ok || !s.stillAllowed(found.session, caller, r, ownerOnly) {
			return session{}, failure{http.StatusUnauthorized, "Open this site from the dashboard"}
		}
		return found.session, nil
	}
}

func (s *server) stillAllowed(old session, caller tunnel.Caller, r *http.Request, allowed rule) bool {
	now, ok := s.Accounts.Find(old.person.ID)
	return ok && old.ctx.Err() == nil && old.from == (origin{device: caller.Device}) && old.person.ID == caller.Person && now.Epoch == old.person.Epoch && allowed(now, r)
}

// previewProxy asks the same web server that visitors get.
func previewProxy(name string) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", "site"
			r.Out.Header.Del("Cookie")
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", siteserver.Socket(name))
			},
			DisableKeepAlives:  true, // the transport is used once
			DisableCompression: true,
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			fail(w, failure{http.StatusBadGateway, "The web server for the sites does not answer. See the log of vps-control-sites.service on the Services page"})
		},
	}
}
