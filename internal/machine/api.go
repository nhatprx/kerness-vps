//go:build linux || darwin

package machine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"
)

// The sockets of a supervisor. On macOS both are for root only. On Linux the agent may use the first one.
const (
	controlSocket = "control.sock"
	consoleSocket = "console.sock"
	agentGroup    = "vps-agent"
	withAgent     = "vps" // the main VPS. No other one has an agent on this computer
)

const longestRequest = 4 << 10

// answer opens both sockets. The result closes them.
func (v *supervisor) answer() (func(), error) {
	control, err := listen(filepath.Join(v.run, controlSocket))
	if err != nil {
		return nil, err
	}
	viewers, err := listen(filepath.Join(v.run, consoleSocket))
	if err != nil {
		control.Close()
		return nil, err
	}
	if group, err := user.LookupGroup(agentGroup); err == nil && v.Name == withAgent {
		id, _ := strconv.Atoi(group.Gid)
		if err := errors.Join(os.Chown(control.Addr().String(), -1, id), os.Chmod(control.Addr().String(), 0o660)); err != nil {
			log.Printf("The agent cannot talk to this program: %v", err)
		}
	}
	server := &http.Server{Handler: v.routes(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: longestRequest}
	go server.Serve(control)
	go v.console.serve(viewers)
	return func() { viewers.Close(); server.Close() }, nil
}

func listen(path string) (net.Listener, error) {
	_ = os.Remove(path) // from before a crash
	return net.Listen("unix", path)
}

func (v *supervisor) routes() http.Handler {
	routes := http.NewServeMux()
	routes.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, v.status()) })
	routes.HandleFunc("POST /start", func(w http.ResponseWriter, _ *http.Request) { v.do(w, v.startVPS) })
	routes.HandleFunc("POST /stop", func(w http.ResponseWriter, _ *http.Request) {
		// It waits for its turn. A VPS that was taken over could otherwise ask for one change after the other, and the
		// owner could never stop it.
		v.busy.Lock()
		v.doNow(w, v.stopVPS)
	})
	routes.HandleFunc("PUT /share", func(w http.ResponseWriter, r *http.Request) {
		var want Share
		in := json.NewDecoder(http.MaxBytesReader(w, r.Body, longestRequest))
		in.DisallowUnknownFields()
		if err := in.Decode(&want); err != nil {
			refuse(w, http.StatusBadRequest, errors.New("The request is not understood"))
			return
		}
		if _, err := in.Token(); err != io.EOF {
			refuse(w, http.StatusBadRequest, errors.New("The request is not understood"))
			return
		}
		if err := v.latest().allows(want); err != nil {
			refuse(w, http.StatusConflict, err)
			return
		}
		v.do(w, func(ctx context.Context) error { return v.change(ctx, want) })
	})
	return routes
}

// do has loop do something, and answers when it is done. That does not end when the caller leaves: the agent talks to the
// VPS, and loses that connection in the middle of a change.
func (v *supervisor) do(w http.ResponseWriter, what func(context.Context) error) {
	if !v.busy.TryLock() {
		refuse(w, http.StatusConflict, errors.New("Another change is in progress. Wait until it is done, then try again"))
		return
	}
	v.doNow(w, what)
}

// doNow is for whoever has locked busy, and unlocks it.
func (v *supervisor) doNow(w http.ResponseWriter, what func(context.Context) error) {
	defer v.busy.Unlock()
	a := ask{do: what, done: make(chan error, 1)}
	select {
	case v.asks <- a:
	case <-v.over:
		refuse(w, http.StatusConflict, errLeaving)
		return
	}
	if err := <-a.done; err != nil {
		refuse(w, http.StatusConflict, err)
		return
	}
	reply(w, http.StatusOK, struct{}{})
}

func refuse(w http.ResponseWriter, code int, err error) {
	reply(w, code, map[string]string{"error": err.Error()})
}

func reply(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}
