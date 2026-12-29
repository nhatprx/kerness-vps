package server

import (
	"context"
	"fmt"
	"net/http"

	"vps-control/internal/store"
	"vps-control/internal/tunnel"
)

// Pool is Agent Pool, a program of its own on the VPS.
type Pool interface {
	Running(ctx context.Context) bool
	AddKey(ctx context.Context, name string) (key string, err error)
	FinishCodex(ctx context.Context, address string) error
	UI() http.Handler
	API() http.Handler
}

func (s *server) poolState(_ http.ResponseWriter, r *http.Request) (any, error) {
	return map[string]bool{"running": s.Pool.Running(r.Context())}, nil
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
	s.Monitor.Event(store.Auth, "Created an Agent Pool key for "+in.Name, true)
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
// shows it. It opens with the session of the dashboard, since cookies do not tell ports apart.
func (s *server) poolUI() http.Handler {
	next := http.NewCrossOriginProtection().Handler(s.requireSession(untilSignedOut(s.Pool.UI())))
	host := fmt.Sprintf("%s:%d", s.Network.Host(), tunnel.PoolPort)
	return s.devicesOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host && r.Host != tunnel.LocalPool { // blocks DNS rebinding
			fail(w, failure{http.StatusForbidden, "This address is not allowed"})
			return
		}
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("frame-ancestors http://%s http://%s", tunnel.LocalHost, s.Network.Host()))
		next.ServeHTTP(w, r)
	}))
}

// devicesOnly keeps out the agent, whose key is for the dashboard's /agent alone.
func (s *server) devicesOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if agent, err := s.Network.Authorize(r.RemoteAddr); err != nil || agent {
			fail(w, failure{http.StatusForbidden, "This device is not allowed"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// untilSignedOut ends requests that go on for long, such as live output, together with the session.
func untilSignedOut(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(currentSession(r).ctx, cancel)()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
