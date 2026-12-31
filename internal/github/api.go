package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/project"
)

const (
	apiVersion = "2026-03-10"
	callWithin = 15 * time.Second
	mostAnswer = 16 << 20 // a page with 100 repositories can have more than 1 MB
	// What GitHub asks for when it does not say how long to wait.
	shortestPause = time.Minute
	longestPause  = time.Hour
)

const errBusy = project.InputError("GitHub gets too many requests from here. Try again in a few minutes")

// refusal is an answer of GitHub that is not what was asked for. Its text is not passed on.
type refusal int

func (r refusal) Error() string { return fmt.Sprintf("GitHub answered with the error %d", int(r)) }

func isRefused(err error, codes ...int) bool {
	var r refusal
	if !errors.As(err, &r) {
		return false
	}
	for _, code := range codes {
		if int(r) == code {
			return true
		}
	}
	return false
}

// caller is on whose behalf a request is sent. GitHub counts them one by one, so one that has to wait stops nobody else.
type caller struct {
	name   string // "app", or the ID of a person
	header string // for Authorization, "" for none
}

type client struct {
	at   Endpoints
	http *http.Client

	mu     sync.Mutex
	pauses map[string]time.Time // by the name of a caller
}

func newClient(at Endpoints) *client {
	return &client{at: at, http: &http.Client{Timeout: callWithin}, pauses: map[string]time.Time{}}
}

func (c *client) mustWait(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Before(c.pauses[name])
}

// call sends one request to the API. No error names what was sent: the address of one of them has a code in it.
func (c *client) call(ctx context.Context, by caller, method, path string, body, into any) error {
	if c.mustWait(by.name) {
		return errBusy
	}
	var content io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		content = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.at.API+path, content)
	if err != nil {
		return errors.New("The request to GitHub is not valid")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	if by.header != "" {
		req.Header.Set("Authorization", by.header)
	}
	status, header, raw, err := c.send(req)
	switch {
	case err != nil:
		return err
	case status == http.StatusTooManyRequests, status == http.StatusForbidden && isTooMany(header, raw):
		c.pause(by.name, header)
		return errBusy
	case status >= 500:
		return deploykey.ErrUnreachable
	case status >= 300:
		return refusal(status)
	case into == nil:
		return nil
	case json.Unmarshal(raw, into) != nil:
		return deploykey.ErrUnreachable // a page of something in between
	}
	return nil
}

func (c *client) send(req *http.Request) (status int, header http.Header, raw []byte, err error) {
	req.Header.Set("User-Agent", "Kerness")
	res, err := c.http.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return 0, nil, nil, req.Context().Err()
		}
		return 0, nil, nil, deploykey.ErrUnreachable // the reason may contain what was sent
	}
	defer res.Body.Close()
	raw, err = io.ReadAll(io.LimitReader(res.Body, mostAnswer))
	if err != nil {
		return 0, nil, nil, deploykey.ErrUnreachable
	}
	return res.StatusCode, res.Header, raw, nil
}

func isTooMany(header http.Header, raw []byte) bool {
	return header.Get("X-RateLimit-Remaining") == "0" || header.Get("Retry-After") != "" || bytes.Contains(raw, []byte("rate limit"))
}

func (c *client) pause(name string, header http.Header) {
	wait := time.Duration(0)
	if seconds, err := strconv.Atoi(header.Get("Retry-After")); err == nil {
		wait = time.Duration(seconds) * time.Second
	} else if at, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil && header.Get("X-RateLimit-Remaining") == "0" {
		wait = time.Until(time.Unix(at, 0))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pauses[name] = time.Now().Add(min(max(wait, shortestPause), longestPause))
}

// loginRefusal is an error code of the sign-in service.
type loginRefusal string

func (r loginRefusal) Error() string { return "GitHub refused the sign-in" }

// token asks the sign-in service for a token of a person. It answers with 200 also when it refuses.
func (c *client) token(ctx context.Context, form url.Values) (token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.at.Web+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return token{}, errors.New("The request to GitHub is not valid")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	status, _, raw, err := c.send(req)
	if err != nil {
		return token{}, err
	}
	var in struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Lasts   int64  `json:"expires_in"`
		Error   string `json:"error"`
	}
	switch bad := json.Unmarshal(raw, &in); {
	case status == http.StatusTooManyRequests:
		return token{}, errBusy
	case bad == nil && in.Error != "":
		return token{}, loginRefusal(in.Error)
	case bad != nil, status != http.StatusOK, !isPlain(in.Access):
		return token{}, deploykey.ErrUnreachable
	}
	return token{in.Access, in.Refresh, time.Duration(in.Lasts) * time.Second}, nil
}

// token is what a person allowed.
type token struct {
	access, refresh string
	lasts           time.Duration // 0 when it does not end
}

// isPlain says whether a text can go into a header.
func isPlain(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

func parseKey(text string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("The private key of the GitHub App is damaged")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	if any, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if key, ok := any.(*rsa.PrivateKey); ok {
			return key, nil
		}
	}
	return nil, errors.New("The private key of the GitHub App is damaged")
}

// asApp proves that a request comes from the App itself. GitHub takes such a proof for at most 10 minutes, and the clock of
// the VPS may be wrong by a little.
func (a App) asApp(now time.Time) (caller, error) {
	key, err := parseKey(a.Key)
	if err != nil {
		return caller{}, err
	}
	text := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	unsigned := text(map[string]string{"alg": "RS256", "typ": "JWT"}) + "." +
		text(map[string]any{"iss": a.ClientID, "iat": now.Add(-time.Minute).Unix(), "exp": now.Add(8 * time.Minute).Unix()})
	sum := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return caller{}, errors.New("The private key of the GitHub App is damaged")
	}
	return caller{"app", "Bearer " + unsigned + "." + base64.RawURLEncoding.EncodeToString(signature)}, nil
}
