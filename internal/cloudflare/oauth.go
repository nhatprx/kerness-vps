package cloudflare

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// ClientID belongs to the OAuth client "VPS Control" at Cloudflare. It is not a secret. While it is empty, there is only
	// the API token, or a client that the owner has made: a private client works for nobody outside of its own account, so
	// its ID must not be here.
	ClientID = ""
	// ReturnTo is where Cloudflare sends the browser. It is registered there, letter by letter: tunnel.LocalHost and ReturnPath.
	ReturnTo   = "http://localhost:8787" + ReturnPath
	ReturnPath = "/cloudflare"

	// Permissions is the page where the owner takes away what the dashboard was allowed.
	Permissions = "https://dash.cloudflare.com/?to=/profile/access-management/authorization"

	scopes = "zone.read dns.read dns.write argotunnel.read argotunnel.write offline_access"
)

// needed are the scopes without which nothing works. The others only make sure that writing includes reading.
var needed = []string{"zone.read", "dns.write", "argotunnel.write"}

// The pages where the owner makes an API token by hand, with the permissions filled in. The one for an account takes the
// IDs of the permissions, which is the way that Cloudflare recommends, but it needs a Super Administrator. The other one
// takes names, and leaves out without a word what it does not know. So the owner always has to see the list as well.
var (
	TokenPage = "https://dash.cloudflare.com/?to=/:account/api-tokens&name=VPS%20Control&permissionGroupKeys=" + url.QueryEscape(
		`[{"key":"c07321b023e944ff818fec44d8203567","type":"edit"},`+ // Cloudflare Tunnel
			`{"key":"c8fed203ed3043cba015a93ad1616f1f","type":"read"},`+ // Zone
			`{"key":"4755a26eedb94da69e1066d98aa820be","type":"edit"}]`) // DNS
	UserTokenPage = "https://dash.cloudflare.com/profile/api-tokens?accountId=%2A&zoneId=all&name=VPS%20Control&permissionGroupKeys=" + url.QueryEscape(
		`[{"key":"argotunnel","type":"edit"},{"key":"zone","type":"read"},{"key":"dns","type":"edit"}]`)
)

// errNoAnswer means that nobody knows whether Cloudflare has done what it was asked for.
var errNoAnswer = errors.New("Cloudflare does not answer")

// loginRefusal is an error code of the sign-in service. The text that comes with it is not passed on.
type loginRefusal string

func (r loginRefusal) Error() string { return "Cloudflare refused the sign-in (" + string(r) + ")" }

// isOver tells whether a permission is gone for good, as opposed to a problem that may pass.
func isOver(err error) bool {
	var r loginRefusal
	return errors.As(err, &r) && slices.Contains([]loginRefusal{"invalid_grant", "invalid_client", "unauthorized_client"}, r)
}

// busyError is for too many requests.
type busyError struct{ wait time.Duration }

func (busyError) Error() string {
	return "Cloudflare gets too many requests from here. Try again in a few minutes"
}

// login is the sign-in service of Cloudflare.
type login struct {
	at     string // also the name that it gives itself
	http   *http.Client
	within time.Duration // for one try
	pause  time.Duration // between two
}

func newLogin(at string) login {
	// A new connection for each try, because an old one that is broken is the likely reason for no answer.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	return login{at: at, within: 5 * time.Second, pause: 300 * time.Millisecond, http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// grant is what the owner allowed.
type grant struct {
	access, refresh, scope string
	lasts                  time.Duration // for the access token
}

// lacks names a permission that is missing.
func (g grant) lacks() string {
	granted := strings.Fields(g.scope)
	for _, scope := range needed {
		if !slices.Contains(granted, scope) {
			return scope
		}
	}
	if g.refresh == "" {
		return "offline_access"
	}
	return ""
}

// address is where the owner signs in and agrees. The verifier stays here: without it, a code that leaks is worth nothing.
func (l login) address(client, state, verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return l.at + "/oauth2/auth?" + url.Values{
		"response_type": {"code"}, "client_id": {client}, "redirect_uri": {ReturnTo}, "scope": {scopes}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}.Encode()
}

// exchange is not repeated: a code that is used twice ends what it has given.
func (l login) exchange(ctx context.Context, client, code, verifier string) (grant, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*l.within)
	defer cancel()
	g, err := l.token(ctx, url.Values{
		"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code}, "redirect_uri": {ReturnTo}, "code_verifier": {verifier}})
	if err == nil && g.scope == "" { // allowed by the standard when it is what was asked for
		g.scope = scopes
	}
	return g, err
}

func (l login) renew(ctx context.Context, client, refresh string) (g grant, err error) {
	err = l.insist(ctx, func(ctx context.Context) (err error) {
		g, err = l.token(ctx, url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh}})
		return err
	})
	return g, err
}

// revoke ends everything that came from the same sign-in.
func (l login) revoke(ctx context.Context, client, refresh string) error {
	return l.insist(ctx, func(ctx context.Context) error {
		_, err := l.post(ctx, "/oauth2/revoke", url.Values{"client_id": {client}, "token": {refresh}, "token_type_hint": {"refresh_token"}})
		return err
	})
}

// insist repeats a request at once when its answer was lost. Every renewal makes a new refresh token, and the old one ends
// the whole connection when it is used again later. Only for a short while does Cloudflare take that for a repetition.
func (l login) insist(ctx context.Context, once func(ctx context.Context) error) (err error) {
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(l.pause):
			}
		}
		one, cancel := context.WithTimeout(ctx, l.within)
		err = once(one)
		cancel()
		if !errors.Is(err, errNoAnswer) {
			return err
		}
	}
	return err
}

func (l login) token(ctx context.Context, form url.Values) (grant, error) {
	raw, err := l.post(ctx, "/oauth2/token", form)
	if err != nil {
		return grant{}, err
	}
	var in struct {
		Access  string  `json:"access_token"`
		Refresh string  `json:"refresh_token"`
		Scope   string  `json:"scope"`
		Lasts   float64 `json:"expires_in"`
	}
	if json.Unmarshal(raw, &in) != nil || in.Access == "" {
		return grant{}, errNoAnswer
	}
	if strings.ContainsFunc(in.Access, func(r rune) bool { return r <= ' ' || r > '~' }) { // it goes into a header
		return grant{}, loginRefusal("bad_token")
	}
	if in.Lasts <= 0 || in.Lasts > 1e6 {
		in.Lasts = 600 // not said, so do not count on much
	}
	return grant{in.Access, in.Refresh, in.Scope, time.Duration(in.Lasts) * time.Second}, nil
}

var errorCode = regexp.MustCompile(`^[a-z_]{1,40}$`)

func (l login) post(ctx context.Context, path string, form url.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.at+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	res, err := l.http.Do(req)
	if err != nil {
		return nil, errNoAnswer // the reason may contain what was sent
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		seconds, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		return nil, busyError{time.Duration(min(max(seconds, 60), 3600)) * time.Second}
	case err != nil, res.StatusCode < 200, res.StatusCode >= 500: // it may have failed after the work was done
		return nil, errNoAnswer
	case res.StatusCode < 300:
		return raw, nil
	}
	var in struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &in) != nil || !errorCode.MatchString(in.Error) { // a page of something in between
		return nil, errNoAnswer
	}
	return nil, loginRefusal(in.Error)
}

// explain says what an error code means for the owner, who has just tried to connect.
func explain(err error) error {
	if errors.Is(err, errNoAnswer) {
		return fmt.Errorf("%w. Press Connect again in a moment", err)
	}
	var code loginRefusal
	if !errors.As(err, &code) {
		return err
	}
	switch code {
	case "access_denied":
		return InputError("You cancelled at Cloudflare. Nothing has changed")
	case "invalid_scope":
		return InputError("The OAuth client is not set up for the permissions that VPS Control needs. Use an API token for now")
	case "invalid_client", "unauthorized_client":
		return InputError("Cloudflare does not know this OAuth client, or it is not set up as VPS Control needs it. Use an API token for now")
	case "invalid_grant":
		return errOldSignIn
	}
	return fmt.Errorf("%w. Press Connect again, or use an API token", err)
}
