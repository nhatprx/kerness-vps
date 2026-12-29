package domains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"vps-control/internal/cloudflare"
	"vps-control/internal/project"
	"vps-control/internal/system"
	"vps-control/internal/unixtest"
)

const (
	token       = "abcdefghijklmnopqrstuvwxyz"
	tunnelToken = "the-secret-of-the-tunnel"
	target      = "t1.cfargotunnel.com"
)

type memory struct{ raw []byte }

func (m *memory) Domains(v any) error {
	if m.raw == nil {
		return nil
	}
	return json.Unmarshal(m.raw, v)
}
func (m *memory) SetDomains(v any) (err error) { m.raw, err = json.Marshal(v); return err }

// fakeProjects knows shop and blog.
type fakeProjects struct {
	open map[string][]int
	err  error
}

func (f *fakeProjects) SetPorts(_ context.Context, name string, ports []int) error {
	if _, ok := f.open[name]; !ok {
		return project.ErrMissing
	}
	if f.err != nil {
		return f.err
	}
	f.open[name] = ports
	return nil
}

type fakeConnector struct {
	token string
	err   error
}

func (f *fakeConnector) Start(_ context.Context, token string) error {
	if f.err == nil {
		f.token = token
	}
	return f.err
}
func (f *fakeConnector) Stop(context.Context) error { f.token = ""; return nil }

// fakeCloud behaves like Cloudflare for example.com and example.net in one account, and example.org in another.
type fakeCloud struct {
	mu      sync.Mutex
	records map[string]cloudflare.Record
	tunnel  bool
	status  string
	ingress []rule
	denied  string // refuses paths that contain this
	down    bool
	next    int
}

func (f *fakeCloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	send := func(result any) { json.NewEncoder(w).Encode(map[string]any{"success": true, "result": result}) }
	refuse := func(status int, message string) {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []any{map[string]any{"message": message}}})
	}
	path, isTunnel := strings.CutPrefix(r.URL.Path, "/accounts/a1/cfd_tunnel")
	request := r.Method + " " + path
	id := path[strings.LastIndex(path, "/")+1:]
	switch {
	case f.down:
		w.WriteHeader(502)
	case r.Header.Get("Authorization") != "Bearer "+token, f.denied != "" && strings.Contains(r.URL.Path, f.denied):
		refuse(403, "Authentication error")
	case request == "GET /zones":
		name := r.URL.Query().Get("name")
		zone := map[string]any{"id": name, "name": name, "status": "active", "account": map[string]string{"id": "a1"}}
		switch name {
		case "example.org":
			zone["account"] = map[string]string{"id": "a2"}
		case "waiting.com":
			zone["status"] = "pending"
		case "example.com", "example.net":
		default:
			send([]any{})
			return
		}
		send([]any{zone})
	case strings.HasSuffix(request, "/dns_records") && r.Method == "GET":
		found := []cloudflare.Record{}
		for _, record := range f.records {
			if record.Name == r.URL.Query().Get("name") {
				found = append(found, record)
			}
		}
		send(found)
	case strings.HasSuffix(request, "/dns_records"):
		var in cloudflare.Record
		json.NewDecoder(r.Body).Decode(&in)
		f.next++
		in.ID = fmt.Sprint("r", f.next)
		f.records[in.ID] = in
		send(in)
	case strings.Contains(path, "/dns_records/") && r.Method == "DELETE":
		delete(f.records, id)
		send(nil)
	case strings.Contains(path, "/dns_records/"):
		var in cloudflare.Record
		json.NewDecoder(r.Body).Decode(&in)
		in.ID = id
		f.records[id] = in
		send(in)
	case isTunnel && request == "POST ":
		f.tunnel = true
		send(map[string]string{"id": "t1"})
	case isTunnel && !f.tunnel:
		refuse(404, "Tunnel not found")
	case request == "GET /t1":
		send(map[string]string{"status": f.status})
	case request == "GET /t1/token":
		send(tunnelToken)
	case request == "PUT /t1/configurations":
		var in struct {
			Config struct {
				Ingress []rule `json:"ingress"`
			} `json:"config"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		f.ingress = in.Config.Ingress
		send(nil)
	case request == "DELETE /t1":
		f.tunnel = false
		send(nil)
	case request == "DELETE /t1/connections":
		send(nil)
	default:
		refuse(404, "No route for "+request)
	}
}

func (f *fakeCloud) names() (names []string) {
	for _, r := range f.records {
		if r.Content == target {
			names = append(names, r.Name)
		}
	}
	slices.Sort(names)
	return names
}

type fixture struct {
	*Manager
	cloud     *fakeCloud
	projects  *fakeProjects
	connector *fakeConnector
	store     *memory
	notices   []string
}

func setup(t *testing.T) *fixture {
	f := &fixture{
		cloud: &fakeCloud{status: "healthy", records: map[string]cloudflare.Record{
			"web":   {ID: "web", Type: "A", Name: "www.example.com", Content: "192.0.2.1"},
			"vps":   {ID: "vps", Type: "A", Name: "vps.example.com", Content: "192.0.2.2", Comment: cloudflare.Mark}, // from dyndns
			"other": {ID: "other", Type: "CNAME", Name: "other.example.com", Content: "t2.cfargotunnel.com", Comment: cloudflare.Mark},
			"mail":  {ID: "mail", Type: "MX", Name: "example.com", Content: "mail.example.com"},
		}},
		projects: &fakeProjects{open: map[string][]int{"shop": nil, "blog": nil}}, connector: &fakeConnector{}, store: &memory{},
	}
	srv := httptest.NewServer(f.cloud)
	t.Cleanup(srv.Close)
	var err error
	if f.Manager, err = New(f.store, f.projects, f.connector, func(m string, _ bool) { f.notices = append(f.notices, m) }); err != nil {
		t.Fatal(err)
	}
	f.api = srv.URL
	return f
}

func (f *fixture) set(t *testing.T, name, project string, port int) {
	t.Helper()
	if err := f.Set(t.Context(), Domain{Name: name, Project: project, Port: port}, token); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestDomainFromStartToEnd(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	f.set(t, "example.com", "shop", 3000) // the domain itself, which also has a mail record
	f.set(t, "blog.example.net", "blog", 80)
	want := []rule{{"shop.example.com", "unix:/var/lib/vps-control-web/shop.3000.sock"}, {"example.com", "unix:/var/lib/vps-control-web/shop.3000.sock"},
		{"blog.example.net", "unix:/var/lib/vps-control-web/blog.80.sock"}, {"", "http_status:404"}}
	if !reflect.DeepEqual(f.cloud.ingress, want) {
		t.Errorf("rules %v", f.cloud.ingress)
	}
	if got := f.cloud.names(); !slices.Equal(got, []string{"blog.example.net", "example.com", "shop.example.com"}) {
		t.Errorf("records %v", got)
	}
	for _, r := range f.cloud.records {
		if r.Content == target && (!r.Proxied || r.Type != "CNAME" || r.Comment != cloudflare.Mark) {
			t.Errorf("record %+v", r)
		}
	}
	if !slices.Equal(f.projects.open["shop"], []int{3000}) || f.connector.token != tunnelToken {
		t.Errorf("ports %v, connector %q", f.projects.open, f.connector.token)
	}

	// Another port for the same name, without typing the token again.
	if err := f.Set(t.Context(), Domain{Name: "shop.example.com", Project: "shop", Port: 4000}, ""); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.projects.open["shop"], []int{4000, 3000}) || len(f.cloud.names()) != 3 {
		t.Errorf("ports %v, records %v", f.projects.open["shop"], f.cloud.names())
	}
	f.check(t.Context())
	if s := f.State(); !s.Connected || s.Error != nil || len(s.Domains) != 3 {
		t.Errorf("state %+v", s)
	}
	if raw, _ := json.Marshal(f.State()); strings.Contains(string(raw), token) || strings.Contains(string(f.store.raw), tunnelToken) {
		t.Errorf("a token got out: %s, %s", raw, f.store.raw)
	}

	if err := f.Remove(t.Context(), "shop", "example.com"); err != nil {
		t.Fatal(err)
	}
	if err := f.Disconnect(t.Context()); err == nil {
		t.Error("disconnected while domains are in use")
	}
	delete(f.projects.open, "shop")
	if err := errors.Join(f.RemoveProject(t.Context(), "shop"), f.RemoveProject(t.Context(), "blog"), f.Disconnect(t.Context())); err != nil {
		t.Fatal(err)
	}
	if len(f.cloud.records) != 4 || f.cloud.tunnel || f.connector.token != "" || f.State().HasToken || strings.Contains(string(f.store.raw), token) {
		t.Errorf("left behind: %+v, %s", f.cloud.records, f.store.raw)
	}
}

func TestRefusals(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	before := fmt.Sprint(f.cloud.records, f.cloud.ingress, f.projects.open, f.State())
	for _, c := range []struct {
		d     Domain
		token string
		says  string
	}{
		{Domain{Name: "www.example.com", Project: "shop", Port: 80}, "", "already used"},
		{Domain{Name: "vps.example.com", Project: "shop", Port: 80}, "", "already used"},
		{Domain{Name: "other.example.com", Project: "shop", Port: 80}, "", "already used"}, // another VPS
		{Domain{Name: "shop.example.com", Project: "blog", Port: 80}, "", "another project"},
		{Domain{Name: "a.b.example.com", Project: "shop", Port: 80}, "", "Free HTTPS"},
		{Domain{Name: "a.example.org", Project: "shop", Port: 80}, "", "another Cloudflare account"},
		{Domain{Name: "a.waiting.com", Project: "shop", Port: 80}, "", "not active"},
		{Domain{Name: "a.unknown.com", Project: "shop", Port: 80}, "", ""},
		{Domain{Name: "a.example.com", Project: "shop", Port: 0}, "", "port"},
		{Domain{Name: "a.example.com", Project: "shop", Port: 65536}, "", "port"},
		{Domain{Name: "a.example.com", Project: "missing", Port: 80}, "", ""},
		{Domain{Name: "*.example.com", Project: "shop", Port: 80}, "", ""},
		{Domain{Name: "a.example.com", Project: "shop", Port: 80}, token[1:] + "a", "did not accept"},
		{Domain{Name: "a.example.com", Project: "shop", Port: 80}, "a\r\nb", ""},
	} {
		if err := f.Set(t.Context(), c.d, c.token); err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), token[1:]) {
			t.Errorf("%v: %v", c.d, err)
		}
	}
	for _, name := range []string{"shop.example.com", "none.example.com"} { // the same answer, so nothing is learned from it
		if err := f.Remove(t.Context(), "blog", name); err == nil || err.Error() != name+" does not lead to this project" {
			t.Errorf("blog removed %s: %v", name, err)
		}
	}
	if after := fmt.Sprint(f.cloud.records, f.cloud.ingress, f.projects.open, f.State()); after != before {
		t.Errorf("a refused request changed something:\n%s\n%s", before, after)
	}
}

func TestSite(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	if err := f.Set(t.Context(), Domain{Name: "www2.example.com", Site: "shop"}, ""); err != nil { // the same name as a project
		t.Fatal(err)
	}
	if got := f.cloud.ingress[1]; got != (rule{"www2.example.com", "unix:/var/lib/vps-control-web/sites/shop.sock"}) {
		t.Errorf("rule %v", got)
	}
	if !slices.Equal(f.projects.open["shop"], []int{3000}) {
		t.Errorf("ports %v", f.projects.open)
	}
	for _, d := range []Domain{{Name: "www2.example.com", Project: "shop", Port: 80}, {Name: "shop.example.com", Site: "shop"}} {
		if err := f.Set(t.Context(), d, ""); err == nil || !strings.Contains(err.Error(), "something else") {
			t.Errorf("%v: %v", d, err)
		}
	}
	if err := f.RemoveProject(t.Context(), "shop"); err != nil || !slices.Equal(f.cloud.names(), []string{"www2.example.com"}) {
		t.Errorf("without the project: %v, %v", f.cloud.names(), err)
	}
	if err := f.RemoveOfSite(t.Context(), "blog", "www2.example.com"); err == nil {
		t.Error("another site gave the domain away")
	}
	if err := f.Remove(t.Context(), "shop", "www2.example.com"); err == nil {
		t.Error("a project with the name of the site gave the domain away")
	}
	if err := f.RemoveSite(t.Context(), "shop"); err != nil || len(f.cloud.names()) != 0 || len(f.cloud.ingress) != 1 {
		t.Errorf("without the site: %v, %v", f.cloud.names(), err)
	}
}

func TestMissingRights(t *testing.T) {
	for denied, right := range map[string]string{"/zones": zoneRight, "/cfd_tunnel": tunnelRight, "/dns_records": dnsRight} {
		f := setup(t)
		f.cloud.denied = denied
		if err := f.Set(t.Context(), Domain{Name: "shop.example.com", Project: "shop", Port: 80}, token); err == nil || !strings.Contains(err.Error(), right) {
			t.Errorf("without %s: %v", right, err)
		}
		if f.State().HasToken {
			t.Errorf("without %s: the token was kept", right)
		}
	}
}

func TestFailureIsUndone(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	f.connector.err = errors.New("no cloudflared")
	for _, d := range []Domain{{Name: "new.example.com", Project: "blog", Port: 80}, {Name: "shop.example.com", Project: "shop", Port: 4000}} {
		if err := f.Set(t.Context(), d, ""); !errors.Is(err, f.connector.err) {
			t.Errorf("%v: %v", d, err)
		}
	}
	if s := f.State(); !reflect.DeepEqual(s.Domains, []Domain{{Name: "shop.example.com", Project: "shop", Port: 3000}}) || len(f.cloud.ingress) != 2 ||
		!slices.Equal(f.cloud.names(), []string{"shop.example.com"}) || len(f.projects.open["blog"]) != 0 || !slices.Equal(f.projects.open["shop"], []int{3000}) {
		t.Errorf("state %+v, rules %v, records %v, ports %v", s, f.cloud.ingress, f.cloud.names(), f.projects.open)
	}
}

func TestRemovalIsFinishedLater(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	f.cloud.down = true
	if err := f.Remove(t.Context(), "shop", "shop.example.com"); err == nil {
		t.Error("no word about the failure")
	}
	if len(f.projects.open["shop"]) != 0 || len(f.State().Domains) != 0 {
		t.Error("the port stayed open")
	}
	// The dashboard restarts, and Cloudflare is back.
	f.cloud.down = false
	again, err := New(f.store, f.projects, f.connector, f.notice)
	if err != nil {
		t.Fatal(err)
	}
	again.api = f.api
	again.check(t.Context())
	if len(f.cloud.names()) != 0 || len(f.cloud.ingress) != 1 || len(again.settings.Leaving) != 0 {
		t.Errorf("records %v, rules %v", f.cloud.names(), f.cloud.ingress)
	}
}

func TestLostConnectionIsReportedOnce(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	f.cloud.status = "down"
	f.check(t.Context())
	if s := f.State(); s.Error != nil || s.Connected {
		t.Errorf("too early: %+v", s)
	}
	for range 2 * toleratedFailures {
		f.check(t.Context())
	}
	if len(f.notices) != 1 || f.State().Error == nil {
		t.Errorf("notices %q", f.notices)
	}
	f.cloud.status = "healthy"
	f.check(t.Context())
	if len(f.notices) != 2 || f.State().Error != nil {
		t.Errorf("notices %q", f.notices)
	}
}

func TestDisconnectWithABadToken(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	f.cloud.denied = "/"
	_ = f.Remove(t.Context(), "shop", "shop.example.com")
	if err := f.Disconnect(t.Context()); err == nil || f.State().HasToken || f.connector.token != "" {
		t.Errorf("%v, %+v", err, f.State())
	}
}

func TestTokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), TokenFile)
	var did []string
	c := Cloudflared{Path: path, Program: os.Args[0], Act: func(_ context.Context, name string, verb system.Verb) error {
		did = append(did, string(verb)+" "+name)
		return nil
	}}
	for _, token := range []string{"one", "one", "two"} {
		if err := c.Start(t.Context(), token); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(path)
	info, err := os.Stat(path)
	if err != nil || string(raw) != "two" || !unixtest.HasMode(info, 0o600) {
		t.Errorf("%q, %v, %v", raw, info, err)
	}
	if err := errors.Join(c.Stop(t.Context()), c.Stop(t.Context())); err != nil {
		t.Error(err)
	}
	if want := "restart start restart stop stop"; strings.ReplaceAll(strings.Join(did, " "), " "+unit, "") != want {
		t.Errorf("did %q", did)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the token is still there")
	}
}

func TestStorage(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	files := Domain{Name: "files.example.com", Storage: true}
	if err := f.Set(t.Context(), files, ""); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.cloud.ingress, rule{"files.example.com", "unix:" + project.StorageSocket}) || !slices.Contains(f.cloud.names(), "files.example.com") {
		t.Errorf("ingress %v, names %v", f.cloud.ingress, f.cloud.names())
	}
	for _, d := range []Domain{{Name: "files.example.com", Project: "shop", Port: 80}, {Name: "shop.example.com", Storage: true}} {
		if err := f.Set(t.Context(), d, ""); err == nil {
			t.Errorf("%+v took over another use", d)
		}
	}
	if err := f.Remove(t.Context(), "", "files.example.com"); err != nil || len(f.cloud.ingress) != 2 || slices.Contains(f.cloud.names(), "files.example.com") {
		t.Errorf("%v, ingress %v", err, f.cloud.ingress)
	}
}

// A backup has the settings, but neither the token of cloudflared nor what is at Cloudflare.
func TestDomainsOfSitesAndStorageComeBack(t *testing.T) {
	old := setup(t)
	for _, d := range []Domain{{Name: "www2.example.com", Site: "blog"}, {Name: "files.example.com", Storage: true}} {
		if err := old.Set(t.Context(), d, token); err != nil {
			t.Fatal(err)
		}
	}
	f := setup(t)
	f.cloud.tunnel, f.store.raw = true, old.store.raw
	if err := errors.Join(f.Reload(), f.Reconnect(t.Context(), "")); err != nil {
		t.Fatal(err)
	}
	if f.connector.token != tunnelToken || len(f.cloud.ingress) != 3 || !slices.Equal(f.cloud.names(), []string{"files.example.com", "www2.example.com"}) {
		t.Errorf("connector %q, rules %v, records %v", f.connector.token, f.cloud.ingress, f.cloud.names())
	}
}

func TestAPortIsClosedAlsoWhenTheNameMovesOn(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	f.projects.err = errors.New("busy")
	if err := f.Remove(t.Context(), "shop", "shop.example.com"); err == nil {
		t.Error("no word about the failure")
	}
	f.projects.err = nil
	f.set(t, "shop.example.com", "blog", 80)
	f.check(t.Context())
	if len(f.projects.open["shop"]) != 0 || !slices.Equal(f.projects.open["blog"], []int{80}) || len(f.settings.Leaving) != 0 {
		t.Errorf("ports %v, leaving %v", f.projects.open, f.settings.Leaving)
	}
	if !slices.Equal(f.cloud.names(), []string{"shop.example.com"}) {
		t.Errorf("records %v", f.cloud.names())
	}
}

func TestDisconnectWithoutATunnel(t *testing.T) {
	f := setup(t)
	f.set(t, "shop.example.com", "shop", 3000)
	f.set(t, "blog.example.com", "blog", 80)
	f.cloud.tunnel = false // deleted by the owner at Cloudflare
	if err := f.Remove(t.Context(), "blog", "blog.example.com"); err == nil || !strings.Contains(err.Error(), "deleted at Cloudflare") {
		t.Errorf("with another domain that does not work: %v", err)
	}
	if err := errors.Join(f.Remove(t.Context(), "shop", "shop.example.com"), f.Disconnect(t.Context())); err != nil {
		t.Error(err)
	}
	if len(f.cloud.names()) != 0 || f.State().HasToken {
		t.Errorf("left behind: %v", f.cloud.names())
	}
}
