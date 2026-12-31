// Package githubtest is a small GitHub for tests: the pages where an App is made and a person agrees, the calls that
// Kerness uses, and git over HTTP.
package githubtest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Repo is a repository. Its files are in Hub.Dir, as NAME.git, when a test needs them.
type Repo struct {
	ID        int64
	Name      string // OWNER/NAME
	Private   bool
	Readers   []string // besides its owner
	Installed bool     // the App may read it
	Branches  []string
}

func (r Repo) owner() string { return strings.Split(r.Name, "/")[0] }

func (r Repo) isSeenBy(user string) bool {
	return user != "" && (r.owner() == user || slices.Contains(r.Readers, user))
}

// Hub is that GitHub. The lock is for tests that change it while it is in use.
type Hub struct {
	*httptest.Server
	Dir string

	t   testing.TB
	key *rsa.PrivateKey

	sync.Mutex
	Repos     []Repo
	Manifest  map[string]any // of the last App
	Team      string         // that the App was made for
	Calls     []string       // METHOD PATH?QUERY of the API
	IsGone    bool           // the App was deleted
	Busy      int            // so many calls are too many
	Lasts     time.Duration  // how long a new token of a person works
	secret    string
	codes     map[string]url.Values // what the sign-in was asked for, with the user
	people    map[string]string     // users by their tokens
	refresh   map[string]string     // and by their refresh tokens
	installed map[string]grant      // tokens of installations
	secrets   []string
	number    int
}

type grant struct {
	repository int64
	until      time.Time
}

// ClientID is that of every App here.
const ClientID = "Iv23test"

func New(t testing.TB) *Hub {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	h := &Hub{t: t, Dir: t.TempDir(), key: key, Lasts: 8 * time.Hour, codes: map[string]url.Values{}, people: map[string]string{}, refresh: map[string]string{}, installed: map[string]grant{}}
	h.secret = h.keep("secret")
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", h.token)
	mux.HandleFunc("/api/", h.api)
	mux.HandleFunc("/", h.git)
	h.Server = httptest.NewServer(mux)
	t.Cleanup(h.Close)
	return h
}

// API is where the calls go, as Web is for the pages.
func (h *Hub) API() string { return h.URL + "/api" }

// Secrets are all that must never be seen outside of the private file.
func (h *Hub) Secrets() []string {
	h.Lock()
	defer h.Unlock()
	return append(slices.Clone(h.secrets), "PRIVATE KEY")
}

func (h *Hub) keep(kind string) string {
	h.number++
	secret := fmt.Sprintf("%s_%d_%s", kind, h.number, rand.Text())
	h.secrets = append(h.secrets, secret)
	return secret
}

// Create is what the owner does on the page for a new App. It returns where GitHub sends the browser.
func (h *Hub) Create(page, manifest string) string {
	h.t.Helper()
	h.Lock()
	defer h.Unlock()
	u, err := url.Parse(page)
	h.Manifest = nil
	if err := json.Unmarshal([]byte(manifest), &h.Manifest); err != nil {
		h.t.Fatal(err)
	}
	h.Team = ""
	if team, ok := strings.CutPrefix(u.Path, "/organizations/"); ok {
		h.Team = strings.TrimSuffix(team, "/settings/apps/new")
	} else if u.Path != "/settings/apps/new" {
		h.t.Errorf("no page for a new App: %s", page)
	}
	if err != nil || u.Query().Get("state") == "" || h.Manifest["url"] == nil {
		h.t.Errorf("GitHub refuses %s with %s", page, manifest)
	}
	code := h.keep("manifest")
	h.codes[code] = url.Values{}
	return fmt.Sprint(h.Manifest["redirect_url"]) + "?" + url.Values{"code": {code}, "state": {u.Query().Get("state")}}.Encode()
}

// Authorize is what a person does on the page of the sign-in. It returns where GitHub sends the browser.
func (h *Hub) Authorize(page, user string) string {
	h.t.Helper()
	h.Lock()
	defer h.Unlock()
	u, err := url.Parse(page)
	if err != nil {
		h.t.Fatal(err)
	}
	asked := u.Query()
	known, _ := h.Manifest["callback_urls"].([]any)
	if u.Path != "/login/oauth/authorize" || asked.Get("client_id") != ClientID || !slices.Contains(known, any(asked.Get("redirect_uri"))) ||
		asked.Get("code_challenge_method") != "S256" || len(asked.Get("code_challenge")) != 43 || asked.Get("state") == "" {
		h.t.Errorf("GitHub refuses %s", page)
	}
	asked.Set("user", user)
	code := h.keep("code")
	h.codes[code] = asked
	return asked.Get("redirect_uri") + "?" + url.Values{"code": {code}, "state": {asked.Get("state")}}.Encode()
}

// Revoke is what a person does on the page of their permissions.
func (h *Hub) Revoke(user string) {
	h.Lock()
	defer h.Unlock()
	for _, tokens := range []map[string]string{h.people, h.refresh} {
		for token, one := range tokens {
			if one == user {
				delete(tokens, token)
			}
		}
	}
}

// Edit changes a repository.
func (h *Hub) Edit(name string, edit func(*Repo)) {
	h.t.Helper()
	h.Lock()
	defer h.Unlock()
	for i := range h.Repos {
		if h.Repos[i].Name == name {
			edit(&h.Repos[i])
			return
		}
	}
	h.t.Fatalf("no repository %s", name)
}

// People says how many tokens of people work.
func (h *Hub) People() int {
	h.Lock()
	defer h.Unlock()
	return len(h.people)
}

// Expire ends the tokens of installations, as GitHub does after an hour.
func (h *Hub) Expire() {
	h.Lock()
	defer h.Unlock()
	clear(h.installed)
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (h *Hub) token(w http.ResponseWriter, r *http.Request) {
	h.Lock()
	defer h.Unlock()
	refuse := func(code string) {
		reply(w, 200, map[string]string{"error": code, "error_description": "with " + r.FormValue("code")})
	}
	if h.IsGone || r.FormValue("client_id") != ClientID || r.FormValue("client_secret") != h.secret {
		refuse("incorrect_client_credentials")
		return
	}
	user := ""
	if r.FormValue("grant_type") == "refresh_token" {
		user = h.refresh[r.FormValue("refresh_token")]
		if user == "" {
			refuse("bad_refresh_token")
			return
		}
		delete(h.refresh, r.FormValue("refresh_token")) // once only, and the old token ends too
		for token, one := range h.people {
			if one == user {
				delete(h.people, token)
			}
		}
	} else {
		asked := h.codes[r.FormValue("code")]
		delete(h.codes, r.FormValue("code"))
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if asked.Get("user") == "" || asked.Get("redirect_uri") != r.FormValue("redirect_uri") || asked.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
			refuse("bad_verification_code")
			return
		}
		user = asked.Get("user")
	}
	access, refresh := h.keep("ghu"), h.keep("ghr")
	h.people[access], h.refresh[refresh] = user, user
	reply(w, 200, map[string]any{"access_token": access, "refresh_token": refresh, "expires_in": int(h.Lasts.Seconds()), "scope": "", "token_type": "bearer"})
}

func (h *Hub) isApp(r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
	if len(parts) != 3 || h.IsGone {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Iss      string
		Iat, Exp int64
	}
	_ = json.Unmarshal(raw, &claims)
	now := time.Now().Unix()
	return rsa.VerifyPKCS1v15(&h.key.PublicKey, 5, sum[:], signature) == nil && claims.Iss == ClientID && claims.Iat <= now && claims.Exp > now && claims.Exp-claims.Iat <= 600
}

func (r Repo) json() map[string]any {
	return map[string]any{"id": r.ID, "full_name": r.Name, "private": r.Private, "default_branch": "main", "pushed_at": time.Unix(1_700_000_000+r.ID, 0).UTC()}
}

func (h *Hub) find(name string) (Repo, bool) {
	i := slices.IndexFunc(h.Repos, func(r Repo) bool { return strings.EqualFold(r.Name, name) || strconv.FormatInt(r.ID, 10) == name })
	if i < 0 {
		return Repo{}, false
	}
	return h.Repos[i], true
}

// installationOf gives each account with an installed repository a number.
func installationOf(owner string) int64 {
	sum := sha256.Sum256([]byte(owner))
	return int64(sum[0])<<8 + int64(sum[1]) + 1
}

func part[T any](r *http.Request, all []T) []T {
	size, _ := strconv.Atoi(r.FormValue("per_page"))
	page, _ := strconv.Atoi(r.FormValue("page"))
	from := min(len(all), size*max(0, page-1))
	return append([]T{}, all[from:min(len(all), from+size)]...)
}

func (h *Hub) api(w http.ResponseWriter, r *http.Request) {
	h.Lock()
	defer h.Unlock()
	where := strings.TrimPrefix(r.URL.Path, "/api")
	h.Calls = append(h.Calls, r.Method+" "+strings.TrimPrefix(r.URL.RequestURI(), "/api"))
	refuse := func(status int) { reply(w, status, map[string]string{"message": "Refused"}) }
	if h.Busy > 0 {
		h.Busy--
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10))
		refuse(403)
		return
	}
	if code, ok := strings.CutPrefix(where, "/app-manifests/"); ok && r.Method == "POST" {
		code = strings.TrimSuffix(code, "/conversions")
		if _, ok := h.codes[code]; !ok {
			refuse(404)
			return
		}
		delete(h.codes, code)
		h.IsGone = false
		owner := map[string]string{"login": "olivia", "type": "User"}
		if h.Team != "" {
			owner = map[string]string{"login": h.Team, "type": "Organization"}
		}
		key := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(h.key)})
		reply(w, 201, map[string]any{"id": 7, "slug": "kerness-test", "name": h.Manifest["name"], "client_id": ClientID, "client_secret": h.secret, "pem": string(key), "webhook_secret": nil, "owner": owner})
		return
	}
	if strings.HasPrefix(where, "/applications/") {
		id, secret, _ := r.BasicAuth()
		var in struct {
			Token string `json:"access_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if id != ClientID || secret != h.secret || h.people[in.Token] == "" || r.Method != "DELETE" || !strings.HasSuffix(where, "/token") {
			refuse(404)
			return
		}
		delete(h.people, in.Token)
		w.WriteHeader(204)
		return
	}
	if rest, ok := strings.CutPrefix(where, "/app/installations/"); ok || strings.HasSuffix(where, "/installation") {
		h.asApp(w, r, where, rest, ok)
		return
	}
	user := h.people[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if user == "" || h.IsGone {
		refuse(401)
		return
	}
	switch {
	case where == "/user":
		reply(w, 200, map[string]any{"login": user, "id": 1})
	case where == "/user/installations":
		list, seen := []map[string]any{}, map[string]bool{}
		for _, one := range h.Repos {
			if one.Installed && one.isSeenBy(user) && !seen[one.owner()] {
				seen[one.owner()] = true
				list = append(list, map[string]any{"id": installationOf(one.owner()), "suspended_at": nil})
			}
		}
		reply(w, 200, map[string]any{"total_count": len(list), "installations": list})
	case strings.HasPrefix(where, "/user/installations/"):
		list := []map[string]any{}
		for _, one := range h.Repos {
			if one.Installed && one.isSeenBy(user) && where == fmt.Sprintf("/user/installations/%d/repositories", installationOf(one.owner())) {
				list = append(list, one.json())
			}
		}
		reply(w, 200, map[string]any{"total_count": len(list), "repositories": part(r, list)})
	default:
		h.repo(w, r, where, user)
	}
}

func (h *Hub) repo(w http.ResponseWriter, r *http.Request, where, user string) {
	parts := strings.SplitN(strings.TrimPrefix(where, "/repos/"), "/", 3)
	if id, ok := strings.CutPrefix(where, "/repositories/"); ok {
		parts = []string{id}
	}
	name := strings.Join(parts[:min(2, len(parts))], "/")
	one, ok := h.find(name)
	if !ok || one.Private && (!one.isSeenBy(user) || !one.Installed) {
		if to, isMoved := h.find("moved:" + name); isMoved { // see Move
			http.Redirect(w, r, fmt.Sprintf("/api/repositories/%d", to.ID), http.StatusMovedPermanently)
			return
		}
		reply(w, 404, map[string]string{"message": "Not Found"})
		return
	}
	rest := ""
	if len(parts) == 3 {
		rest = parts[2]
	}
	prefix, isSearch := strings.CutPrefix(rest, "git/matching-refs/heads/")
	switch {
	case rest == "":
		reply(w, 200, one.json())
	case rest == "branches":
		list := []map[string]string{}
		for _, branch := range one.Branches {
			list = append(list, map[string]string{"name": branch})
		}
		reply(w, 200, part(r, list))
	case isSearch:
		list := []map[string]string{}
		for _, branch := range one.Branches {
			if strings.HasPrefix(branch, prefix) {
				list = append(list, map[string]string{"ref": "refs/heads/" + branch})
			}
		}
		reply(w, 200, list)
	default:
		reply(w, 404, map[string]string{"message": "Not Found"})
	}
}

func (h *Hub) asApp(w http.ResponseWriter, r *http.Request, where, rest string, isToken bool) {
	if !h.isApp(r) {
		reply(w, 401, map[string]string{"message": "Integration not found"})
		return
	}
	if !isToken {
		one, ok := h.find(strings.TrimSuffix(strings.TrimPrefix(where, "/repos/"), "/installation"))
		if !ok || !one.Installed {
			reply(w, 404, map[string]string{"message": "Not Found"})
			return
		}
		reply(w, 200, map[string]any{"id": installationOf(one.owner())})
		return
	}
	var in struct {
		IDs         []int64           `json:"repository_ids"`
		Permissions map[string]string `json:"permissions"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if len(in.IDs) != 1 || len(in.Permissions) != 1 || in.Permissions["contents"] != "read" {
		h.t.Errorf("a token for more than reading one repository: %+v", in)
	}
	one, ok := h.find(strconv.FormatInt(in.IDs[0], 10))
	if !ok || !one.Installed || rest != fmt.Sprintf("%d/access_tokens", installationOf(one.owner())) {
		reply(w, 422, map[string]string{"message": "There is at least one repository that does not exist or is not accessible to the parent installation."})
		return
	}
	token, until := h.keep("ghs"), time.Now().Add(time.Hour)
	h.installed[token] = grant{one.ID, until}
	reply(w, 201, map[string]any{"token": token, "expires_at": until.UTC().Format(time.RFC3339)})
}

// Move gives a repository another name. The old one leads to it.
func (h *Hub) Move(from, to string) {
	h.t.Helper()
	h.Edit(from, func(r *Repo) { r.Name = to })
	h.Lock()
	defer h.Unlock()
	one, _ := h.find(to)
	h.Repos = append(h.Repos, Repo{ID: one.ID, Name: "moved:" + from})
}

// git answers like GitHub: public repositories to everybody, others to a token for them.
func (h *Hub) git(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(path.Clean(r.URL.Path), "/"), "/", 3)
	if len(parts) < 3 {
		http.NotFound(w, r)
		return
	}
	name := parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
	h.Lock()
	one, ok := h.find(name)
	user, token, hasLogin := r.BasicAuth()
	g := h.installed[token]
	h.Unlock()
	switch {
	case hasLogin && (user != "x-access-token" || !ok || g.repository != one.ID || !one.Installed || time.Now().After(g.until)), !ok, one.Private && !hasLogin:
		w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
		http.Error(w, "Repository not found.", http.StatusUnauthorized)
		return
	}
	program, err := exec.LookPath("git")
	if err != nil {
		h.t.Error(err)
		return
	}
	handler := cgi.Handler{Path: program, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + filepath.ToSlash(h.Dir), "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*"}}
	r.URL.Path = "/" + one.Name + ".git/" + parts[2]
	r.Header.Del("Authorization")
	handler.ServeHTTP(w, r)
}
