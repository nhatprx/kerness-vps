// Package cloudflaretest is a small Cloudflare for tests: the sign-in service with the real rules of OAuth, domains, DNS
// records and tunnels. It knows nothing of the package that it tests, so that both cannot share a mistake.
//
// The answers to a token that is not known are copied from the real one. What it says to a token without a permission, and
// how long it takes an old refresh token again (Grace), are not documented and could not be tried without an account.
package cloudflaretest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// Client is the OAuth client that is registered, for the address ReturnTo and Scopes.
	Client   = "0123456789abcdef0123456789abcdef"
	ReturnTo = "http://localhost:8787/cloudflare"
	Scopes   = "zone.read dns.read dns.write argotunnel.read argotunnel.write offline_access"

	accessLasts = time.Hour
	codeLasts   = 10 * time.Minute
)

type Zone struct{ ID, Name, Status, Account, AccountName string }

type Record struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
	Comment string `json:"comment"`

	Zone string `json:"-"` // ID
}

type Tunnel struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Status    string          `json:"status"`
	DeletedAt *time.Time      `json:"deleted_at"` // a deleted one can still be read
	Account   string          `json:"-"`
	Config    json.RawMessage `json:"-"`
}

// Fault is something that goes wrong with a request.
type Fault struct {
	Status     int           // answer with this and a page, without doing anything
	RetryAfter int           // seconds, with Status
	Lost       bool          // do it, and break the line before the answer
	Slow       time.Duration // do it, and answer only after this
}

// permission is what came from one sign-in.
type permission struct {
	scope     string
	isRevoked bool
}

type accessToken struct {
	*permission
	expires time.Time // zero for an API token
	zones   []string  // the IDs of the only domains that it is for, or none for all
}

// sees tells whether a token is for a domain. Its tunnels are those of the whole account of such a domain, as at the real one.
func (a accessToken) sees(z Zone) bool { return len(a.zones) == 0 || slices.Contains(a.zones, z.ID) }

type refreshToken struct {
	*permission
	used time.Time // zero while it is the newest one
}

type code struct {
	scope, challenge string
	expires          time.Time
	made             *permission // once it was used
}

type Cloud struct {
	URL   string        // of the API, and of the sign-in service
	Grace time.Duration // in which an old refresh token still works

	mu      sync.Mutex
	now     time.Time
	zones   []Zone
	forbids int // the code with which the domains are refused, or 0
	records []Record
	tunnels []*Tunnel
	codes   map[string]*code
	access  map[string]*accessToken
	refresh map[string]*refreshToken
	secrets []string
	calls   map[string]int
	faults  map[string][]Fault
	isDown  bool
	total   int // of all calls
	failAt  map[int]Fault
}

// New starts a Cloudflare with the domain example.com, on this computer only.
func New(t testing.TB) *Cloud {
	t.Helper()
	c := Make()
	srv := httptest.NewServer(c)
	c.URL = srv.URL
	t.Cleanup(srv.Close)
	return c
}

// Make is New for somebody else to serve. It needs the URL then.
func Make() *Cloud {
	return &Cloud{Grace: 10 * time.Second, now: time.Now(), codes: map[string]*code{}, access: map[string]*accessToken{}, refresh: map[string]*refreshToken{},
		calls: map[string]int{}, faults: map[string][]Fault{}, failAt: map[int]Fault{}, zones: []Zone{{"z1", "example.com", "active", "a1", "Home"}}}
}

// Now is the time at this Cloudflare. It stands still until Wait.
func (c *Cloud) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *Cloud) Wait(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *Cloud) SetZones(zones ...Zone) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.zones = zones
}

// ForbidZones refuses the domains to everybody from now on, while signing in and renewing still work. 0 allows them again.
func (c *Cloud) ForbidZones(code int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forbids = code
}

func (c *Cloud) AddRecord(r Record) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r.ID = rand.Text()
	c.records = append(c.records, r)
}

func (c *Cloud) Records() []Record {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.records)
}

func (c *Cloud) Tunnels() (list []Tunnel) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.tunnels {
		list = append(list, *t)
	}
	return list
}

// DeleteTunnels is the owner who deletes all tunnels at Cloudflare.
func (c *Cloud) DeleteTunnels() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.tunnels {
		if t.DeletedAt == nil {
			now := c.now
			t.DeletedAt = &now
		}
	}
}

// SetTunnels gives all tunnels a status, such as healthy.
func (c *Cloud) SetTunnels(status string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.tunnels {
		t.Status = status
	}
}

// Token makes an API token with these permissions, named like the scopes.
func (c *Cloud) Token(scopes string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	token := c.secret("cfat_")
	c.access[token] = &accessToken{permission: &permission{scope: scopes}}
	return token
}

// TokenFor makes an API token that is limited to some domains, named by their IDs.
func (c *Cloud) TokenFor(scopes string, zones ...string) string {
	token := c.Token(scopes)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.access[token].zones = zones
	return token
}

// Revoke ends one token, as somebody does who deletes it at Cloudflare.
func (c *Cloud) Revoke(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.access[token].isRevoked = true
}

// Authorize is the owner who opens the address, signs in and agrees. It returns the address that the browser is sent to.
func (c *Cloud) Authorize(address string) string { return c.AuthorizeOnly(address, "") }

// AuthorizeOnly gives other scopes than what was asked for.
func (c *Cloud) AuthorizeOnly(address, scopes string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, err := url.Parse(address)
	if err != nil || !strings.HasPrefix(address, c.URL+"/oauth2/auth?") {
		return "not a page of Cloudflare"
	}
	q := u.Query()
	back := func(values url.Values) string {
		values.Set("state", q.Get("state"))
		return ReturnTo + "?" + values.Encode()
	}
	asked := strings.Fields(q.Get("scope"))
	switch {
	case q.Get("client_id") != Client || q.Get("redirect_uri") != ReturnTo: // it would not send anybody anywhere
		return "Cloudflare shows an error"
	case len(q.Get("state")) < 8:
		return back(url.Values{"error": {"invalid_state"}})
	case q.Get("response_type") != "code":
		return back(url.Values{"error": {"unsupported_response_type"}})
	case q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43: // needed without a secret
		return back(url.Values{"error": {"invalid_request"}})
	case slices.ContainsFunc(asked, func(s string) bool { return !slices.Contains(strings.Fields(Scopes), s) }):
		return back(url.Values{"error": {"invalid_scope"}, "error_description": {"The scope is not allowed"}})
	}
	if scopes == "" {
		scopes = q.Get("scope")
	}
	value := c.secret("code-")
	c.codes[value] = &code{scope: scopes, challenge: q.Get("code_challenge"), expires: c.now.Add(codeLasts)}
	return back(url.Values{"code": {value}, "scope": {scopes}, "iss": {c.URL}})
}

// RevokeAll is the owner who takes all permissions away at Cloudflare.
func (c *Cloud) RevokeAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, a := range c.access {
		a.isRevoked = true
	}
	for _, r := range c.refresh {
		r.isRevoked = true
	}
}

// Live counts the permissions from sign-ins that still work.
func (c *Cloud) Live() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	live := map[*permission]bool{}
	for _, r := range c.refresh {
		if !r.isRevoked {
			live[r.permission] = true
		}
	}
	return len(live)
}

// Fail makes the next requests for a path go wrong, one for each fault.
func (c *Cloud) Fail(path string, faults ...Fault) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.faults[path] = append(c.faults[path], faults...)
}

// FailCall makes a single request go wrong, whatever it is for: 1 is the next one.
func (c *Cloud) FailCall(number int, fault Fault) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failAt[c.total+number] = fault
}

// SetDown makes every request fail, until it is called with false.
func (c *Cloud) SetDown(isDown bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.isDown = isDown
}

// Total counts all requests until now.
func (c *Cloud) Total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.total
}

// Calls counts the requests for a path until now, also those that went wrong.
func (c *Cloud) Calls(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[path]
}

// Secrets are all codes and tokens that were ever given out. None may show up where people can read it.
func (c *Cloud) Secrets() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.secrets)
}

func (c *Cloud) secret(prefix string) string {
	s := prefix + rand.Text()
	c.secrets = append(c.secrets, s)
	return s
}

func (c *Cloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	c.mu.Lock()
	c.calls[path]++
	c.total++
	fault := c.failAt[c.total]
	if c.isDown {
		fault.Status = 502
	}
	if list := c.faults[path]; len(list) > 0 {
		fault, c.faults[path] = list[0], list[1:]
	}
	c.mu.Unlock()
	if fault.Status != 0 {
		if fault.RetryAfter != 0 {
			w.Header().Set("Retry-After", strconv.Itoa(fault.RetryAfter))
		}
		w.WriteHeader(fault.Status)
		io.WriteString(w, "<!doctype html><title>Error</title>")
		return
	}
	answer := httptest.NewRecorder()
	c.serve(answer, r)
	if fault.Lost {
		panic(http.ErrAbortHandler)
	}
	if fault.Slow > 0 {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(fault.Slow):
		}
	}
	maps.Copy(w.Header(), answer.Header())
	w.WriteHeader(answer.Code)
	w.Write(answer.Body.Bytes())
}

func (c *Cloud) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == "POST" && r.URL.Path == "/oauth2/token":
		c.serveToken(w, r)
	case r.Method == "POST" && r.URL.Path == "/oauth2/revoke":
		c.serveRevoke(w, r)
	default:
		c.serveAPI(w, r)
	}
}

func refuseLogin(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": "A long text of Cloudflare"})
}

// isClient checks the client of a request, which has no secret and says so by not sending one.
func isClient(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		refuseLogin(w, 400, "invalid_request")
		return false
	}
	if r.PostFormValue("client_id") != Client || r.PostForm.Has("client_secret") || r.Header.Get("Authorization") != "" {
		refuseLogin(w, 401, "invalid_client")
		return false
	}
	return true
}

func (c *Cloud) serveToken(w http.ResponseWriter, r *http.Request) {
	if !isClient(w, r) {
		return
	}
	var p *permission
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		given, isKnown := c.codes[r.PostForm.Get("code")]
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		length := len(r.PostForm.Get("code_verifier"))
		switch {
		case isKnown && given.made != nil: // used twice: somebody has stolen it
			given.made.isRevoked = true
			fallthrough
		case !isKnown, c.now.After(given.expires), r.PostForm.Get("redirect_uri") != ReturnTo,
			length < 43 || length > 128, base64.RawURLEncoding.EncodeToString(sum[:]) != given.challenge:
			refuseLogin(w, 400, "invalid_grant")
			return
		}
		p = &permission{scope: given.scope}
		given.made = p
	case "refresh_token":
		old, isKnown := c.refresh[r.PostForm.Get("refresh_token")]
		if isKnown && !old.used.IsZero() && c.now.Sub(old.used) > c.Grace { // the same here
			old.isRevoked = true
		}
		if !isKnown || old.isRevoked {
			refuseLogin(w, 400, "invalid_grant")
			return
		}
		if old.used.IsZero() {
			old.used = c.now
		}
		p = old.permission
	default:
		refuseLogin(w, 400, "unsupported_grant_type")
		return
	}
	access := c.secret("access.")
	c.access[access] = &accessToken{permission: p, expires: c.now.Add(accessLasts)}
	answer := map[string]any{"access_token": access, "expires_in": int(accessLasts.Seconds()), "scope": p.scope, "token_type": "bearer"}
	if slices.Contains(strings.Fields(p.scope), "offline_access") {
		refresh := c.secret("refresh.")
		c.refresh[refresh] = &refreshToken{permission: p}
		answer["refresh_token"] = refresh
	}
	json.NewEncoder(w).Encode(answer)
}

func (c *Cloud) serveRevoke(w http.ResponseWriter, r *http.Request) {
	if !isClient(w, r) {
		return
	}
	token := r.PostForm.Get("token")
	if t := c.refresh[token]; t != nil {
		t.isRevoked = true
	}
	if t := c.access[token]; t != nil {
		t.isRevoked = true
	}
}

func refuse(w http.ResponseWriter, status, code int, message string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []any{map[string]any{"code": code, "message": message}}, "messages": []any{}, "result": nil})
}

func send(w http.ResponseWriter, result any) {
	json.NewEncoder(w).Encode(map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": result})
}

// sendPage sends the part of a list that was asked for.
func sendPage[T any](w http.ResponseWriter, r *http.Request, list []T, usual, most int) {
	number := func(name string, otherwise int) int {
		if n, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil {
			return n
		}
		return otherwise
	}
	page, size := number("page", 1), number("per_page", usual)
	if page < 1 || size < 1 || size > most {
		refuse(w, 400, 1004, "This page is not valid")
		return
	}
	from := min((page-1)*size, len(list))
	part := list[from:min(from+size, len(list))]
	json.NewEncoder(w).Encode(map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": append([]T{}, part...),
		"result_info": map[string]int{"page": page, "per_page": size, "count": len(part), "total_count": len(list), "total_pages": (len(list) + size - 1) / size}})
}

func (c *Cloud) serveAPI(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	area := "zone"
	switch {
	case len(parts) > 2 && parts[2] == "dns_records":
		area = "dns"
	case len(parts) > 2 && parts[2] == "cfd_tunnel":
		area = "argotunnel"
	}
	header, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	token := c.access[header]
	may := func(right string) bool { return slices.Contains(strings.Fields(token.scope), area+"."+right) }
	switch {
	case token == nil || token.isRevoked || !token.expires.IsZero() && !c.now.Before(token.expires):
		if area == "zone" {
			refuse(w, 403, 9109, "Invalid access token")
		} else {
			refuse(w, 401, 10000, "Authentication error")
		}
		return
	case !may("write") && (r.Method != "GET" || !may("read")):
		refuse(w, 403, 9109, "Unauthorized to access requested resource")
		return
	}
	if len(parts) > 2 && len(token.zones) > 0 && !slices.ContainsFunc(c.zones, func(z Zone) bool { return token.sees(z) && (z.ID == parts[1] || z.Account == parts[1]) }) {
		refuse(w, 403, 10000, "Authentication error")
		return
	}
	switch {
	case area == "dns":
		c.serveRecords(w, r, parts[1], parts[3:])
	case area == "argotunnel":
		c.serveTunnels(w, r, parts[1], parts[3:])
	case r.Method == "GET" && r.URL.Path == "/zones" && c.forbids != 0:
		refuse(w, 403, c.forbids, "Forbidden")
	case r.Method == "GET" && r.URL.Path == "/zones":
		type account struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		type zone struct {
			ID      string  `json:"id"`
			Name    string  `json:"name"`
			Status  string  `json:"status"`
			Account account `json:"account"`
		}
		var list []zone
		for _, z := range c.zones {
			if name := r.URL.Query().Get("name"); token.sees(z) && (name == "" || name == z.Name) {
				list = append(list, zone{z.ID, z.Name, z.Status, account{z.Account, z.AccountName}})
			}
		}
		sendPage(w, r, list, 20, 50)
	default:
		refuse(w, 404, 7003, "Could not route to "+r.URL.Path)
	}
}

func (c *Cloud) serveRecords(w http.ResponseWriter, r *http.Request, zone string, rest []string) {
	if !slices.ContainsFunc(c.zones, func(z Zone) bool { return z.ID == zone }) {
		refuse(w, 404, 7003, "Could not route to "+r.URL.Path)
		return
	}
	if len(rest) == 0 && r.Method == "GET" {
		q := r.URL.Query()
		var list []Record
		for _, record := range c.records {
			if record.Zone == zone && (!q.Has("name") || q.Get("name") == record.Name) &&
				strings.HasPrefix(strings.ToLower(record.Comment), strings.ToLower(q.Get("comment.startswith"))) {
				list = append(list, record)
			}
		}
		sendPage(w, r, list, 100, 5_000_000)
		return
	}
	at := -1
	if len(rest) > 0 {
		if at = slices.IndexFunc(c.records, func(x Record) bool { return x.Zone == zone && x.ID == rest[0] }); at < 0 {
			refuse(w, 404, 81044, "Record does not exist.")
			return
		}
	}
	if r.Method == "DELETE" && at >= 0 {
		c.records = slices.Delete(c.records, at, at+1)
		send(w, map[string]string{"id": rest[0]})
		return
	}
	var in Record
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Type == "" || in.Name == "" || in.Content == "" {
		refuse(w, 400, 9000, "DNS record is invalid")
		return
	}
	in.Zone = zone
	switch {
	case r.Method == "PUT" && at >= 0:
		in.ID = rest[0]
		c.records[at] = in
	case r.Method == "POST" && at < 0:
		isAddress := func(kind string) bool { return kind == "A" || kind == "AAAA" || kind == "CNAME" }
		for _, other := range c.records {
			if other.Name == in.Name && isAddress(other.Type) && isAddress(in.Type) && (other.Type == "CNAME" || in.Type == "CNAME") {
				refuse(w, 400, 81053, "An A, AAAA, or CNAME record with that host already exists.")
				return
			}
		}
		in.ID = rand.Text()
		c.records = append(c.records, in)
	default:
		refuse(w, 405, 10405, "Method not allowed")
		return
	}
	send(w, in)
}

func (c *Cloud) serveTunnels(w http.ResponseWriter, r *http.Request, account string, rest []string) {
	if len(rest) == 0 {
		if r.Method == "GET" {
			var list []Tunnel
			q := r.URL.Query()
			for _, t := range c.tunnels {
				if t.Account == account && (!q.Has("name") || q.Get("name") == t.Name) && (q.Get("is_deleted") != "false" || t.DeletedAt == nil) {
					list = append(list, *t)
				}
			}
			sendPage(w, r, list, 20, 1000)
			return
		}
		var in struct {
			Name string `json:"name"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Name == "" {
			refuse(w, 400, 1003, "A tunnel needs a name")
			return
		}
		if slices.ContainsFunc(c.tunnels, func(t *Tunnel) bool { return t.Account == account && t.Name == in.Name && t.DeletedAt == nil }) {
			refuse(w, 409, 1013, "You already have a tunnel with this name")
			return
		}
		t := &Tunnel{ID: rand.Text(), Name: in.Name, Status: "inactive", Account: account}
		c.tunnels = append(c.tunnels, t)
		send(w, t)
		return
	}
	at := slices.IndexFunc(c.tunnels, func(t *Tunnel) bool { return t.Account == account && t.ID == rest[0] })
	if at < 0 {
		refuse(w, 404, 1003, "Tunnel not found")
		return
	}
	t := c.tunnels[at]
	switch request := r.Method + " " + strings.Join(rest[1:], "/"); {
	case request == "GET ":
		send(w, t)
	case t.DeletedAt != nil:
		refuse(w, 404, 1003, "Tunnel not found")
	case request == "DELETE ":
		now := c.now
		t.DeletedAt = &now
		send(w, t)
	case request == "GET token":
		send(w, c.secret("tunnel-"))
	case request == "PUT configurations":
		var in struct {
			Config json.RawMessage `json:"config"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			refuse(w, 400, 1056, "The configuration is not valid")
			return
		}
		t.Config = in.Config
		send(w, map[string]any{"tunnel_id": t.ID})
	case request == "DELETE connections":
		send(w, nil)
	default:
		refuse(w, 404, 7003, "Could not route to "+r.URL.Path)
	}
}
