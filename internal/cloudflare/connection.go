package cloudflare

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// File in the data folder. It is not in the backups: a copy of a refresh token is worthless after an hour, and using it
	// would end the connection of the VPS that it was copied from. After a restore, the owner connects again.
	File = "cloudflare.json"

	signInWithin = 10 * time.Minute // from pressing Connect to coming back
	renewEarly   = 5 * time.Minute  // before the access token ends
	spare        = 30 * time.Second // that an access token still has to work for
	retryAfter   = time.Minute      // when a renewal failed
	lookEvery    = 24 * time.Hour   // at the domains, which also keeps a sign-in alive that nothing else uses

	// Closing waits a little longer than a renewal can take, and less than systemd gives the dashboard to stop.
	renewWithin   = 14 * time.Second
	closeWithin   = 15 * time.Second
	connectWithin = time.Minute
)

// InputError is about something that the owner did or has to do. Its text is for the owner.
type InputError string

func (e InputError) Error() string { return string(e) }

const (
	ErrNotConnected = InputError("Connect Cloudflare first, on the page Cloudflare")
	ErrEnded        = InputError("Cloudflare ended the connection. Connect again on the page Cloudflare. Your domains keep working")
	ErrPaused       = InputError("An update of the VPS is not finished yet. Try again in a minute")

	errNoClient   = InputError("There is no OAuth client. Use an API token")
	errBadClient  = InputError("This is not the ID of an OAuth client. Copy it from the page OAuth clients at Cloudflare")
	errBadAddress = InputError("This is not the address of the page that Cloudflare sent you to. Copy all of it")
	errOldSignIn  = InputError("This sign-in is old. Press Connect again")
	errTooLittle  = InputError("Cloudflare did not give all the permissions that Kerness needs. Connect again, and leave all of them on")
	errBadLogin   = InputError("This answer does not come from Cloudflare. Press Connect again")
)

const (
	byOAuth = "oauth"
	byToken = "token"
)

var clientForm = regexp.MustCompile(`^[A-Za-z0-9_-]{8,100}$`)

// ZoneInfo is a domain as the dashboard shows it.
type ZoneInfo struct {
	Name    string `json:"name"`
	Account string `json:"account"`
	Status  string `json:"status"`
}

// credential is the content of the file.
type credential struct {
	OwnClient string     `json:"ownClient,omitempty"` // the ID of an OAuth client that the owner made
	Kind      string     `json:"kind"`                // "" while not connected
	Access    string     `json:"access,omitempty"`    // or the API token
	Expires   time.Time  `json:"expires,omitzero"`
	Refresh   string     `json:"refresh,omitempty"`
	Scope     string     `json:"scope,omitempty"`
	Client    string     `json:"client,omitempty"` // only this one can renew it
	Since     time.Time  `json:"since,omitzero"`
	Looked    time.Time  `json:"looked,omitzero"` // at the domains
	Ended     bool       `json:"ended,omitempty"`
	Zones     []ZoneInfo `json:"zones,omitempty"`
}

// State is what the owner sees. It never contains a token.
type State struct {
	Kind          string     `json:"kind"`
	CanSignIn     bool       `json:"canSignIn"`
	OwnClient     string     `json:"ownClient"`
	Since         int64      `json:"since"`
	Error         *string    `json:"error"`
	Zones         []ZoneInfo `json:"zones"`
	TokenPage     string     `json:"tokenPage"`
	UserTokenPage string     `json:"userTokenPage"`
}

// attempt is a sign-in that is under way.
type attempt struct {
	client, state, verifier string
	since                   time.Time
}

// Endpoints are where Cloudflare answers. Only tests use others than Real.
type Endpoints struct{ API, Login string }

var Real = Endpoints{API: API, Login: "https://dash.cloudflare.com"}

// Connection is the one way in which this VPS uses the Cloudflare account of the owner. It keeps itself alive.
type Connection struct {
	file     string
	api      string
	login    login
	isPaused func() bool
	notice   func(message string, ok bool)
	now      func() time.Time

	busy chan struct{} // holds one entry while something is being changed. A channel, so that waiting can end

	mu        sync.Mutex
	saved     credential
	unsaved   bool // the file is older than what is here
	attempt   *attempt
	isRefused bool      // Cloudflare does not take the access token, before its time
	renewed   time.Time // the access token was new then
	notBefore time.Time // the next renewal
	trouble   error     // with the file or with renewing, or nil
	refusal   error     // of the domains, or nil. Apart from trouble, because renewing can go on working all the same
	isClosed  bool
}

// Open always gives a connection that can be used. When the file is damaged, State says so, and the owner connects again.
// While isPaused, nothing is renewed: an update that fails brings back the data of before, and with it an old refresh token.
func Open(dir string, at Endpoints, isPaused func() bool, notice func(message string, ok bool)) *Connection {
	return OpenFile(filepath.Join(dir, File), at, isPaused, notice)
}

// OpenFile does the same for the account of somebody else, see internal/owndomains.
func OpenFile(file string, at Endpoints, isPaused func() bool, notice func(message string, ok bool)) *Connection {
	c := &Connection{file: file, api: at.API, login: newLogin(at.Login), isPaused: isPaused, notice: notice, now: time.Now,
		busy: make(chan struct{}, 1)}
	raw, err := os.ReadFile(c.file)
	if err == nil {
		err = json.Unmarshal(raw, &c.saved)
	}
	if err == nil && c.saved.Kind != "" && c.saved.Kind != byOAuth && c.saved.Kind != byToken {
		err = errors.New("its content is unknown")
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.saved = credential{}
		c.trouble = fmt.Errorf("The connection to Cloudflare could not be read, so connect again: %w", err)
	}
	return c
}

func (c *Connection) lock(ctx context.Context) error {
	select {
	case c.busy <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Connection) unlock() { <-c.busy }

// change starts something that the owner wants to change. It ends with unlock.
func (c *Connection) change(ctx context.Context) error {
	if err := c.lock(ctx); err != nil {
		return err
	}
	if err := c.canChange(); err != nil {
		c.unlock()
		return err
	}
	return nil
}

func (c *Connection) canChange() error {
	c.mu.Lock()
	isClosed := c.isClosed
	c.mu.Unlock()
	if isClosed {
		return errors.New("The dashboard is stopping")
	}
	if c.isPaused() {
		return ErrPaused
	}
	return nil
}

func (c *Connection) current() credential {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.saved
}

func (s credential) clientID() string { return cmp.Or(s.OwnClient, ClientID) }

func (c *Connection) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := State{Kind: c.saved.Kind, CanSignIn: c.saved.clientID() != "", OwnClient: c.saved.OwnClient,
		Zones: append([]ZoneInfo{}, c.saved.Zones...), TokenPage: TokenPage, UserTokenPage: UserTokenPage}
	if !c.saved.Since.IsZero() {
		s.Since = c.saved.Since.UnixMilli()
	}
	err := cmp.Or(c.refusal, c.trouble)
	if c.saved.Ended {
		err = ErrEnded
	}
	if err != nil {
		text := err.Error()
		s.Error = &text
	}
	return s
}

// UseClient sets the ID of an OAuth client that the owner has made at Cloudflare, or removes it. What is connected stays.
func (c *Connection) UseClient(ctx context.Context, id string) error {
	if id != "" && !clientForm.MatchString(id) {
		return errBadClient
	}
	if err := c.change(ctx); err != nil {
		return err
	}
	defer c.unlock()
	next := c.current()
	next.OwnClient = id
	return c.replace(next)
}

// SignIn starts connecting, and returns the address at Cloudflare to go to. There is one sign-in at a time.
func (c *Connection) SignIn() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	client := c.saved.clientID()
	if client == "" {
		return "", errNoClient
	}
	c.attempt = &attempt{client: client, state: rand.Text() + rand.Text(), verifier: rand.Text() + rand.Text(), since: c.now()}
	return c.login.address(client, c.attempt.state, c.attempt.verifier), nil
}

// Accepts says why a new connection does not fit what is in use here, or nil. It is asked before the old one is gone, and
// must only use the client that it gets.
type Accepts func(ctx context.Context, client Client, zones []Zone) error

// Finish takes the address that Cloudflare sent the browser to.
func (c *Connection) Finish(ctx context.Context, address string, accepts Accepts) error {
	if err := c.change(ctx); err != nil {
		return err
	}
	defer c.unlock()
	started, code, err := c.answer(address)
	if err != nil {
		return explain(err)
	}
	// The code works only once. A page that is closed now must not leave a permission behind that nobody knows of.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), connectWithin)
	defer cancel()
	g, err := c.login.exchange(ctx, started.client, code, started.verifier)
	if err != nil {
		return explain(err)
	}
	next := credential{Kind: byOAuth, Access: g.access, Refresh: g.refresh, Scope: g.scope, Expires: c.at(g.lasts), Client: started.client}
	if g.lacks() != "" {
		c.drop(ctx, next)
		return errTooLittle
	}
	return c.connect(ctx, next, accepts)
}

// answer checks what came back from Cloudflare, and gives out the sign-in that it belongs to. That works once.
func (c *Connection) answer(address string) (attempt, string, error) {
	// The rest does not matter, and some phones leave out how an address begins.
	_, query, _ := strings.Cut(strings.TrimSpace(address), "?")
	query, _, _ = strings.Cut(query, "#")
	values, err := url.ParseQuery(query)
	if err != nil || len(address) > 8<<10 || values.Get("code") == "" && values.Get("error") == "" {
		return attempt{}, "", errBadAddress
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.attempt == nil || subtle.ConstantTimeCompare([]byte(values.Get("state")), []byte(c.attempt.state)) != 1 {
		return attempt{}, "", errOldSignIn
	}
	started := *c.attempt
	c.attempt = nil
	switch {
	case c.now().Sub(started.since) > signInWithin:
		return attempt{}, "", errOldSignIn
	case values.Has("iss") && strings.TrimSuffix(values.Get("iss"), "/") != c.login.at:
		return attempt{}, "", errBadLogin
	case values.Has("error"):
		code := values.Get("error")
		if !errorCode.MatchString(code) {
			code = "unknown"
		}
		return attempt{}, "", loginRefusal(code)
	}
	return started, values.Get("code"), nil
}

// UseToken connects with an API token that the owner made by hand.
func (c *Connection) UseToken(ctx context.Context, token string, accepts Accepts) error {
	token = strings.TrimSpace(token)
	if err := CheckToken(token); err != nil {
		return err
	}
	if err := c.change(ctx); err != nil {
		return err
	}
	defer c.unlock()
	ctx, cancel := context.WithTimeout(ctx, connectWithin)
	defer cancel()
	return c.connect(ctx, credential{Kind: byToken, Access: token}, accepts)
}

// connect tries a new credential, and only then replaces the old one.
func (c *Connection) connect(ctx context.Context, next credential, accepts Accepts) error {
	client := c.client(next)
	zones, err := client.Zones(ctx)
	if err != nil {
		err = Lacks(ZoneRight, err)
	} else if next.Kind == byToken { // nothing says which permissions it has
		err = checkRights(ctx, client, zones)
	}
	if err == nil && accepts != nil {
		err = accepts(ctx, client, zones)
	}
	old := c.current()
	if err == nil {
		next.OwnClient, next.Since, next.Looked, next.Zones = old.OwnClient, c.at(0), c.at(0), infos(zones)
		err = c.replace(next)
	}
	if err != nil {
		c.drop(ctx, next)
		return err
	}
	c.drop(ctx, old)
	return nil
}

// checkRights finds a permission that is missing now, and not when the first domain is added. It can only try to read.
func checkRights(ctx context.Context, client Client, zones []Zone) error {
	if len(zones) == 0 {
		return nil
	}
	zone := zones[0]
	for _, z := range zones {
		if z.Status == "active" {
			zone = z
			break
		}
	}
	if err := client.Call(ctx, http.MethodGet, "/accounts/"+url.PathEscape(zone.Account.ID)+"/cfd_tunnel?per_page=1", nil, nil); err != nil {
		return Lacks(TunnelRight, err)
	}
	return Lacks(DNSRight, client.Call(ctx, http.MethodGet, recordsPath(zone.ID)+"?per_page=1", nil, nil))
}

func infos(zones []Zone) []ZoneInfo {
	list := make([]ZoneInfo, len(zones))
	for i, z := range zones {
		list[i] = ZoneInfo{z.Name, z.Account.Name, z.Status}
	}
	return list
}

// replace saves what the owner has changed, and uses it only then. When that fails, everything stays as it was.
func (c *Connection) replace(next credential) error {
	if err := writeNow(c.file, next); err != nil {
		c.keep(c.current()) // it may have failed after the file was replaced
		return fmt.Errorf("Could not save the connection to Cloudflare: %w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !next.Since.Equal(c.saved.Since) { // another connection
		c.isRefused, c.renewed, c.notBefore, c.trouble, c.refusal = false, c.now(), time.Time{}, nil, nil
	}
	c.saved, c.unsaved = next, false
	return nil
}

// keep saves what Cloudflare has changed. There is no way back from that, so it is used even when saving fails.
func (c *Connection) keep(s credential) {
	err := writeNow(c.file, s)
	c.mu.Lock()
	isNews := err != nil && !c.unsaved
	c.saved, c.unsaved = s, err != nil
	c.mu.Unlock()
	if isNews {
		c.notice(fmt.Sprintf("Could not save the connection to Cloudflare. It works until the dashboard restarts, and the VPS keeps trying: %v", err), false)
	}
}

// drop ends a permission at Cloudflare that is not used here any more. An API token cannot do that to itself.
func (c *Connection) drop(ctx context.Context, s credential) {
	if err := c.revoke(ctx, s); err != nil {
		c.notice("An old permission of this VPS is still at Cloudflare. Remove it there: "+Permissions, true)
	}
}

func (c *Connection) revoke(ctx context.Context, s credential) error {
	if s.Kind != byOAuth || s.Ended {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), renewWithin)
	defer cancel()
	return c.login.revoke(ctx, s.Client, cmp.Or(s.Refresh, s.Access))
}

// Disconnect ends the permission at Cloudflare and forgets it. The connection is gone here also when Cloudflare cannot be
// reached. Then left says what the owner has to remove there. Only when err is not nil, it is still there.
func (c *Connection) Disconnect(ctx context.Context) (left string, err error) {
	if err := c.change(ctx); err != nil {
		return "", err
	}
	defer c.unlock()
	old := c.current()
	if err := c.revoke(ctx, old); err != nil {
		left = "Cloudflare did not confirm it, so the permission of this VPS may still be there. Remove it at " + Permissions
	}
	if old.Kind == byToken {
		left = "The API token still exists at Cloudflare. Delete it at https://dash.cloudflare.com/profile/api-tokens"
		if strings.HasPrefix(old.Access, "cfat_") { // it belongs to the account, not to a person
			left = "The API token still exists at Cloudflare. Delete it at https://dash.cloudflare.com/?to=/:account/settings/api-tokens"
		}
	}
	if old.OwnClient != "" {
		err = writeNow(c.file, credential{OwnClient: old.OwnClient})
	} else {
		err = removeNow(c.file)
	}
	if err != nil {
		return left, fmt.Errorf("Could not remove the connection to Cloudflare from the disk: %w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.saved, c.unsaved, c.isRefused = credential{OwnClient: old.OwnClient}, false, false
	c.attempt, c.trouble, c.refusal = nil, nil, nil
	return left, nil
}

// at is a time from now as the clock on the wall shows it, because a VPS that sleeps does not stop a token from ending.
func (c *Connection) at(from time.Duration) time.Time { return c.now().Add(from).UTC().Round(0) }

func (c *Connection) client(s credential) Client {
	return Client{API: c.api, Token: s.Access, refused: c.refused}
}

// refused hears that Cloudflare does not know a token. One that is new was just accepted, so then it is about something
// else, such as a missing permission, and renewing would not help.
func (c *Connection) refused(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.saved.Kind == byOAuth && c.saved.Access == token && (c.renewed.IsZero() || c.now().Sub(c.renewed) >= renewEarly) {
		c.isRefused = true
	}
}

// Client is for a few calls now. Do not keep it: its token works for minutes to come, not for ever.
func (c *Connection) Client(ctx context.Context) (Client, error) {
	if !c.hasWork() {
		return c.usable()
	}
	if err := c.lock(ctx); err != nil {
		return Client{}, err
	}
	// Goes on when the caller gives up, because a new refresh token must not get lost.
	done := make(chan error, 1)
	go func() {
		defer c.unlock()
		done <- c.work(context.WithoutCancel(ctx))
	}()
	select {
	case <-ctx.Done():
		return Client{}, ctx.Err()
	case failed := <-done:
		client, err := c.usable()
		if err != nil && failed != nil {
			err = failed
		}
		return client, err
	}
}

// usable gives out the access token, also when renewing it has failed and it still works for a while.
func (c *Connection) usable() (Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch s := c.saved; {
	case s.Kind == "":
		return Client{}, ErrNotConnected
	case s.Ended:
		return Client{}, ErrEnded
	case s.Kind == byToken, !c.isRefused && s.Expires.Sub(c.now()) > spare:
		return c.client(s), nil
	case c.trouble != nil:
		return Client{}, c.trouble
	}
	return Client{}, errNoAnswer
}

func (c *Connection) hasWork() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unsaved || c.needsRenewal()
}

func (c *Connection) needsRenewal() bool {
	s := c.saved
	return s.Kind == byOAuth && !s.Ended && (c.isRefused || s.Expires.Sub(c.now()) <= renewEarly) && !c.now().Before(c.notBefore)
}

// work saves what could not be saved, and renews the access token when that is due. Others may have done it meanwhile.
func (c *Connection) work(ctx context.Context) error {
	if !c.hasWork() {
		return nil
	}
	if err := c.canChange(); err != nil {
		return err
	}
	c.mu.Lock()
	s, unsaved, isDue := c.saved, c.unsaved, c.needsRenewal()
	c.mu.Unlock()
	if unsaved && !isDue {
		c.keep(s)
	}
	if !isDue {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, renewWithin)
	defer cancel()
	g, err := c.login.renew(ctx, s.Client, s.Refresh)
	if isOver(err) {
		s.Ended, s.Access, s.Refresh = true, "", ""
		c.keep(s)
		c.notice("Cloudflare ended the connection. Websites keep working, but new domains and Auto-update IP wait: when the address of your home changes, "+
			"devices outside cannot find the VPS. Connect again on the page Cloudflare", false)
		return ErrEnded
	}
	if err == nil {
		s.Access, s.Expires = g.access, c.at(g.lasts)
		s.Refresh, s.Scope = cmp.Or(g.refresh, s.Refresh), cmp.Or(g.scope, s.Scope)
		c.keep(s) // before the first use, so that a crash cannot bring back the old one
	}
	wait := retryAfter
	var busy busyError
	if errors.As(err, &busy) {
		wait = busy.wait
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trouble, c.notBefore = err, c.now().Add(wait)
	if err == nil {
		c.isRefused, c.renewed = false, c.now()
	}
	return err
}

// Run looks at the domains once a day, until ctx ends. That keeps the connection alive and notices its end.
func (c *Connection) Run(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		c.look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (c *Connection) look(ctx context.Context) { c.Look(ctx, false) }

// Look asks for the domains when that is due, or with isUrgent now, because something was refused.
func (c *Connection) Look(ctx context.Context, isUrgent bool) {
	before := c.current()
	isDue := before.Kind != "" && !before.Ended && (isUrgent || c.now().Sub(before.Looked) >= lookEvery)
	if !isDue && !c.hasWork() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, connectWithin)
	defer cancel()
	client, err := c.Client(ctx) // tells the owner itself when the connection has ended
	if err != nil || !isDue {
		return
	}
	zones, err := client.Zones(ctx)
	if before.Kind == byOAuth && isDead(err) { // perhaps taken away at Cloudflare. Renewing finds that out
		if client, err = c.Client(ctx); err != nil {
			return
		}
		zones, err = client.Zones(ctx)
	}
	if c.change(ctx) != nil {
		return
	}
	defer c.unlock()
	s := c.current()
	if s.Kind != before.Kind || !s.Since.Equal(before.Since) { // connected again meanwhile
		return
	}
	if err == nil {
		s.Looked, s.Zones = c.at(0), infos(zones)
		c.keep(s)
	}
	if IsDenied(err) {
		err = InputError("Cloudflare does not accept the connection any more. Connect again on the page Cloudflare. Your domains keep working")
	} else if err != nil {
		return // try again in an hour
	}
	c.mu.Lock()
	isNews := err != nil && c.refusal == nil
	c.refusal = err
	c.mu.Unlock()
	if isNews {
		c.notice(err.Error(), false)
	}
}

// Close waits for a renewal that is under way, and allows no other.
func (c *Connection) Close() {
	c.mu.Lock()
	c.isClosed = true
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), closeWithin)
	defer cancel()
	if c.lock(ctx) == nil {
		c.unlock()
	}
}
