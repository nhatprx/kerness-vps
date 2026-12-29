//go:build linux || darwin

package machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"runtime"

	"vps-control/internal/host"
)

// Client talks to the supervisor of one VPS. The agent uses it as its VM, and setup for its commands.
type Client struct {
	Socket string // see Open
}

// Open is the client for the VPS with this name. It does not connect yet.
func Open(name string) Client { return Client{Socket: filepath.Join(Sockets(name), controlSocket)} }

// Now asks how the VPS is.
func (c Client) Now(ctx context.Context) (Status, error) {
	var s Status
	return s, c.call(ctx, http.MethodGet, "/status", nil, &s)
}

// Start and Stop return when it is done. That can take minutes.
func (c Client) Start(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/start", nil, nil)
}

func (c Client) Stop(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/stop", nil, nil)
}

// Status is for the agent, which adds the limits.
func (c Client) Status(ctx context.Context) (host.Status, bool, error) {
	now, err := c.Now(ctx)
	if err != nil {
		return host.Status{}, false, err
	}
	memory, err := memoryOfComputer()
	if err != nil {
		return host.Status{}, false, err
	}
	return host.Status{
		VMName: filepath.Base(filepath.Dir(c.Socket)), CPU: now.CPU,
		FixedMemory: true, MinGB: float64(now.MemoryGB), MaxGB: float64(now.MemoryGB), MemoryAssigned: now.MemoryUsed,
		HostCPU: runtime.NumCPU(), HostMemory: memory,
	}, now.State != Stopped, nil
}

// Configure gives the VPS another share. Its memory is fixed, so only the higher number counts. The supervisor restarts a VPS
// that runs in any case, and puts back what it had when it cannot start.
func (c Client) Configure(ctx context.Context, want host.Config, restart bool) error {
	if err := c.call(ctx, http.MethodPut, "/share", Share{CPU: want.CPU, MemoryGB: want.MaxGB}, nil); err != nil || !restart {
		return err
	}
	return c.Start(ctx) // it may have been off
}

// Console opens the text console: first what it said lately, then what follows. all also has the messages to setup. One
// window at a time can have it.
func (c Client) Console(ctx context.Context, all bool) (net.Conn, error) {
	conn, err := new(net.Dialer).DialContext(ctx, "unix", filepath.Join(filepath.Dir(c.Socket), consoleSocket))
	if err != nil {
		return nil, noAnswer(err)
	}
	line := "quiet\n"
	if all {
		line = "all\n"
	}
	if _, err := io.WriteString(conn, line); err != nil {
		conn.Close()
		return nil, noAnswer(err)
	}
	return conn, nil
}

func noAnswer(err error) error {
	return fmt.Errorf("The program that runs the VPS does not answer: %w", err)
}

func (c Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	ask, err := http.NewRequestWithContext(ctx, method, "http://vps"+path, body)
	if err != nil {
		return err
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", c.Socket)
	}}}
	answer, err := client.Do(ask)
	if err != nil {
		return noAnswer(err)
	}
	defer answer.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(answer.Body, 64<<10))
	if err != nil {
		return noAnswer(err)
	}
	if answer.StatusCode != http.StatusOK {
		var failed struct{ Error string }
		if json.Unmarshal(raw, &failed) != nil || failed.Error == "" {
			failed.Error = "The program that runs the VPS answered " + answer.Status
		}
		return errors.New(failed.Error)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}
