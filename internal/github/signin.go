package github

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"vps-control/internal/deploykey"
	"vps-control/internal/project"
)

const (
	signInWithin  = 10 * time.Minute // from pressing Connect to coming back
	makeAppWithin = time.Hour        // as long as GitHub takes the answer
	mostAttempts  = 10               // of a person at a time
)

const (
	errOldSignIn  = project.InputError("This sign-in is old. Press Connect GitHub again")
	errOldApp     = project.InputError("This answer is old. Make the GitHub App again")
	errBadAddress = project.InputError("This is not the address of the page that GitHub sent you to. Copy all of it")
	errCancelled  = project.InputError("You cancelled at GitHub. Nothing has changed")
	errBadTeam    = project.InputError("This is not the name of an organization at GitHub")
)

// attempt is something that a person went to GitHub for. The answer counts only in the session in which it began.
type attempt struct {
	isApp           bool
	person, session string
	address         string // where GitHub sends the browser
	verifier        string
	addresses       []string // of the App that is being made
	since           time.Time
	within          time.Duration
}

func (c *Connection) begin(a attempt) (state string) {
	state = rand.Text() + rand.Text()
	a.since = time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.attempts, func(_ string, old attempt) bool { return time.Since(old.since) > old.within })
	theirs, oldest := 0, ""
	for one, old := range c.attempts {
		if old.person == a.person {
			if theirs++; oldest == "" || old.since.Before(c.attempts[oldest].since) {
				oldest = one
			}
		}
	}
	if theirs >= mostAttempts { // people can start as many as they like, but only their own ones make room
		delete(c.attempts, oldest)
	}
	c.attempts[state] = a
	return state
}

// goTo chooses where GitHub sends the browser: back to the address of the dashboard in use, if the App knows it. returns
// is false when the person has to copy the address of the last page.
func goTo(at string, known []string) (address string, returns bool) {
	if slices.Contains(known, at) {
		return at, true
	}
	return Local, false
}

// Start is where the owner goes to make the App: the manifest has to be sent there as a form, by the browser.
type Start struct {
	URL      string `json:"url"`
	Manifest string `json:"manifest"`
	Returns  bool   `json:"returns"`
}

var validTeam = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,38}$`)

// MakeApp starts making the App, for the account of the owner or for an organization. addresses are all those of the
// dashboard, and at is the one in use.
func (c *Connection) MakeApp(person, session, organization, at string, addresses []string) (Start, error) {
	if _, err := c.app(); err == nil {
		return Start{}, errHasApp
	}
	if organization != "" && !validTeam.MatchString(organization) {
		return Start{}, errBadTeam
	}
	address, returns := goTo(at, addresses)
	manifest, err := json.Marshal(map[string]any{
		"name": "Kerness " + strings.ToLower(rand.Text()[:6]), // nobody else at GitHub may have the same. The owner can change it there
		"url":  "https://github.com/nhatprx/kerness-vps", "description": "Lets a VPS with Kerness read the repositories that you choose, and deploy them.",
		"redirect_url": address, "callback_urls": addresses,
		"public": true, // or nobody but its owner could install it, and developers have accounts of their own
		// No webhook: GitHub may not reach the VPS, which looks for new commits itself.
		"default_permissions": map[string]string{"contents": "read", "metadata": "read"},
	})
	if err != nil {
		return Start{}, err
	}
	page := "/settings/apps/new"
	if organization != "" {
		page = "/organizations/" + organization + page
	}
	state := c.begin(attempt{isApp: true, person: person, session: session, address: address, addresses: addresses, within: makeAppWithin})
	return Start{c.client.at.Web + page + "?state=" + state, string(manifest), returns}, nil
}

// SignIn starts connecting the account of a person, and returns the address at GitHub to go to.
func (c *Connection) SignIn(person, session, at string) (address string, returns bool, err error) {
	app, err := c.app()
	if err != nil {
		return "", false, err
	}
	a := attempt{person: person, session: session, verifier: rand.Text() + rand.Text(), within: signInWithin}
	a.address, returns = goTo(at, app.Addresses)
	sum := sha256.Sum256([]byte(a.verifier))
	return c.client.at.Web + "/login/oauth/authorize?" + url.Values{
		"client_id": {app.ClientID}, "redirect_uri": {a.address}, "state": {c.begin(a)}, "prompt": {"select_account"},
		"scope":          {"offline_access"}, // a token that ends, whatever the settings of the App say
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}.Encode(), returns, nil
}

// Finish takes the address that GitHub sent the browser to. isApp says what the person went there for.
func (c *Connection) Finish(ctx context.Context, person, session, address string) (isApp bool, err error) {
	started, code, err := c.answer(person, session, address)
	if err != nil {
		return started.isApp, err
	}
	// The code works only once, so a page that is closed now must not end this half way.
	ctx = context.WithoutCancel(ctx)
	if err := c.lock(ctx); err != nil {
		return started.isApp, err
	}
	defer c.unlock()
	if started.isApp {
		return true, c.finishApp(ctx, started, code)
	}
	return false, c.finishAccount(ctx, started, code)
}

// answer checks what came back, and gives out the attempt that it belongs to. That works once.
func (c *Connection) answer(person, session, address string) (attempt, string, error) {
	_, query, _ := strings.Cut(strings.TrimSpace(address), "?")
	query, _, _ = strings.Cut(query, "#")
	values, err := url.ParseQuery(query)
	code := values.Get("code")
	if err != nil || len(address) > 8<<10 || code == "" && values.Get("error") == "" {
		return attempt{}, "", errBadAddress
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.attempts[values.Get("state")]
	// Otherwise somebody could have others connect the account of somebody else, by sending them such an address.
	if !ok || a.person != person || subtle.ConstantTimeCompare([]byte(a.session), []byte(session)) != 1 {
		return attempt{}, "", errOldSignIn
	}
	delete(c.attempts, values.Get("state"))
	switch {
	case time.Since(a.since) > a.within:
		return a, "", errOldSignIn
	case values.Get("error") == "access_denied":
		return a, "", errCancelled
	case values.Has("error"):
		return a, "", errors.New("GitHub refused the sign-in. Check the addresses of the GitHub App on the page GitHub, then try again")
	}
	return a, code, nil
}

func (c *Connection) finishApp(ctx context.Context, started attempt, code string) error {
	if _, err := c.app(); err == nil {
		return errHasApp
	}
	var made struct {
		Slug     string `json:"slug"`
		Name     string `json:"name"`
		ClientID string `json:"client_id"`
		Secret   string `json:"client_secret"`
		Key      string `json:"pem"`
		Owner    struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	}
	err := c.client.call(ctx, caller{name: "new app"}, http.MethodPost, "/app-manifests/"+url.PathEscape(code)+"/conversions", nil, &made)
	if isRefused(err, http.StatusNotFound, http.StatusUnprocessableEntity) {
		return errOldApp
	}
	if err != nil {
		return err
	}
	if _, err := parseKey(made.Key); err != nil {
		return err
	}
	if !validTeam.MatchString(made.Owner.Login) || !validSlug.MatchString(made.Slug) || made.ClientID == "" || made.Secret == "" {
		return deploykey.ErrUnreachable
	}
	app := App{Slug: made.Slug, Name: made.Name, Owner: made.Owner.Login, IsOfTeam: made.Owner.Type == "Organization",
		ClientID: made.ClientID, Secret: made.Secret, Key: made.Key, Addresses: started.addresses, Since: time.Now()}
	return c.change(func(s *saved) { s.App = &app })
}

var validSlug = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`) // it goes into addresses that people open

func (c *Connection) finishAccount(ctx context.Context, started attempt, code string) error {
	app, err := c.app()
	if err != nil {
		return err
	}
	t, err := c.client.token(ctx, url.Values{"client_id": {app.ClientID}, "client_secret": {app.Secret}, "code": {code},
		"redirect_uri": {started.address}, "code_verifier": {started.verifier}})
	if err != nil {
		return c.explain(err)
	}
	var who struct {
		Login string `json:"login"`
	}
	next := t.account(account{Since: time.Now()})
	if err := c.client.call(ctx, asPerson(started.person, next), http.MethodGet, "/user", nil, &who); err != nil {
		c.revoke(ctx, next)
		return err
	}
	next.Login = who.Login
	old, isReplaced := c.account(started.person)
	if err := c.change(func(s *saved) { s.People[started.person] = next }); err != nil {
		c.revoke(ctx, next)
		return err
	}
	c.forget(started.person)
	if isReplaced {
		c.revoke(ctx, old)
	}
	return nil
}

// explain says what an error code means, and keeps in mind when it is about the App.
func (c *Connection) explain(err error) error {
	var code loginRefusal
	if !errors.As(err, &code) {
		return err
	}
	switch code {
	case "incorrect_client_credentials", "Not Found":
		c.mu.Lock()
		defer c.mu.Unlock()
		c.isGone = true
		return errAppGone
	case "bad_verification_code":
		return errOldSignIn
	case "bad_refresh_token":
		return errEnded
	}
	return errors.New("GitHub refused the sign-in. Try again")
}

func (t token) account(a account) account {
	a.Access, a.Refresh, a.Expires, a.Ended = t.access, t.refresh, time.Time{}, false
	if t.lasts > 0 {
		a.Expires = time.Now().Add(t.lasts).UTC().Round(0) // the clock on the wall: a VPS that sleeps does not stop a token from ending
	}
	return a
}

func asPerson(person string, a account) caller { return caller{person, "Bearer " + a.Access} }

// revoke ends a token at GitHub. What fails here ends by itself within hours, because its refresh token is forgotten. Not
// the whole permission: the same GitHub account can be connected by somebody else on this VPS.
func (c *Connection) revoke(ctx context.Context, a account) {
	app, err := c.app()
	if err != nil || a.Access == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	login := base64.StdEncoding.EncodeToString([]byte(app.ClientID + ":" + app.Secret))
	_ = c.client.call(ctx, caller{"app", "Basic " + login}, http.MethodDelete, "/applications/"+url.PathEscape(app.ClientID)+"/token", map[string]string{"access_token": a.Access}, nil)
}

// tokenOf returns a token of a person that still works for a while.
func (c *Connection) tokenOf(ctx context.Context, person string) (account, error) {
	a, err := c.usable(person)
	if err != nil || a.Expires.IsZero() || time.Until(a.Expires) > renewEarly {
		return a, err
	}
	return c.renew(ctx, person, a.Access)
}

func (c *Connection) usable(person string) (account, error) {
	if _, err := c.app(); err != nil {
		return account{}, err
	}
	a, ok := c.account(person)
	if !ok {
		return a, errNotConnected
	}
	if a.Ended {
		return a, errEnded
	}
	return a, nil
}

// renew replaces a token, unless somebody else has done that while this one waited. It goes on when the caller gives up,
// because GitHub takes a refresh token only once, and the new one must not get lost.
func (c *Connection) renew(ctx context.Context, person, old string) (account, error) {
	if err := c.lock(ctx); err != nil {
		return account{}, err
	}
	defer c.unlock()
	a, err := c.usable(person)
	if err != nil || a.Access != old {
		return a, err
	}
	app, err := c.app()
	if err != nil {
		return a, err
	}
	t := token{}
	if a.Refresh == "" {
		err = loginRefusal("bad_refresh_token")
	} else {
		t, err = c.client.token(context.WithoutCancel(ctx), url.Values{"client_id": {app.ClientID}, "client_secret": {app.Secret},
			"grant_type": {"refresh_token"}, "refresh_token": {a.Refresh}})
	}
	if err = c.explain(err); errors.Is(err, errEnded) {
		a.Ended, a.Access, a.Refresh = true, "", ""
		c.keep(person, a)
		return a, err
	}
	if err != nil {
		return a, err
	}
	a = t.account(a)
	c.keep(person, a)
	return a, nil
}

// ask sends a request for a person.
func (c *Connection) ask(ctx context.Context, person, path string, into any) error {
	for try := 1; ; try++ {
		a, err := c.tokenOf(ctx, person)
		if err != nil {
			return err
		}
		err = c.client.call(ctx, asPerson(person, a), http.MethodGet, path, nil, into)
		if !isRefused(err, http.StatusUnauthorized) || try == 2 {
			return err
		}
		// Ended before its time, perhaps because the person took the permission away. Renewing finds that out.
		if _, err := c.renew(ctx, person, a.Access); err != nil {
			return err
		}
	}
}
