package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"vps-control/internal/terminal"
	"vps-control/internal/tunnel"
)

// Only a VPS itself can take back what it has at Cloudflare, because the connection to the account is in it. So it is asked
// before it is deleted, through the tunnel and with the key of this computer.

// errNoKey is for a VPS that cannot be asked, and turning it on would not change that.
var errNoKey = errors.New("This computer has no key for it, or it was never ready")

const (
	passwordTries = 3
	// The VPS goes through the domains one by one, and Cloudflare can be slow.
	cloudflareWithin = 5 * time.Minute
	answerWithin     = 30 * time.Second
	mostOfAnswer     = 1 << 20
)

// connection leads to the dashboard of one VPS, and to nothing else.
type connection struct {
	http.RoundTripper
	close func()
}

// connectTo opens the tunnel. It writes the addresses that it learns next to the key file.
func connectTo(ctx context.Context, keyFile string) (connection, error) {
	key, err := tunnel.OpenKeyFile(keyFile)
	if err != nil {
		return connection{}, err
	}
	conn, err := key.Connect(ctx)
	if err != nil {
		return connection{}, err
	}
	// Without the proxy of this computer, which would get to see the password.
	return connection{&http.Transport{DialContext: conn.Dial}, conn.Close}, nil
}

// undo puts back what was changed for a removal that has not begun yet. Ctrl+C can come at any moment, so each thing is
// added before it is done.
type undo struct {
	lock sync.Mutex
	list []func()
}

func (u *undo) add(one func()) {
	u.lock.Lock()
	defer u.lock.Unlock()
	u.list = append(u.list, one)
}

func (u *undo) run() {
	defer u.lock.Unlock()
	u.stop()
}

// stop is run for the end of the program. It keeps the lock, so that no removal begins any more.
func (u *undo) stop() {
	u.lock.Lock()
	for _, one := range slices.Backward(u.list) {
		one()
	}
	u.list = nil
}

// forget is for the moment when the removal begins.
func (u *undo) forget() {
	u.lock.Lock()
	defer u.lock.Unlock()
	u.list = nil
}

// leaveCloudflare asks all of these VPSs. rows are for the last box, and an error means that nothing shall be deleted.
func (a *app) leaveCloudflare(ctx context.Context, isQuiet bool, vpss ...vps) (rows []terminal.Row, err error) {
	defer func() {
		if err != nil {
			a.undo.run()
		}
	}()
	for _, v := range vpss {
		if v.ID == "" { // only files are left
			continue
		}
		stays := terminal.Row{Name: "Cloudflare", Text: "If " + v.Name + " had domains there, they stay, and the tunnel too. Remove them at https://dash.cloudflare.com"}
		if isQuiet {
			rows = append(rows, stays)
			continue
		}
		left, err := a.askToLeave(ctx, v)
		switch {
		case err == nil && left == "":
			rows = append(rows, terminal.Row{Name: "Cloudflare", Text: "The domains, the tunnel and the connection of " + v.Name + " are gone there."})
			continue
		case err == nil:
			rows = append(rows, terminal.Row{Name: "Cloudflare", Text: "This is left of " + v.Name + ". " + left})
			continue
		case errors.Is(err, errSkipped), errors.Is(err, errNoKey):
			rows = append(rows, stays)
			continue
		case errors.Is(err, terminal.ErrStopped):
			return nil, err
		}
		a.screen.Say("This VPS did not take back what it has at Cloudflare", err.Error()+"\nIf "+v.Name+" uses no domains, no Auto-update IP and no Cloudflare, go on. "+
			"Otherwise stop here, and disconnect it on the page Cloudflare of the dashboard first. After the deletion, you can only do it at https://dash.cloudflare.com.")
		chosen, err := a.screen.Choose([]terminal.Option{{Name: "Stop", Detail: "delete nothing"}, {Name: "Go on", Detail: "delete it, and leave Cloudflare as it is"}})
		if err != nil {
			return nil, err
		}
		if chosen == 0 {
			return nil, errNothingDeleted
		}
		rows = append(rows, stays)
	}
	return rows, nil
}

var errSkipped = errors.New("Skipped")

// askToLeave returns what the VPS could not take back.
func (a *app) askToLeave(ctx context.Context, v vps) (left string, err error) {
	const connecting = "Connect to the VPS"
	var conn connection
	steps := a.screen.Steps(connecting)
	err = steps.Run(connecting, func(*terminal.Step) (err error) {
		conn, err = a.machine.reach(ctx, v, a.undo.add)
		if errors.Is(err, errNoKey) {
			return nil
		}
		return err
	})
	steps.End()
	if err != nil {
		return "", fmt.Errorf("%s does not answer. Perhaps it is off (%w)", v.Name, err)
	}
	if conn.RoundTripper == nil {
		return "", errNoKey
	}
	defer conn.close()
	d := dashboard{conn: conn}
	a.screen.Say("Domains at Cloudflare", "This VPS can take back what it has there: its domains, the tunnel, Auto-update IP and its connection to your account. "+
		"For that it needs your password for the dashboard. Press Enter alone to leave everything at Cloudflare as it is.")
	for try := 1; ; try++ {
		password, err := a.askPassword()
		if err != nil {
			return "", err
		}
		if password == "" {
			return "", errSkipped
		}
		err = d.signIn(ctx, password)
		if err == nil {
			break
		}
		if !errors.Is(err, errRefused) || try == passwordTries {
			return "", err
		}
		a.screen.Warn(err.Error())
	}
	const leaving = "Take back what is at Cloudflare"
	steps = a.screen.Steps(leaving)
	defer steps.End()
	err = steps.Run(leaving, func(*terminal.Step) (err error) { left, err = d.leaveCloudflare(ctx); return err })
	if err == nil {
		// Nobody can put this back, but whoever stops now has to hear it. After Ctrl+C, undo is the last thing that runs.
		a.undo.add(func() { a.screen.Warn("At Cloudflare, the domains and the tunnel of " + v.Name + " are gone already") })
	}
	return left, err
}

// dashboard is a session at a VPS, like that of a browser.
type dashboard struct {
	conn    http.RoundTripper
	cookies []*http.Cookie
	key     string // since version 1.0.0, the cookie alone is not enough
}

var errRefused = errors.New("not signed in")

func (d *dashboard) signIn(ctx context.Context, password string) error {
	var answer struct {
		Key string `json:"key"`
	}
	response, err := d.post(ctx, answerWithin, "/api/login", map[string]string{"password": password}, &answer)
	if err != nil {
		if response != nil && response.StatusCode == http.StatusUnauthorized {
			return refused{err}
		}
		return err
	}
	d.cookies, d.key = response.Cookies(), answer.Key
	return nil
}

// refused is a wrong password, in the words of the VPS.
type refused struct{ error }

func (refused) Is(target error) bool { return target == errRefused }

func (d *dashboard) leaveCloudflare(ctx context.Context) (left string, err error) {
	var answer struct {
		Left string `json:"left"`
	}
	response, err := d.post(ctx, cloudflareWithin, "/api/cloudflare/disconnect", map[string]bool{"removeDomains": true, "removeAddress": true}, &answer)
	if response != nil && response.StatusCode == http.StatusNotFound {
		return "", errors.New("This VPS has an old version, which cannot do that")
	}
	return answer.Left, err
}

// post returns a response without its body, also with an error that the VPS has sent.
func (d *dashboard) post(ctx context.Context, within time.Duration, path string, body, into any) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+tunnel.LocalHost+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	for _, cookie := range d.cookies {
		request.AddCookie(cookie)
	}
	if d.key != "" {
		request.Header.Set("X-Vps-Key", d.key)
	}
	response, err := d.conn.RoundTrip(request) // follows no redirect
	if err != nil {
		return nil, fmt.Errorf("The connection to the VPS broke: %w", err)
	}
	defer response.Body.Close()
	raw, err = io.ReadAll(io.LimitReader(response.Body, mostOfAnswer))
	if err != nil {
		return nil, fmt.Errorf("The connection to the VPS broke: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		var answer struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &answer) != nil || answer.Error == "" {
			answer.Error = fmt.Sprintf("The VPS answered with %d", response.StatusCode)
		}
		return response, errors.New(answer.Error)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return response, errors.New("This VPS gave an answer that this program does not understand")
	}
	return response, nil
}

// askPassword shows nothing of what is typed.
func askPassword() (string, error) {
	fmt.Print("\n  Password of the dashboard  ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if errors.Is(err, io.EOF) { // on Windows also Ctrl+C, while the program ends
		err = terminal.ErrStopped
	}
	return strings.TrimRight(string(password), "\r\n"), err
}
