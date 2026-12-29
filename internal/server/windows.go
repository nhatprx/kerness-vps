package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/coder/websocket"

	"vps-control/internal/host"
	"vps-control/internal/store"
)

// Windows is the machine that runs the VPS, reached through its agent.
type Windows interface {
	Serve(ctx context.Context, conn *websocket.Conn)
	State(ctx context.Context) (host.State, error)
	Configure(ctx context.Context, c host.Config, restart bool) (restarting bool, err error)
}

// agentOnly is the only thing that the agent's key opens.
func (s *server) agentOnly(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != host.Path {
		fail(w, failure{http.StatusForbidden, "Not allowed"})
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	s.Windows.Serve(s.sessions.base, conn)
}

func (s *server) hostState(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Windows.State(r.Context())
}

func (s *server) configureHost(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		host.Config
		Restart bool `json:"restart"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	restarting, err := s.Windows.Configure(context.WithoutCancel(r.Context()), in.Config, in.Restart)
	if errors.Is(err, host.ErrNeedsRestart) {
		return nil, err // only a question so far
	}
	label := fmt.Sprintf("Change VPS resources to %d vCPU and %d to %d GB RAM", in.CPU, in.MinGB, in.MaxGB)
	switch {
	case err != nil:
		label += ": " + err.Error()
	case restarting:
		label += ". The VPS is shutting down and will start again"
	}
	s.Monitor.Event(store.Action, label, err == nil)
	return map[string]bool{"restarting": restarting}, err
}

func (s *server) replaceAgent(http.ResponseWriter, *http.Request) (any, error) {
	file, err := s.Network.ReplaceAgent()
	if err != nil {
		return nil, err
	}
	s.Monitor.Event(store.Auth, "Created a new key file for the Windows computer", true)
	return map[string]string{"file": file}, nil
}
