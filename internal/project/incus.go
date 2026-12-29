package project

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
)

// incus speaks the REST API of the Incus daemon on this machine.
// The official Go client is not used: it brings in dozens of packages for features that are not needed here.
type incus struct{ http *http.Client }

func newIncus(socket string) *incus {
	var d net.Dialer
	return &incus{&http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return d.DialContext(ctx, "unix", socket) },
	}}}
}

// incusError is an answer of the daemon, as opposed to a failure to reach it.
type incusError struct {
	status  int
	message string
}

func (e incusError) Error() string { return "Incus: " + e.message }

func isStatus(err error, status int) bool {
	var e incusError
	return errors.As(err, &e) && e.status == status
}

type envelope struct {
	Type      string          `json:"type"` // sync, async or error
	Operation string          `json:"operation"`
	Metadata  json.RawMessage `json:"metadata"`
	Error     string          `json:"error"`
	ErrorCode int             `json:"error_code"`
}

// call sends one request. When Incus answers with a background operation, call waits for its end.
func (c *incus) call(ctx context.Context, method, path string, body, into any) error {
	answer, err := c.send(ctx, method, path, body)
	if err != nil {
		return err
	}
	if answer.Type == "async" {
		if answer, err = c.send(ctx, http.MethodGet, answer.Operation+"/wait", nil); err != nil {
			return err
		}
		var op struct {
			StatusCode int    `json:"status_code"`
			Err        string `json:"err"`
		}
		if err := json.Unmarshal(answer.Metadata, &op); err != nil {
			return fmt.Errorf("Could not read the answer of Incus: %w", err)
		}
		if op.StatusCode != http.StatusOK {
			return incusError{op.StatusCode, op.Err}
		}
		return nil
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(answer.Metadata, into)
}

func (c *incus) send(ctx context.Context, method, path string, body any) (envelope, error) {
	var answer envelope
	raw, err := json.Marshal(body)
	if err != nil {
		return answer, err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://incus"+path, bytes.NewReader(raw))
	if err != nil {
		return answer, err
	}
	res, err := c.http.Do(req)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return answer, errors.New("Incus is not installed on the VPS. Run deploy/deploy.sh again")
	case errors.Is(err, os.ErrPermission):
		return answer, errors.New("The dashboard has no permission to use Incus. Run deploy/deploy.sh again")
	case err != nil:
		return answer, fmt.Errorf("Could not reach Incus: %w", err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
		return answer, fmt.Errorf("Could not read the answer of Incus: %w", err)
	}
	if answer.Type == "error" {
		return answer, incusError{answer.ErrorCode, answer.Error}
	}
	return answer, nil
}

// settings is the part of an instance that can be changed.
type settings struct {
	Architecture string                       `json:"architecture"`
	Config       map[string]string            `json:"config"`
	Description  string                       `json:"description"`
	Devices      map[string]map[string]string `json:"devices"`
	Ephemeral    bool                         `json:"ephemeral"`
	Profiles     []string                     `json:"profiles"`
	Stateful     bool                         `json:"stateful"`
}

// edit changes an instance, if there is a change. PATCH cannot take anything away.
func (m *Manager) edit(ctx context.Context, name string, change func(*settings) error) error {
	var now settings
	if err := m.incus.call(ctx, http.MethodGet, instancePath(name), nil, &now); err != nil {
		return err
	}
	config, devices := maps.Clone(now.Config), maps.Clone(now.Devices)
	if err := change(&now); err != nil {
		return err
	}
	if maps.Equal(config, now.Config) && maps.EqualFunc(devices, now.Devices, maps.Equal) {
		return nil
	}
	return m.incus.call(ctx, http.MethodPut, instancePath(name), now, nil)
}

func instancePath(name string) string { return "/1.0/instances/" + url.PathEscape(name) }
func networkPath(name string) string  { return "/1.0/networks/" + url.PathEscape(name) }
