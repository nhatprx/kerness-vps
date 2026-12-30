package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"vps-control/internal/cloudflare"
	"vps-control/internal/store"
	"vps-control/internal/tunnel"
)

// Cloudflare is the connection to the owner's account there. Domains and Auto-update IP use it.
type Cloudflare interface {
	State() cloudflare.State
	SignIn() (address string, err error)
	Finish(ctx context.Context, address string, accepts cloudflare.Accepts) error
	UseToken(ctx context.Context, token string, accepts cloudflare.Accepts) error
	UseClient(ctx context.Context, id string) error
	Disconnect(ctx context.Context) (left string, err error)
}

// cloudflareReturn is where Cloudflare sends the browser after signing in. The strict cookie does not come along from
// another website, so there is no session, and this does nothing but pass the answer on to our own page.
func cloudflareReturn(w http.ResponseWriter, r *http.Request) {
	answer, known := url.Values{}, r.URL.Query()
	for _, name := range []string{"code", "state", "error", "iss"} {
		if value := known.Get(name); value != "" && len(value) <= 2<<10 {
			answer.Set(name, value)
		}
	}
	// Not http.Redirect, which also writes the address into a page.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", "/#cloudflare/return?"+answer.Encode())
	w.WriteHeader(http.StatusSeeOther)
}

func (s *server) cloudflareState(http.ResponseWriter, *http.Request) (any, error) {
	return s.Cloudflare.State(), nil
}

func (s *server) signInToCloudflare(_ http.ResponseWriter, r *http.Request) (any, error) {
	address, err := s.Cloudflare.SignIn()
	if err != nil {
		return nil, err
	}
	// Cloudflare only knows the address of vps-connect. At any other, the owner copies the address of the last page.
	return map[string]any{"url": address, "returns": r.Host == tunnel.LocalHost}, nil
}

func (s *server) finishCloudflare(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Address string `json:"address"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.connectCloudflare(r, func(ctx context.Context) error { return s.Cloudflare.Finish(ctx, in.Address, s.fits) })
}

func (s *server) setCloudflareToken(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Token string `json:"token"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return s.connectCloudflare(r, func(ctx context.Context) error { return s.Cloudflare.UseToken(ctx, in.Token, s.fits) })
}

// connectCloudflare goes on when the page is closed, and then has everything done that waited for the connection.
func (s *server) connectCloudflare(r *http.Request, connect func(ctx context.Context) error) (any, error) {
	ctx := context.WithoutCancel(r.Context())
	if err := connect(ctx); err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Connected Cloudflare", true)
	if err := s.repairWithCloudflare(ctx); err != nil {
		return nil, err
	}
	return s.Cloudflare.State(), nil
}

// fits asks everything that uses the connection.
func (s *server) fits(ctx context.Context, client cloudflare.Client, zones []cloudflare.Zone) error {
	if err := s.Domains.Accepts(ctx, client, zones); err != nil {
		return err
	}
	return s.DynDNS.Accepts(ctx, client, zones)
}

func (s *server) repairWithCloudflare(ctx context.Context) error {
	if err := s.Domains.Repair(ctx); err != nil {
		return err
	}
	s.DynDNS.Refresh()
	return nil
}

func (s *server) repairCloudflare(_ http.ResponseWriter, r *http.Request) (any, error) {
	return nil, s.repairWithCloudflare(context.WithoutCancel(r.Context()))
}

func (s *server) setCloudflareClient(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		ID string `json:"id"` // empty removes it
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.Cloudflare.UseClient(context.WithoutCancel(r.Context()), strings.TrimSpace(in.ID)); err != nil {
		return nil, err
	}
	message := "Set the OAuth client for Cloudflare"
	if strings.TrimSpace(in.ID) == "" {
		message = "Removed the OAuth client for Cloudflare"
	}
	s.event(r, store.Auth, message, true)
	return s.Cloudflare.State(), nil
}

// disconnectCloudflare removes what is there in the order in which it was made, the connection last. It ends disconnected
// also when Cloudflare does not answer, and says what is left there.
func (s *server) disconnectCloudflare(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		RemoveDomains bool `json:"removeDomains"`
		RemoveAddress bool `json:"removeAddress"` // the record of Auto-update IP, which else goes on leading here
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if list := s.Domains.State().Domains; len(list) > 0 && !in.RemoveDomains {
		var names []string
		for _, d := range list {
			names = append(names, d.Name)
		}
		return nil, failure{http.StatusConflict, "These names still lead to this VPS: " + strings.Join(names, ", ")}
	}
	var left []string
	err := s.logged(r, "Disconnect Cloudflare", func(ctx context.Context) error {
		rest, err := s.Domains.Disconnect(ctx)
		s.closeDoors() // their names are gone
		left = append(left, rest...)
		for _, disconnect := range []func() (string, error){
			func() (string, error) { return s.DynDNS.Disconnect(ctx, in.RemoveAddress) },
			func() (string, error) { return s.Cloudflare.Disconnect(ctx) },
		} {
			if err != nil { // with the disk of the VPS, so the owner has to try again, and needs the connection for that
				return errors.New(strings.Join(append([]string{err.Error()}, left...), ". "))
			}
			var one string
			if one, err = disconnect(); one != "" {
				left = append(left, one)
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"left": strings.Join(left, ". ")}, nil
}
