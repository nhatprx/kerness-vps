package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"vps-control/internal/domains"
	"vps-control/internal/project"
	"vps-control/internal/sites"
	"vps-control/internal/siteserver"
	"vps-control/internal/store"
	"vps-control/internal/traffic"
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
	Share(ownerOf func(site string) string, room func(ctx context.Context, site string) (int64, error))
	GoTo(name string, deployment int) error
	Log(name string, deployment int) (string, error)
}

func (s *server) listSites(_ http.ResponseWriter, r *http.Request) (any, error) {
	if key := agentOf(r); key != nil {
		return s.sitesForAgent(*key, visitor(r)), nil
	}
	return s.viewSites(visitor(r)), nil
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
	if err := s.mayStill(r, developer); err != nil {
		return nil, err
	}
	if err := checkName(in.Name, sites.ErrBadName); err != nil {
		return nil, err
	}
	if err := mayRead(r, nil, readByGitHub(in.Config)); err != nil {
		return nil, err
	}
	note := ""
	err := s.logged(r, "Add static site "+in.Name, func(ctx context.Context) error {
		found, releaseName, err := s.newName(r, in.Name)
		note = found
		isTaken := errors.Is(err, errNameTaken)
		if err != nil && !isTaken {
			return err
		}
		defer releaseName()
		return s.makeSite(ctx, r, in, isTaken)
	})
	if key := agentOf(r); err == nil && key != nil {
		err = s.AgentKeys.Include(key.ID, in.Name)
	}
	return created{true, note}, appError(r, err)
}

func (s *server) updateSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in siteInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if agentOf(r) != nil {
		now := s.siteNow(r.PathValue("name"))
		if err := mayRead(r, readByGitHub(now.Config), readByGitHub(in.Config)); err != nil {
			return nil, err
		}
		in.Env = keepVariables(now.Env, in.Env)
	}
	return s.changeSite(r, "Change static site", func(ctx context.Context, name string) error {
		in.Name = name
		return s.StaticSites.Update(asVisitor(ctx, r), in.Config, in.Env)
	})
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
		return nil, badRequest("The instance name you typed does not match")
	}
	release, err := s.holdSite(r, ownSite)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := s.logged(r, "Delete static site "+name, func(ctx context.Context) error { return s.StaticSites.Delete(ctx, name) }); err != nil {
		return nil, appError(r, err)
	}
	if err := s.Accounts.ForgetSite(name); err != nil {
		s.event(r, store.Alert, "Permissions on static site "+name+": "+err.Error(), false)
	}
	if err := s.AgentKeys.ForgetProject(name); err != nil {
		s.event(r, store.Alert, "Keys for agents of static site "+name+": "+err.Error(), false)
	}
	s.requests.checkAgain()
	if err := s.Stats.Forget(traffic.OfSite, name); err != nil {
		s.event(r, store.Alert, "The statistics of "+name+": "+err.Error(), false)
	}
	// The site is gone either way, so this is reported on its own.
	if err := s.Domains.RemoveAll(context.WithoutCancel(r.Context()), domains.Domain{Site: name}); err != nil {
		s.event(r, store.Alert, "Domains of "+name+": "+err.Error(), false)
	}
	return nil, nil
}

func (s *server) deploySite(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.changeSite(r, "Deploy static site", s.StaticSites.Deploy)
}

func (s *server) goToDeployment(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Deployment int `json:"deployment"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.changeSite(r, fmt.Sprintf("Switch to deployment %d of static site", in.Deployment), func(_ context.Context, name string) error {
		return s.StaticSites.GoTo(name, in.Deployment)
	})
}

func (s *server) siteLog(_ http.ResponseWriter, r *http.Request) (any, error) {
	number, _ := strconv.Atoi(r.FormValue("deployment")) // 0 does not exist
	text, err := s.StaticSites.Log(r.PathValue("name"), number)
	return logText{text}, appError(r, err)
}

// previews let the owner see a site without a domain, or a port of a project. Their scripts are not to be trusted with the
// dashboard, so each has an address like http://blog.localhost:8791 or http://3000-shop.localhost:8791. The name of a site
// begins with a letter, so one is never taken for the other. To a browser that is another website than localhost:
// it does not even send along the cookie of the dashboard, which it would for another port of the same name. A pass
// takes over: it opens one site, for as long as the session is good that it was made in.
type previews struct {
	mu     sync.Mutex
	passes map[string]pass
}

type pass struct {
	site    string // or PORT-PROJECT, or "" for the page of Agent Pool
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
		return nil, badRequest("A static site without a domain opens only on a computer with vps-connect, at http://" + tunnel.LocalHost)
	}
	token := s.previews.add(pass{name, currentSession(r), true})
	return map[string]string{"url": "http://" + previewHost(name) + previewPath + "?pass=" + token}, nil
}

// openProject gives the address that opens a port of a project in this browser. It works once.
func (s *server) openProject(_ http.ResponseWriter, r *http.Request) (any, error) {
	name, port := r.PathValue("project"), r.PathValue("port")
	number, err := strconv.Atoi(port)
	switch {
	case err != nil || strconv.Itoa(number) != port:
		return nil, badRequest("The port must be from 1 to 65535")
	case r.Host != tunnel.LocalHost:
		return nil, badRequest("An app without a domain opens only on a computer with vps-connect, at http://" + tunnel.LocalHost)
	}
	if err := s.Projects.OpenView(context.WithoutCancel(r.Context()), name, number); err != nil {
		return nil, err
	}
	target := port + "-" + name
	token := s.previews.add(pass{target, currentSession(r), true})
	return map[string]string{"url": "http://" + previewHost(target) + previewPath + "?pass=" + token}, nil
}

// viewOf reads what openProject has made.
func viewOf(target string) (port int, name string, ok bool) {
	first, name, _ := strings.Cut(target, "-")
	port, err := strconv.Atoi(first)
	return port, name, err == nil && port > 0 && port <= 65535 && strconv.Itoa(port) == first && siteserver.ValidName.MatchString(name)
}

func (s *server) preview(w http.ResponseWriter, r *http.Request) {
	name, _, _ := strings.Cut(r.Host, ".")
	port, shown, isProject := viewOf(name)
	if r.Host != previewHost(name) || !isProject && !s.StaticSites.Exists(name) { // blocks DNS rebinding
		fail(w, errBadAddress)
		return
	}
	proxy := previewProxy(name)
	if isProject {
		proxy = viewProxy(shown, port)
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
	s.whileAllowed(s.withPass(name), proxy).ServeHTTP(w, r)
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
			return session{}, failure{http.StatusUnauthorized, "Open this from the dashboard"}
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
	return proxyTo(siteserver.Socket(name), func(h http.Header) { h.Del("Cookie") }, nil,
		"The web server for the static sites does not answer. See the log of vps-control-sites.service on the Services page")
}

// viewProxy asks an app in a project. It gets its own cookies, but not the pass. An app that sends people to HTTPS does so
// because of the header X-Forwarded-Proto, and gets none.
func viewProxy(name string, port int) http.Handler {
	return viewOn(project.ViewSocket(name, port), fmt.Sprintf("Nothing answers at port %d of the instance %s. Is the app running, and is this its port?", port, name))
}

func viewOn(socket, otherwise string) http.Handler {
	return proxyTo(socket, func(h http.Header) {
		r := http.Request{Header: h}
		cookies := r.Cookies()
		h.Del("Cookie")
		for _, cookie := range cookies {
			if cookie.Name != previewCookie {
				r.AddCookie(cookie)
			}
		}
	}, func(answer *http.Response) error {
		answer.Header["Set-Cookie"] = slices.DeleteFunc(answer.Header["Set-Cookie"], func(line string) bool {
			name, _, _ := strings.Cut(line, "=")
			return strings.TrimSpace(name) == previewCookie
		})
		return nil
	}, otherwise)
}

func proxyTo(socket string, clean func(http.Header), change func(*http.Response) error, otherwise string) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", "site"
			clean(r.Out.Header)
		},
		ModifyResponse: change,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socket)
			},
			DisableKeepAlives:  true, // the transport is used once
			DisableCompression: true,
		},
		FlushInterval: -1, // an app may send its answer little by little
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			fail(w, failure{http.StatusBadGateway, otherwise})
		},
	}
}
