package server

import (
	"context"
	"fmt"
	"net/http"

	"vps-control/internal/poolsetup"
	"vps-control/internal/store"
	"vps-control/internal/tunnel"
)

// Pool is Agent Pool, a program of its own on the VPS.
type Pool interface {
	AddKey(ctx context.Context, name string) (key string, err error)
	FinishCodex(ctx context.Context, address string) error
	UI() http.Handler
	API() http.Handler
}

// PoolSetup installs, updates and removes Agent Pool. Its work goes on after the answer, and State tells how it goes.
type PoolSetup interface {
	State(ctx context.Context) poolsetup.State
	Install(repository string) error
	Check(ctx context.Context, repository string) error
	Remove(withAccounts bool) error
}

func (s *server) poolState(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.PoolSetup.State(r.Context()), nil
}

type poolSource struct {
	Repository string `json:"repository"`
}

func (s *server) installPool(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in poolSource
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.PoolSetup.Install(in.Repository); err != nil {
		return nil, err
	}
	s.event(r, store.Action, "Started to install the newest Agent Pool from "+in.Repository, true)
	return nil, nil
}

func (s *server) checkPool(w http.ResponseWriter, r *http.Request) (any, error) {
	var in poolSource
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.PoolSetup.Check(r.Context(), in.Repository); err != nil {
		return nil, err
	}
	return s.poolState(w, r)
}

func (s *server) removePool(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		DeleteAccounts *bool `json:"deleteAccounts"` // has to be said either way
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.DeleteAccounts == nil {
		return nil, badRequest("Choose whether to keep the accounts")
	}
	if err := s.PoolSetup.Remove(*in.DeleteAccounts); err != nil {
		return nil, err
	}
	label := "Started to remove Agent Pool, but not its accounts"
	if *in.DeleteAccounts {
		label = "Started to delete Agent Pool with its accounts"
	}
	s.event(r, store.Action, label, true)
	return nil, nil
}

func (s *server) addPoolKey(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	key, err := s.Pool.AddKey(r.Context(), in.Name)
	if err != nil {
		return nil, err
	}
	s.event(r, store.Auth, "Created an Agent Pool key for "+in.Name, true)
	return map[string]string{"key": key}, nil
}

func (s *server) finishCodex(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Address string `json:"address"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return nil, s.Pool.FinishCodex(r.Context(), in.Address)
}

// poolUI is the page of Agent Pool, on a port of its own: as another origin it cannot reach into the dashboard that
// shows it. It opens on the owner's devices, with the owner's session in the dashboard, since cookies do not tell ports apart.
func (s *server) poolUI() http.Handler {
	next := http.NewCrossOriginProtection().Handler(s.whileAllowed(s.signedIn(ownerOnly), s.Pool.UI()))
	host := fmt.Sprintf("%s:%d", s.Network.Host(), tunnel.PoolPort)
	return s.whileAllowed(s.ownersDevice, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host && r.Host != tunnel.LocalPool { // blocks DNS rebinding
			fail(w, errBadAddress)
			return
		}
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("frame-ancestors http://%s http://%s", tunnel.LocalHost, s.Network.Host()))
		next.ServeHTTP(w, r)
	}))
}
