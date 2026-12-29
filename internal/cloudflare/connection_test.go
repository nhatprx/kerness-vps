package cloudflare

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-control/internal/cloudflare/cloudflaretest"
	"vps-control/internal/tunnel"
)

const (
	tokenPath  = "/oauth2/token"
	revokePath = "/oauth2/revoke"
	allRights  = "zone.read dns.write argotunnel.write"
)

type notice struct {
	message string
	ok      bool
}

type fixture struct {
	*Connection
	t        *testing.T
	cloud    *cloudflaretest.Cloud
	dir      string
	isPaused atomic.Bool

	mu      sync.Mutex
	notices []notice
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, cloud: cloudflaretest.New(t), dir: t.TempDir()}
	f.open()
	return f
}

// open is a start of the dashboard.
func (f *fixture) open() {
	f.Connection = Open(f.dir, Endpoints{API: f.cloud.URL, Login: f.cloud.URL}, f.isPaused.Load, func(message string, ok bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.notices = append(f.notices, notice{message, ok})
	})
	f.now, f.login.pause = f.cloud.Now, time.Millisecond
}

// connected has signed in with OAuth.
func connected(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	if err := f.UseClient(t.Context(), cloudflaretest.Client); err != nil {
		t.Fatal(err)
	}
	if err := f.Finish(t.Context(), f.cloud.Authorize(f.signIn()), nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) signIn() string {
	f.t.Helper()
	address, err := f.SignIn()
	if err != nil {
		f.t.Fatal(err)
	}
	return address
}

func (f *fixture) file() (s credential) {
	f.t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.dir, File))
	if err != nil {
		f.t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *fixture) alerts() (list []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.notices {
		if !n.ok {
			list = append(list, n.message)
		}
	}
	return list
}

// works checks that what Client gives out is accepted by Cloudflare.
func (f *fixture) works() {
	f.t.Helper()
	client, err := f.Client(f.t.Context())
	if err != nil {
		f.t.Fatalf("Client: %v", err)
	}
	if _, err := client.Zones(f.t.Context()); err != nil {
		f.t.Fatalf("Zones: %v", err)
	}
}

func (f *fixture) isEnded() bool {
	s := f.State()
	return s.Error != nil && *s.Error == ErrEnded.Error()
}

func TestAddress(t *testing.T) {
	if ReturnTo != "http://"+tunnel.LocalHost+ReturnPath {
		t.Error("Cloudflare sends the browser to another address than that of vps-connect")
	}
	if cloudflaretest.ReturnTo != ReturnTo || cloudflaretest.Scopes != scopes {
		t.Error("the address and scopes are not what is registered at Cloudflare")
	}
	f := newFixture(t)
	if _, err := f.SignIn(); err != errNoClient || f.State().CanSignIn {
		t.Errorf("without a client = %v", err)
	}
	if err := f.UseClient(t.Context(), "https://example.com"); err != errBadClient {
		t.Errorf("a wrong client ID = %v", err)
	}
	if err := f.UseClient(t.Context(), cloudflaretest.Client); err != nil || !f.State().CanSignIn {
		t.Fatal(err)
	}
	first := f.signIn()
	verifier := f.attempt.verifier
	u, _ := url.Parse(first)
	q := u.Query()
	sum := sha256.Sum256([]byte(verifier))
	for name, want := range map[string]string{"response_type": "code", "client_id": cloudflaretest.Client, "redirect_uri": "http://localhost:8787/cloudflare",
		"scope": scopes, "code_challenge_method": "S256", "code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]), "state": f.attempt.state} {
		if q.Get(name) != want {
			t.Errorf("%s = %q, want %q", name, q.Get(name), want)
		}
	}
	if len(q) != 7 || strings.Contains(first, verifier) || len(verifier) < 43 || len(q.Get("state")) < 43 {
		t.Errorf("address = %s", first)
	}
	second, _ := url.Parse(f.signIn())
	if second.Query().Get("state") == q.Get("state") || second.Query().Get("code_challenge") == q.Get("code_challenge") {
		t.Error("two sign-ins share a secret")
	}
}

func TestSignIn(t *testing.T) {
	f := connected(t)
	f.works()
	s := f.State()
	if s.Kind != "oauth" || s.Error != nil || len(s.Zones) != 1 || s.Zones[0] != (ZoneInfo{"example.com", "Home", "active"}) || s.Since == 0 {
		t.Errorf("State = %+v", s)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(f.dir, File)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("the file has mode %v, %v", info.Mode(), err)
		}
	}
	calls := f.cloud.Calls(tokenPath)
	f.open()
	f.works()
	if f.cloud.Calls(tokenPath) != calls {
		t.Error("a restart renewed a token that still works")
	}
}

func TestSignInThatIsRefused(t *testing.T) {
	f := connected(t)
	before := f.file()
	state := func() string { f.signIn(); return f.attempt.state }
	for name, tc := range map[string]struct {
		address func() string
		want    error
	}{
		"nothing":        {func() string { return "" }, errBadAddress},
		"junk":           {func() string { return "%%%?code=%zz" }, errBadAddress},
		"no code":        {func() string { return ReturnTo + "?state=" + state() }, errBadAddress},
		"very long":      {func() string { return ReturnTo + "?code=" + strings.Repeat("x", 100<<10) + "&state=" + state() }, errBadAddress},
		"no state":       {func() string { state(); return ReturnTo + "?code=x" }, errOldSignIn},
		"wrong state":    {func() string { state(); return ReturnTo + "?code=x&state=" + strings.Repeat("A", 52) }, errOldSignIn},
		"made up code":   {func() string { return ReturnTo + "?code=x&state=" + state() }, errOldSignIn},
		"other issuer":   {func() string { return ReturnTo + "?code=x&iss=https%3A%2F%2Fevil.example&state=" + state() }, errBadLogin},
		"cancelled":      {func() string { return ReturnTo + "?error=access_denied&state=" + state() }, InputError("You cancelled at Cloudflare. Nothing has changed")},
		"earlier one":    {func() string { old := f.cloud.Authorize(f.signIn()); f.signIn(); return old }, errOldSignIn},
		"after 11 min":   {func() string { a := f.cloud.Authorize(f.signIn()); f.cloud.Wait(11 * time.Minute); return a }, errOldSignIn},
		"no permanence":  {func() string { return f.cloud.AuthorizeOnly(f.signIn(), allRights) }, errTooLittle},
		"DNS is missing": {func() string { return f.cloud.AuthorizeOnly(f.signIn(), "zone.read argotunnel.write offline_access") }, errTooLittle},
	} {
		if err := f.Finish(t.Context(), tc.address(), nil); err != tc.want {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	address, calls := f.cloud.Authorize(f.signIn()), f.cloud.Calls(tokenPath)
	f.cloud.Wait(signInWithin + time.Second)
	if err := f.Finish(t.Context(), address, nil); err != errOldSignIn || f.cloud.Calls(tokenPath) != calls {
		t.Errorf("an old sign-in = %v, or its code was still sent", err)
	}
	err := f.Finish(t.Context(), ReturnTo+"?error=%3Cb%3Ebad&state="+state(), nil)
	if err == nil || strings.Contains(err.Error(), "<b>") {
		t.Errorf("an error code that is not one: %v", err)
	}
	if after := f.file(); after.Refresh != before.Refresh || !after.Since.Equal(before.Since) || f.cloud.Live() != 1 {
		t.Errorf("the old connection was touched, or %d permissions are left at Cloudflare", f.cloud.Live())
	}
	f.works()
}

func TestSignInWorksOnce(t *testing.T) {
	f := newFixture(t)
	f.UseClient(t.Context(), cloudflaretest.Client)
	address := f.cloud.Authorize(f.signIn())
	// As copied on a phone, which leaves out the beginning.
	if err := f.Finish(t.Context(), " "+strings.TrimPrefix(address, "http://")+"#\n", nil); err != nil {
		t.Fatal(err)
	}
	calls := f.cloud.Calls(tokenPath)
	if err := f.Finish(t.Context(), address, nil); err != errOldSignIn || f.cloud.Calls(tokenPath) != calls {
		t.Errorf("the second time = %v, and %d requests", err, f.cloud.Calls(tokenPath)-calls)
	}
	f.works()
}

func TestCodeIsNotSentTwice(t *testing.T) {
	f := newFixture(t)
	f.UseClient(t.Context(), cloudflaretest.Client)
	f.cloud.Fail(tokenPath, cloudflaretest.Fault{Lost: true})
	if err := f.Finish(t.Context(), f.cloud.Authorize(f.signIn()), nil); err == nil || f.cloud.Calls(tokenPath) != 1 {
		t.Errorf("Finish = %v after %d requests", err, f.cloud.Calls(tokenPath))
	}
	if s := f.State(); s.Kind != "" {
		t.Errorf("State = %+v", s)
	}
}

func TestClosedPageDoesNotStopTheSignIn(t *testing.T) {
	f := newFixture(t)
	f.UseClient(t.Context(), cloudflaretest.Client)
	f.cloud.Fail(tokenPath, cloudflaretest.Fault{Slow: 100 * time.Millisecond})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := f.Finish(ctx, f.cloud.Authorize(f.signIn()), nil); err != nil {
		t.Fatal(err)
	}
	f.works()
}

func TestReplacing(t *testing.T) {
	f := connected(t)
	old := f.file()
	no := errors.New("Choose the account that has shop.example.com")
	refuses := func(ctx context.Context, client Client, zones []Zone) error {
		if client.Token == old.Access || len(zones) != 1 || f.file().Refresh != old.Refresh {
			t.Error("was not asked about the new connection before the old one was replaced")
		}
		return no
	}
	if err := f.Finish(t.Context(), f.cloud.Authorize(f.signIn()), refuses); err != no {
		t.Errorf("Finish = %v", err)
	}
	if f.file().Refresh != old.Refresh || f.cloud.Live() != 1 {
		t.Error("the refused connection is still there")
	}
	f.works()
	if err := f.Finish(t.Context(), f.cloud.Authorize(f.signIn()), func(context.Context, Client, []Zone) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if f.file().Refresh == old.Refresh || f.cloud.Live() != 1 {
		t.Errorf("the old permission was not ended: %d are left", f.cloud.Live())
	}
	f.works()
	if err := f.UseToken(t.Context(), f.cloud.Token(allRights), nil); err != nil || f.cloud.Live() != 0 || f.State().Kind != "token" {
		t.Errorf("UseToken = %v, %d permissions left", err, f.cloud.Live())
	}
	f.works()
	if len(f.notices) != 0 {
		t.Errorf("notices: %v", f.notices)
	}
}

func TestOldPermissionThatCannotBeEnded(t *testing.T) {
	f := connected(t)
	f.cloud.Fail(revokePath, cloudflaretest.Fault{Status: 502}, cloudflaretest.Fault{Status: 502}, cloudflaretest.Fault{Status: 502})
	if err := f.Finish(t.Context(), f.cloud.Authorize(f.signIn()), nil); err != nil {
		t.Fatal(err)
	}
	f.works()
	if len(f.notices) != 1 || !f.notices[0].ok || !strings.Contains(f.notices[0].message, Permissions) {
		t.Errorf("notices: %v", f.notices)
	}
}

func TestToken(t *testing.T) {
	f := newFixture(t)
	if _, err := f.Client(t.Context()); err != ErrNotConnected {
		t.Errorf("before = %v", err)
	}
	for scopes, want := range map[string]string{
		"dns.write argotunnel.write":  "Zone, Zone, Read",
		"zone.read argotunnel.write":  "Zone, DNS, Edit",
		"zone.read dns.write billing": "Cloudflare Tunnel, Edit",
	} {
		if err := f.UseToken(t.Context(), f.cloud.Token(scopes), nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", scopes, err, want)
		}
	}
	for _, token := range []string{"", "short", strings.Repeat("a", 30) + "\nX: y"} {
		if err := f.UseToken(t.Context(), token, nil); err != ErrBadToken {
			t.Errorf("%q: %v", token, err)
		}
	}
	if s := f.State(); s.Kind != "" || s.Zones == nil {
		t.Errorf("State = %+v", s)
	}
	if err := f.UseToken(t.Context(), " "+f.cloud.Token(allRights)+"\n", nil); err != nil {
		t.Fatal(err)
	}
	f.cloud.Wait(1000 * time.Hour)
	f.works()
	f.open()
	f.works()
	if f.State().Kind != "token" || f.cloud.Calls(tokenPath) != 0 {
		t.Errorf("State = %+v", f.State())
	}
}

func TestAccountWithoutDomains(t *testing.T) {
	f := newFixture(t)
	f.cloud.SetZones()
	if err := f.UseToken(t.Context(), f.cloud.Token(allRights), nil); err != nil || f.State().Kind != "token" {
		t.Errorf("UseToken = %v", err)
	}
}

func TestRenewsOnceForAll(t *testing.T) {
	f := connected(t)
	old := f.file()
	f.cloud.Wait(56 * time.Minute)
	f.cloud.Fail(tokenPath, cloudflaretest.Fault{Slow: 50 * time.Millisecond})
	calls := f.cloud.Calls(tokenPath)
	var wait sync.WaitGroup
	for range 50 {
		wait.Go(func() {
			client, err := f.Client(t.Context())
			if err != nil || client.Token == old.Access {
				t.Errorf("Client = %v, or the old token", err)
				return
			}
			if f.file().Access != client.Token { // a crash now would bring back the old refresh token
				t.Error("used before it was saved")
			}
		})
	}
	wait.Wait()
	if n := f.cloud.Calls(tokenPath) - calls; n != 1 {
		t.Errorf("%d renewals", n)
	}
	// Those who come while the new token is being saved must not get it before that is done.
	old = f.file()
	f.cloud.Wait(56 * time.Minute)
	wait.Go(func() {
		for t.Context().Err() == nil {
			if client, err := f.usable(); err != nil || client.Token != old.Access {
				if err != nil || f.file().Access != client.Token {
					t.Errorf("given out before it was saved, or %v", err)
				}
				return
			}
		}
	})
	f.works()
	wait.Wait()
	for range 30 { // more than a day, with restarts
		f.cloud.Wait(time.Hour)
		f.works()
		f.open()
	}
	if f.cloud.Live() != 1 || len(f.notices) != 0 {
		t.Errorf("%d permissions, notices %v", f.cloud.Live(), f.notices)
	}
}

func TestLostAnswerIsAskedForAgain(t *testing.T) {
	for name, fault := range map[string]cloudflaretest.Fault{
		"broken line": {Lost: true}, "too slow": {Slow: 5 * time.Second}, "bad gateway": {Status: 502}, "a page": {Status: 403},
	} {
		t.Run(name, func(t *testing.T) {
			f := connected(t)
			f.login.within = 200 * time.Millisecond
			f.cloud.Wait(2 * time.Hour)
			f.cloud.Fail(tokenPath, fault, fault)
			f.works()
			f.cloud.Wait(2 * time.Hour)
			f.works() // the new refresh token is good as well
			if len(f.alerts()) != 0 || f.State().Error != nil {
				t.Errorf("alerts: %v", f.alerts())
			}
		})
	}
}

func TestCloudflareIsAway(t *testing.T) {
	f := connected(t)
	fault := cloudflaretest.Fault{Status: 503}
	f.cloud.Wait(57 * time.Minute)
	f.cloud.Fail(tokenPath, fault, fault, fault)
	calls := f.cloud.Calls(tokenPath)
	f.works() // the old token has three minutes left
	f.cloud.Wait(30 * time.Second)
	f.works()
	if n := f.cloud.Calls(tokenPath) - calls; n != 3 {
		t.Errorf("%d requests, want 3 at once and then a pause", n)
	}
	f.cloud.Wait(time.Hour)
	f.cloud.Fail(tokenPath, fault, fault, fault)
	for range 5 {
		if _, err := f.Client(t.Context()); err != errNoAnswer {
			t.Errorf("Client = %v", err)
		}
	}
	if n := f.cloud.Calls(tokenPath) - calls; n != 6 {
		t.Errorf("%d requests", n)
	}
	if s := f.State(); s.Kind != "oauth" || s.Error == nil || f.isEnded() {
		t.Errorf("State = %+v", s)
	}
	f.cloud.Wait(retryAfter)
	f.works()
	if f.State().Error != nil || len(f.alerts()) != 0 {
		t.Errorf("after that: %+v, %v", f.State(), f.alerts())
	}
}

func TestTooManyRequests(t *testing.T) {
	f := connected(t)
	f.cloud.Wait(2 * time.Hour)
	f.cloud.Fail(tokenPath, cloudflaretest.Fault{Status: 429, RetryAfter: 240})
	calls := f.cloud.Calls(tokenPath)
	for range 3 {
		var busy busyError
		if _, err := f.Client(t.Context()); !errors.As(err, &busy) {
			t.Errorf("Client = %v", err)
		}
		f.cloud.Wait(70 * time.Second)
	}
	if n := f.cloud.Calls(tokenPath) - calls; n != 1 {
		t.Errorf("asked %d times within the time to wait", n)
	}
	f.cloud.Wait(time.Minute)
	f.works()
}

func TestClosedRequestDoesNotStopRenewing(t *testing.T) {
	f := connected(t)
	old := f.file()
	f.cloud.Wait(2 * time.Hour)
	f.cloud.Fail(tokenPath, cloudflaretest.Fault{Slow: 200 * time.Millisecond})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := f.Client(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Client = %v", err)
	}
	f.Close() // waits
	if f.file().Refresh == old.Refresh {
		t.Error("the new refresh token was lost")
	}
	f.works()
	f.cloud.Wait(2 * time.Hour)
	if _, err := f.Client(t.Context()); err == nil {
		t.Error("renewed after Close")
	}
	f.open()
	f.works()
}

func TestEndedAtCloudflare(t *testing.T) {
	f := connected(t)
	f.cloud.RevokeAll()
	f.cloud.Wait(2 * time.Hour)
	calls := f.cloud.Calls(tokenPath)
	for range 3 {
		if _, err := f.Client(t.Context()); err != ErrEnded {
			t.Errorf("Client = %v", err)
		}
		f.cloud.Wait(time.Hour)
	}
	f.open()
	f.look(t.Context())
	if _, err := f.Client(t.Context()); err != ErrEnded || !f.isEnded() {
		t.Errorf("after a restart = %v", err)
	}
	if n := f.cloud.Calls(tokenPath) - calls; n != 1 || len(f.alerts()) != 1 {
		t.Errorf("asked %d times, alerts %v", n, f.alerts())
	}
	if s := f.file(); s.Refresh != "" || s.Access != "" || len(s.Zones) != 1 {
		t.Errorf("file = %+v", s)
	}
	if err := f.Finish(t.Context(), f.cloud.Authorize(f.signIn()), nil); err != nil || f.State().Error != nil {
		t.Errorf("connecting again = %v, %+v", err, f.State())
	}
	f.works()
}

// The fake has to be as strict as Cloudflare, or the tests above prove nothing.
func TestOldRefreshTokenEndsTheConnection(t *testing.T) {
	f := connected(t)
	old, err := os.ReadFile(filepath.Join(f.dir, File))
	if err != nil {
		t.Fatal(err)
	}
	f.cloud.Wait(2 * time.Hour)
	f.works()
	f.cloud.Wait(2 * time.Hour)
	os.WriteFile(filepath.Join(f.dir, File), old, 0o600) // as from a backup
	f.open()
	if _, err := f.Client(t.Context()); err != ErrEnded || f.cloud.Live() != 0 {
		t.Errorf("Client = %v, %d permissions left", err, f.cloud.Live())
	}
}

func TestPausedByAnUpdate(t *testing.T) {
	f := connected(t)
	address := f.signIn()
	f.cloud.Wait(57 * time.Minute)
	f.isPaused.Store(true)
	calls := f.cloud.Calls(tokenPath)
	f.works()
	f.cloud.Wait(time.Hour)
	if _, err := f.Client(t.Context()); err != ErrPaused {
		t.Errorf("Client = %v", err)
	}
	// What they would do at Cloudflare cannot be undone together with the update.
	_, err := f.Disconnect(t.Context())
	for _, err := range []error{err, f.Finish(t.Context(), f.cloud.Authorize(address), nil), f.UseToken(t.Context(), f.cloud.Token(allRights), nil)} {
		if err != ErrPaused {
			t.Errorf("a change = %v", err)
		}
	}
	if f.cloud.Calls(tokenPath) != calls || f.State().Error != nil {
		t.Errorf("asked Cloudflare, or has an error: %+v", f.State())
	}
	f.isPaused.Store(false)
	f.works()
}

func TestRefusedTokenIsRenewedEarly(t *testing.T) {
	for _, path := range []string{"/zones", "/zones/z1/dns_records"} {
		f := connected(t)
		f.cloud.Wait(10 * time.Minute)
		client, err := f.Client(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		f.cloud.RevokeAll()
		if err := client.Call(t.Context(), "GET", path, nil, nil); !IsDenied(err) {
			t.Fatalf("a token that was taken away: %v", err)
		}
		if _, err := f.Client(t.Context()); err != ErrEnded {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestMissingPermissionDoesNotRenewForEver(t *testing.T) {
	f := connected(t)
	calls := f.cloud.Calls(tokenPath)
	for range 20 { // four minutes
		f.refused(f.file().Access)
		f.works()
		f.cloud.Wait(12 * time.Second)
	}
	if n := f.cloud.Calls(tokenPath) - calls; n != 0 {
		t.Errorf("%d renewals of a new token", n)
	}
	f.refused("another token")
	f.cloud.Wait(5 * time.Minute)
	f.refused("another token")
	if f.works(); f.cloud.Calls(tokenPath) != calls {
		t.Error("renewed because of a token from before")
	}
}

func TestDiskThatCannotBeWritten(t *testing.T) {
	f := connected(t)
	good := f.file
	path := f.Connection.file
	f.cloud.Wait(2 * time.Hour)
	f.Connection.file = filepath.Join(f.dir, "missing", File)
	for range 3 {
		f.works()
	}
	if len(f.alerts()) != 1 {
		t.Errorf("alerts: %v", f.alerts())
	}
	if err := f.Finish(t.Context(), f.cloud.Authorize(f.signIn()), nil); err == nil || f.cloud.Live() != 1 {
		t.Errorf("a new connection that was not saved = %v, %d permissions", err, f.cloud.Live())
	}
	f.works()
	f.Connection.file = path
	f.works()
	if good().Refresh != f.current().Refresh {
		t.Error("not saved when the disk worked again")
	}
	f.cloud.Wait(2 * time.Hour)
	f.open()
	f.works()
}

func TestDamagedFile(t *testing.T) {
	f := connected(t)
	path := filepath.Join(f.dir, File)
	raw, _ := os.ReadFile(path)
	for _, content := range []string{string(raw[:len(raw)/2]), "", `{"kind":"magic","access":"x"}`} {
		os.WriteFile(path, []byte(content), 0o600)
		f.open()
		if s := f.State(); s.Kind != "" || s.Error == nil || !strings.Contains(*s.Error, "connect again") {
			t.Errorf("State = %+v", s)
		}
		if _, err := f.Client(t.Context()); err != ErrNotConnected {
			t.Errorf("Client = %v", err)
		}
	}
	if err := f.UseToken(t.Context(), f.cloud.Token(allRights), nil); err != nil || f.State().Error != nil {
		t.Errorf("connecting again = %v, %+v", err, f.State())
	}
}

func TestLooksOnceADay(t *testing.T) {
	f := connected(t)
	f.cloud.SetZones(cloudflaretest.Zone{ID: "z2", Name: "example.net", Status: "pending", Account: "a1", AccountName: "Home"})
	f.look(t.Context())
	if f.State().Zones[0].Name != "example.com" {
		t.Error("looked too early")
	}
	f.cloud.Wait(25 * time.Hour)
	f.look(t.Context())
	if zones := f.State().Zones; len(zones) != 1 || zones[0].Name != "example.net" || f.file().Zones[0] != zones[0] {
		t.Errorf("zones = %v", zones)
	}
	f.cloud.Wait(24*time.Hour + 10*time.Minute)
	if _, err := f.Client(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.cloud.Wait(10 * time.Minute)
	f.cloud.RevokeAll()
	f.look(t.Context()) // the token should still work, but does not
	if !f.isEnded() || len(f.alerts()) != 1 {
		t.Errorf("State = %+v, alerts %v", f.State(), f.alerts())
	}
}

func TestTokenThatWasDeleted(t *testing.T) {
	f := newFixture(t)
	if err := f.UseToken(t.Context(), f.cloud.Token(allRights), nil); err != nil {
		t.Fatal(err)
	}
	f.cloud.RevokeAll()
	for range 3 {
		f.cloud.Wait(25 * time.Hour)
		f.look(t.Context())
	}
	if f.State().Error == nil || len(f.alerts()) != 1 {
		t.Errorf("State = %+v, alerts %v", f.State(), f.alerts())
	}
	if _, err := f.Client(t.Context()); err != nil { // it may only be a limit to some addresses
		t.Errorf("Client = %v", err)
	}
}

// Somebody may forbid the program in the account while its sign-in goes on. Renewing works then, and must not hide that.
func TestDomainsThatAreForbidden(t *testing.T) {
	for _, code := range []int{9109, 10000} {
		f := connected(t)
		f.cloud.Wait(25 * time.Hour)
		f.cloud.ForbidZones(code)
		calls := f.cloud.Calls(tokenPath)
		for range 24 {
			f.look(t.Context())
			f.cloud.Wait(time.Hour)
			if _, err := f.Client(t.Context()); err != nil { // renews
				t.Fatal(err)
			}
			if s := f.State(); s.Error == nil || !strings.Contains(*s.Error, "does not accept the connection") {
				t.Errorf("code %d: the page does not say it: %+v", code, s)
				break
			}
		}
		for range 24 {
			f.look(t.Context())
			f.cloud.Wait(time.Hour)
		}
		if n := f.cloud.Calls(tokenPath) - calls; n < 24 {
			t.Errorf("code %d: only %d renewals", code, n)
		}
		if n := len(f.alerts()); n != 1 {
			t.Errorf("code %d: %d alerts, want 1", code, n)
		}

		f.cloud.ForbidZones(0)
		f.look(t.Context())
		if s := f.State(); s.Error != nil {
			t.Errorf("code %d: allowed again, but %q", code, *s.Error)
		}
		f.cloud.Wait(25 * time.Hour)
		f.cloud.ForbidZones(code)
		if f.look(t.Context()); f.State().Error == nil {
			t.Errorf("code %d: the second time is not told", code)
		}
		f.cloud.ForbidZones(0)
		if err := f.Finish(t.Context(), f.cloud.Authorize(f.signIn()), nil); err != nil || f.State().Error != nil {
			t.Errorf("code %d: connecting again = %v, %+v", code, err, f.State())
		}
	}
}

func TestDisconnect(t *testing.T) {
	f := connected(t)
	left, err := f.Disconnect(t.Context())
	if left != "" || err != nil || f.cloud.Live() != 0 {
		t.Errorf("Disconnect = %q, %v, %d permissions left", left, err, f.cloud.Live())
	}
	if s := f.file(); s.OwnClient != cloudflaretest.Client || s.Kind != "" || s.Refresh != "" || s.Access != "" {
		t.Errorf("file = %+v", s)
	}
	if err := f.UseClient(t.Context(), ""); err != nil {
		t.Fatal(err)
	}

	f = connected(t)
	fault := cloudflaretest.Fault{Status: 503}
	f.cloud.Fail(revokePath, fault, fault, fault)
	left, err = f.Disconnect(t.Context())
	if !strings.Contains(left, Permissions) || err != nil || f.State().Kind != "" {
		t.Errorf("while Cloudflare is away = %q, %v", left, err)
	}

	f = newFixture(t)
	if err := f.UseToken(t.Context(), f.cloud.Token(allRights), nil); err != nil {
		t.Fatal(err)
	}
	left, err = f.Disconnect(t.Context())
	if !strings.Contains(left, "account/settings/api-tokens") || err != nil {
		t.Errorf("with a token = %q, %v", left, err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, File)); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
	if left, err = f.Disconnect(t.Context()); left != "" || err != nil {
		t.Errorf("twice = %q, %v", left, err)
	}
}

// Secrets must not be in what the dashboard shows, in events, or in errors.
func TestSecretsStayInside(t *testing.T) {
	f := connected(t)
	var said []string
	hear := func(err error) {
		state, _ := json.Marshal(f.State())
		said = append(said, string(state))
		if err != nil {
			said = append(said, err.Error())
		}
	}
	fault := cloudflaretest.Fault{Lost: true}
	f.cloud.Fail(tokenPath, fault, fault, fault, fault)
	hear(f.Finish(t.Context(), f.cloud.Authorize(f.signIn()), nil))
	f.cloud.Wait(2 * time.Hour)
	_, err := f.Client(t.Context())
	hear(err)
	f.cloud.Wait(2 * time.Hour)
	_, err = f.Client(t.Context())
	hear(err) // ended, because all three answers were lost
	hear(f.UseToken(t.Context(), f.cloud.Token("zone.read"), nil))
	f.login.at = "http://127.0.0.1:0"
	f.signIn()
	hear(f.Finish(t.Context(), ReturnTo+"?code=my-secret-code&state="+f.attempt.state, nil))
	if !slices.ContainsFunc(said, func(s string) bool { return strings.Contains(s, ErrEnded.Error()) }) {
		t.Error("the connection has not ended")
	}
	for _, n := range f.notices {
		said = append(said, n.message)
	}
	for _, secret := range append(f.cloud.Secrets(), "my-secret-code") {
		for _, text := range said {
			if strings.Contains(text, secret) {
				t.Errorf("%q contains %q", text, secret)
			}
		}
	}
}

func TestTokenPages(t *testing.T) {
	for page, keys := range map[string]int{TokenPage: 3, UserTokenPage: 3} {
		_, query, _ := strings.Cut(page, "?")
		values, err := url.ParseQuery(query)
		var list []struct{ Key, Type string }
		if err := errors.Join(err, json.Unmarshal([]byte(values.Get("permissionGroupKeys")), &list)); err != nil || len(list) != keys || values.Get("name") != "VPS Control" {
			t.Errorf("%s: %v, %v", page, list, err)
		}
	}
}
