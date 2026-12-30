// Package pool turns Agent Pool on and off, and talks to it. It runs as a service with a user of its own, see
// deploy/vps-control-pool.service, and answers only on two socket files. The dashboard works without it.
package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"vps-control/internal/system"
)

const (
	// PageSocket is the page with its API. Whoever opens it can do everything, so only the dashboard's group can.
	PageSocket = "/run/vps-control-pool/page.sock"
	// ShareSocket is for programs that use the accounts. Everybody on the VPS can open it, and it wants the key of a device.
	ShareSocket = "/run/vps-control-pool/share.sock"

	// User is whom the service runs as.
	User = "vps-control-pool"
	Unit = "vps-control-pool.service"
	// EraseUnit deletes the accounts, keys and settings, which the dashboard's own user cannot even see.
	EraseUnit = "vps-control-pool-erase.service"

	// switchFile is in the folder of the dashboard. The service only runs while it is there, also after a restart of the VPS.
	switchFile = "pool.on"

	// What deploy/install.sh puts there: the code, when this release has it, and what runs it, unless its download failed.
	codeFile   = "/usr/local/lib/vps-control/agent-pool.tar"
	engineFile = "/usr/local/lib/vps-control/node"

	answerWithin = 20 * time.Second
	lookWithin   = 6 * time.Second // the page of the dashboard asks every few seconds
	// startsWithin is how long a service that says nothing may take. At the start of the VPS it waits for the network.
	startsWithin = 2 * time.Minute
)

// StateError says that this does not work while Agent Pool is as it is now.
type StateError string

func (e StateError) Error() string { return string(e) }

const (
	ErrOff        = StateError("Agent Pool is not running. Turn it on first")
	ErrOn         = StateError("Agent Pool is on. Turn it off first")
	errMissing    = StateError("This version of VPS Control has no Agent Pool")
	errIncomplete = StateError("A program that Agent Pool needs could not be downloaded. The next update of the VPS tries again")
	errHeld       = StateError("A backup of Agent Pool is being restored. Wait until that is done, then try again")
)

// RefusedError is Agent Pool's own reason, in its own words.
type RefusedError struct{ Reason string }

func (e RefusedError) Error() string { return "Agent Pool said no: " + e.Reason }

// short is for texts that Agent Pool has a say in. They end up in the events, which somebody who has taken it over could
// fill with them.
func short(text string) string {
	const most = 300
	if len(text) > most {
		text = text[:most] + "…"
	}
	return strings.ToValidUTF8(text, "")
}

type Condition string

const (
	Missing    Condition = "missing"    // not in this release
	Incomplete Condition = "incomplete" // the download of a program failed
	Off        Condition = "off"
	Starting   Condition = "starting"
	Running    Condition = "running"
	Failed     Condition = "failed" // the log says why. systemd goes on trying
)

type State struct {
	Condition Condition `json:"condition"`
	Proxy     bool      `json:"proxy"` // is on, so programs get answers
	Accounts  int       `json:"accounts"`
	Domain    string    `json:"domain"` // "" when it is not shared
}

// System starts and stops services.
type System interface {
	ServiceAction(ctx context.Context, name string, verb system.Verb) error
	ServiceState(ctx context.Context, name string) (active string, restarts int, err error)
}

type Pool struct {
	dir          string // of the dashboard
	code, engine string
	page, share  string
	user         string // whose program answers at the two sockets
	system       System
	client       *http.Client

	busy   sync.Mutex // one change at a time
	isHeld bool       // see Hold. Changes only while busy

	mu    sync.Mutex
	since time.Time // when it was asked to run, or seen running
	token string    // of its page, new at each start
}

// New does not start anything: at the start of the VPS, systemd does that by itself.
func New(dir string, machine System) *Pool {
	p := &Pool{
		dir: dir, code: codeFile, engine: engineFile, page: PageSocket, share: ShareSocket, user: User,
		system: machine, since: time.Now(),
	}
	p.client = &http.Client{Transport: p.through(func() string { return p.page }), Timeout: answerWithin}
	return p
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func (p *Pool) file(name string) string { return filepath.Join(p.dir, name) }

// IsOn tells what the owner wants, not whether it runs.
func (p *Pool) IsOn() bool { return exists(p.file(switchFile)) }

// Accounts is how many there are, or 0 when it does not answer.
func (p *Pool) Accounts(ctx context.Context) int {
	ctx, cancel := context.WithTimeout(ctx, lookWithin)
	defer cancel()
	now, _ := p.overview(ctx)
	return len(now.Accounts)
}

func (p *Pool) installed() error {
	switch {
	case !exists(p.code):
		return errMissing
	case !exists(p.engine):
		return errIncomplete
	}
	return nil
}

// State also tells Agent Pool under which name it is shared, when it has another one or none. domain is "" when it is not.
func (p *Pool) State(ctx context.Context, domain string) State {
	s := State{Condition: p.condition(ctx), Domain: domain}
	if s.Condition != Running {
		return s
	}
	ctx, cancel := context.WithTimeout(ctx, lookWithin)
	defer cancel()
	now, err := p.overview(ctx)
	if err != nil {
		return s
	}
	s.Proxy, s.Accounts = now.Up, len(now.Accounts)
	if now.Remote.Hostname != domain {
		_ = p.SetAddress(ctx, domain) // only a text on its page depends on it, and the next look tries again
	}
	return s
}

type overview struct {
	Up       bool
	Accounts []json.RawMessage
	Remote   struct{ Hostname string }
}

func (p *Pool) overview(ctx context.Context) (now overview, err error) {
	return now, p.call(ctx, http.MethodGet, "/api/overview", nil, &now)
}

func (p *Pool) condition(ctx context.Context) Condition {
	switch p.installed() {
	case errMissing:
		return Missing
	case errIncomplete:
		return Incomplete
	}
	if !p.IsOn() {
		return Off
	}
	if p.answers(ctx) {
		p.expect()
		return Running
	}
	active, restarts, err := p.system.ServiceState(ctx, Unit)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil && (active == "failed" || restarts > 0) || time.Since(p.since) > startsWithin {
		return Failed
	}
	return Starting
}

func (p *Pool) answers(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, err := p.dial(ctx, p.page)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// expect gives the service time from now on.
func (p *Pool) expect() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.since = time.Now()
}

// change does one thing at a time for the owner, and nothing while somebody else has it.
func (p *Pool) change(work func() error) error {
	p.busy.Lock()
	defer p.busy.Unlock()
	if p.isHeld {
		return errHeld
	}
	return work()
}

// Hold keeps the owner from changing it until release, for a backup that comes back. What is typed in at that moment would
// be lost, and what was just deleted would be there again. Whoever has it can turn it on and off with Switch.
func (p *Pool) Hold() (release func()) {
	set := func(isHeld bool) {
		p.busy.Lock()
		defer p.busy.Unlock()
		p.isHeld = isHeld
	}
	set(true)
	return func() { set(false) }
}

// TurnOn leaves it on also when the start fails: systemd goes on trying, and the owner sees that it failed.
func (p *Pool) TurnOn(ctx context.Context) error {
	return p.change(func() error { return p.Switch(ctx, true) })
}

// TurnOff keeps the accounts. When it returns without an error, the service has ended and does not come back.
func (p *Pool) TurnOff(ctx context.Context) error {
	return p.change(func() error { return p.Switch(ctx, false) })
}

// Switch is for whoever called Hold. It stays on when the service could not be stopped, so that nobody believes it is off.
func (p *Pool) Switch(ctx context.Context, on bool) error {
	if !on {
		if err := p.system.ServiceAction(ctx, Unit, "stop"); err != nil { // waits for the end
			return err
		}
		return remove(p.file(switchFile))
	}
	if err := p.installed(); err != nil {
		return err
	}
	if err := os.WriteFile(p.file(switchFile), nil, 0o600); err != nil {
		return err
	}
	p.expect()
	return p.system.ServiceAction(ctx, Unit, "start")
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Erase deletes the accounts, keys and settings of Agent Pool, which has to be off. Doing it twice does no harm.
//
// The dashboard may not look into the folder. But the service that deletes fails when something is left, and also when it
// may not run, because Agent Pool is on: its unit says Assert, not Condition, with which systemd would report a success.
func (p *Pool) Erase(ctx context.Context) error {
	return p.change(func() error {
		if p.IsOn() {
			return ErrOn
		}
		if err := p.system.ServiceAction(ctx, EraseUnit, "start"); err != nil { // waits for the end
			return fmt.Errorf("Not everything was deleted. Try again: %w", err)
		}
		return nil
	})
}

// AddKey makes the key of one device. Agent Pool shows it only this once. weeklyUSD limits its use, and nil does not.
func (p *Pool) AddKey(ctx context.Context, name string, weeklyUSD *float64) (key string, err error) {
	var made struct{ Key string }
	in := map[string]any{"name": name, "weeklyUsd": weeklyUSD}
	if err := p.call(ctx, http.MethodPost, "/api/remote/device-add", in, &made); err != nil {
		return "", err
	}
	if made.Key == "" {
		return "", errors.New("Agent Pool did not say which key it made")
	}
	return made.Key, nil
}

// Keys are the names of all devices that have one.
func (p *Pool) Keys(ctx context.Context) (names []string, err error) {
	var now struct{ Devices []struct{ Name string } }
	err = p.call(ctx, http.MethodGet, "/api/remote", nil, &now)
	for _, d := range now.Devices {
		names = append(names, d.Name)
	}
	return names, err
}

// RemoveKey makes the key of a device worthless at once. It is no error when there is none.
func (p *Pool) RemoveKey(ctx context.Context, name string) error {
	names, err := p.Keys(ctx)
	if err != nil || !slices.Contains(names, name) {
		return err
	}
	return p.call(ctx, http.MethodPost, "/api/remote/device-remove", map[string]string{"name": name}, nil)
}

// SetAddress tells Agent Pool the name under which other devices reach it, "" for none.
func (p *Pool) SetAddress(ctx context.Context, hostname string) error {
	in := map[string]any{"hostname": hostname}
	if hostname == "" {
		in["hostname"] = nil
	}
	return p.call(ctx, http.MethodPost, "/api/remote/address", in, nil)
}

// call asks the API of the page. in and out can be nil.
func (p *Pool) call(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	p.mu.Lock()
	token := p.token
	p.mu.Unlock()
	for {
		isNew := token == ""
		if isNew {
			var err error
			if token, err = p.newToken(ctx); err != nil {
				return err
			}
		}
		raw, status, err := p.do(ctx, method, path, token, body)
		if err != nil {
			return err
		}
		if status == http.StatusUnauthorized && !isNew { // it has started again since then
			token = ""
			continue
		}
		if status != http.StatusOK {
			var refused struct{ Error string }
			if _ = json.Unmarshal(raw, &refused); refused.Error == "" {
				refused.Error = fmt.Sprintf("error %d", status)
			}
			return RefusedError{short(refused.Error)}
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("The dashboard cannot read the answer of Agent Pool: %w", err)
		}
		return nil
	}
}

// pageToken is in the page of Agent Pool, and its API asks for it.
var pageToken = regexp.MustCompile(`const TOKEN = '([\w-]+)'`)

func (p *Pool) newToken(ctx context.Context) (string, error) {
	page, _, err := p.do(ctx, http.MethodGet, "/", "", nil)
	if err != nil {
		return "", err
	}
	found := pageToken.FindSubmatch(page)
	if found == nil {
		return "", errors.New("The dashboard cannot read the page of Agent Pool")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.token = string(found[1])
	return p.token, nil
}

func (p *Pool) do(ctx context.Context, method, path, token string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://"+pageHost+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	if token != "" {
		req.Header.Set("X-Ui-Token", token)
	}
	res, err := p.client.Do(req)
	var closed errClosed
	if errors.As(err, &closed) {
		return nil, 0, ErrOff
	}
	if err != nil { // it runs, so "Turn it on first" would be wrong
		return nil, 0, errors.New("Agent Pool did not answer. Try again: " + short(errors.Unwrap(err).Error()))
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	return raw, res.StatusCode, err
}
